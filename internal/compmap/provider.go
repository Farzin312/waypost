package compmap

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os/exec"
	"time"

	"github.com/Farzin312/waypost/internal/config"
	"github.com/Farzin312/waypost/internal/shellcmd"
)

func runProviderIfAuthorized(repoDir string, p config.ProviderConfig, opts BuildOptions, byID map[string]Component) ProviderStatus {
	ps := ProviderStatus{
		ID:         p.ID,
		Tool:       p.Tool,
		Authorized: p.Authorized,
	}
	if !p.Authorized {
		ps.Note = "not authorized (set authorized: true and update .waypost.lock to run)"
		return ps
	}
	if !opts.AllowProviders {
		ps.Note = "blocked: lockfile or policy verification required before executing authorized providers"
		return ps
	}
	if opts.AllowedProviderCommands != nil {
		allowedCmd, ok := opts.AllowedProviderCommands[p.ID]
		if !ok || allowedCmd != p.Command {
			ps.Note = "blocked: provider not approved with this command in trusted base policy"
			return ps
		}
	}
	if p.Tool != "" {
		if _, err := exec.LookPath(p.Tool); err != nil {
			ps.Note = fmt.Sprintf("tool %q not found in PATH", p.Tool)
			return ps
		}
	}
	parent := opts.Context
	if parent == nil {
		parent = context.Background()
	}
	ctx, cancel := context.WithTimeout(parent, 15*time.Second)
	defer cancel()
	cmd := shellcmd.CommandContext(ctx, p.Command)
	cmd.Dir = repoDir
	cmd.Env = shellcmd.Environment()
	out, err := boundedProviderOutput(cmd)
	if err != nil {
		ps.Note = fmt.Sprintf("provider execution failed: %v", err)
		return ps
	}
	ps.Executed = true

	var payload struct {
		Edges []struct {
			From string `json:"from"`
			To   string `json:"to"`
		} `json:"edges"`
	}
	if err := json.Unmarshal(out, &payload); err != nil {
		ps.Note = "executed, but JSON output did not contain standard {edges:[{from,to}]} structure"
		return ps
	}
	added := 0
	for _, e := range payload.Edges {
		if c, ok := byID[e.From]; ok && e.To != "" && e.To != e.From {
			c.DependsOn = uniqueSorted(append(c.DependsOn, e.To))
			if c.Provenance == ProvenanceInferred {
				c.Provenance = ProvenanceToolObserved
			}
			byID[e.From] = c
			added++
		}
	}
	ps.Note = fmt.Sprintf("executed successfully; merged %d tool-observed edges", added)
	return ps
}

type providerOutput struct{ bytes.Buffer }

// Cap provider output before JSON decoding.
func boundedProviderOutput(cmd *exec.Cmd) ([]byte, error) {
	var data providerOutput
	cmd.Stdout = &data
	if err := shellcmd.Run(cmd); err != nil && !errors.Is(err, exec.ErrWaitDelay) {
		return nil, err
	}
	return data.Bytes(), nil
}

func (p *providerOutput) Write(data []byte) (int, error) {
	const maxOutput = 1 << 20
	room := maxOutput - p.Len()
	if len(data) > room {
		n, _ := p.Buffer.Write(data[:room])
		return n, fmt.Errorf("provider output exceeds %d bytes", maxOutput)
	}
	return p.Buffer.Write(data)
}
