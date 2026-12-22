package cli

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/Farzin312/waypost/internal/agentgov"
	"github.com/Farzin312/waypost/internal/compmap"
	"github.com/Farzin312/waypost/internal/config"
	"github.com/Farzin312/waypost/internal/guard"
	"github.com/Farzin312/waypost/internal/lockfile"
	"github.com/Farzin312/waypost/internal/project"
	"github.com/Farzin312/waypost/internal/repopath"
	"github.com/Farzin312/waypost/internal/repoview"
	"github.com/Farzin312/waypost/internal/repowrite"
	"github.com/Farzin312/waypost/internal/shellcmd"
	"github.com/Farzin312/waypost/internal/uiprovision"
	"github.com/Farzin312/waypost/internal/verify"
)

type doctorReport struct {
	SchemaVersion string       `json:"schema_version"`
	Status        string       `json:"status"`
	Items         []doctorItem `json:"items"`
}

type doctorItem struct {
	Status  string `json:"status"`
	Code    string `json:"code"`
	Message string `json:"message"`
}

func (r *doctorReport) add(status, code, message string) {
	if status == "FAIL" || status == "WARN" && r.Status == "PASS" {
		r.Status = status
	}
	r.Items = append(r.Items, doctorItem{status, code, clip(verify.RedactAndTrim(message, 0), 512)})
}

func runDoctor(args []string, w, stderr io.Writer) int {
	f := flag.NewFlagSet("doctor", flag.ContinueOnError)
	dir := f.String("dir", ".", "repository root directory")
	offline := f.Bool("offline", false, "use only verified cached remote presets")
	format := f.String("format", "text", "text or json")
	if err := parseCommandFlags(f, args, w); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return 0
		}
		fmt.Fprintln(stderr, err)
		return 2
	}
	if f.NArg() != 0 || *format != "text" && *format != "json" {
		fmt.Fprintln(stderr, "invalid doctor arguments")
		return 2
	}
	r := doctorReport{SchemaVersion: "1", Status: "PASS"}
	p, err := preflightSnapshot(*dir, *offline)
	if err != nil {
		r.add("FAIL", "policy", err.Error())
	} else if p.Config() == nil {
		r.add("FAIL", "config", "missing .waypost.yaml, run waypost init")
	} else {
		r.inspect(p, time.Now().UTC())
	}
	if *format == "json" {
		if err := writeJSON(w, r); err != nil {
			fmt.Fprintln(stderr, err)
			return 1
		}
	} else {
		for _, item := range r.Items {
			fmt.Fprintf(w, "%s [%s] %s\n", item.Status, item.Code, item.Message)
		}
		fmt.Fprintln(w, "Waypost doctor", r.Status)
	}
	if r.Status == "FAIL" {
		return 1
	}
	return 0
}

func preflightSnapshot(dir string, offline bool) (*project.Snapshot, error) {
	abs, err := filepath.Abs(dir)
	if err != nil {
		return nil, err
	}
	if err := repowrite.CheckReady(abs); err != nil {
		return nil, err
	}
	view, err := repoview.Working(abs)
	if err != nil {
		return nil, err
	}
	return project.Load(view, config.LoadOptions{Mode: "ci", ReadOnly: true, Offline: offline, RequirePinnedRemote: true}, compmap.BuildOptions{})
}

func (r *doctorReport) inspect(p *project.Snapshot, now time.Time) {
	cfg := p.Config()
	if err := errors.Join(project.ValidateReferences(cfg, p.Map), project.ValidateProofs(p.View, cfg)); err != nil {
		r.add("FAIL", "config", err.Error())
	} else {
		r.add("PASS", "config", config.ConfigFileName)
	}
	if p.Lock == nil {
		r.add("FAIL", "lock", "missing .waypost.lock, run waypost sync --apply")
	} else if lock := lockfile.VerifyParsed(p.Lock, p.LockDigest, p.Policy); !lock.Valid {
		r.add("FAIL", "lock", strings.Join(append(lock.Mismatches, lock.AuthorizationEscalation...), ", "))
	} else {
		r.add("PASS", "lock", lockfile.LockFileName)
	}
	r.checkTools(p)
	if missing := agentgov.PlanStarterChecks(p.View, cfg, p.Map); missing.Message != "" {
		r.add("WARN", "project_checks", missing.Message)
	}
	for _, msg := range projectInstructionWarnings(p.View) {
		r.add("WARN", "agent_instructions", msg)
	}
	for _, msg := range permissionWarnings(p.View) {
		r.add("WARN", "agent_permissions", msg)
	}
	for _, msg := range deployWarnings(p.View) {
		r.add("WARN", "deploy_builds", msg)
	}

	if warning := inspectVoice(p.View.Repo).warning(); warning != "" {
		r.add("WARN", "voice_sheet", warning)
	}

	g, _ := agentgov.Inspect(p.View, cfg, p.Map, now)
	if cfg.AgentsPolicy != nil || len(g.Findings) > 0 {
		r.summary("agent_governance", g.Mode, g.Blocking, len(g.Findings)-g.Grandfathered)
		for _, f := range g.Findings {
			if f.Grandfathered {
				continue
			}
			status := "WARN"
			if !f.Advisory && g.Mode != "warn" {
				status = "FAIL"
			}
			r.add(status, f.Code, f.Subject+" "+f.Message)
		}
	}
	for _, item := range agentgov.ExpiredPolicy(cfg, now) {
		status := "WARN"
		if g.Mode != "warn" {
			status = "FAIL"
		}
		r.add(status, "expired_crutch", item)
	}
	if cfg.GuardPolicy != nil {
		report, _ := guard.Inspect(p.View, cfg.GuardPolicy, nil)
		r.summary("guard_policy", report.Mode, report.Blocking+len(report.Diagnostics), len(report.Findings)-report.Grandfathered)
		for _, msg := range report.Diagnostics {
			r.add("FAIL", "guard_baseline", msg)
		}
	}
}

func (r *doctorReport) summary(code, mode string, blocking, findings int) {
	status := "PASS"
	if blocking > 0 {
		status = "FAIL"
	} else if findings > 0 {
		status = "WARN"
	}
	r.add(status, code, fmt.Sprintf("%s, %d blocking, %d current findings", mode, blocking, findings))
}

func (r *doctorReport) checkTools(p *project.Snapshot) {
	cfg := p.Config()
	var uiChecked bool
	for _, c := range cfg.Checks {
		if agentgov.IsUICheck(c) {
			rel := path.Join(c.Workdir, agentgov.UIContractPath)
			if _, err := p.View.Read(rel, repopath.MaxPolicyBytes); err != nil {
				status := "WARN"
				if c.IsRequired() {
					status = "FAIL"
				}
				r.add(status, "ui_contract", err.Error())
			} else {
				r.add("PASS", "ui_contract", rel)
			}
		}
		if err := verify.ValidateWorkdir(p.View.Repo, c.Workdir); err != nil {
			r.add("FAIL", "workdir", c.ID+": "+err.Error()) // verify aborts on this, required or not.
			continue
		}
		if !c.IsRequired() {
			continue
		}
		switch bin := c.RequiresBin; bin {
		case "":
		case uiprovision.Binary:
			if uiChecked {
				continue
			}
			uiChecked = true
			tool, err := uiprovision.Ensure(uiprovision.Options{Offline: true})
			if err != nil {
				r.add("FAIL", "waypost_ui", err.Error())
				continue
			}
			status := "PASS"
			if tool.Outdated || tool.Source != "path" {
				status = "WARN"
			}
			r.add(status, "waypost_ui", fmt.Sprintf("waypost-ui %s (%s), minimum %s, pinned %s", tool.Version, tool.Source, uiprovision.MinSupportedVersion, uiprovision.PinnedVersion))
		default:
			if _, err := shellcmd.LookPath(filepath.Join(p.View.Repo, c.Workdir), bin); err != nil {
				r.add("FAIL", "requires_bin", c.ID+" requires "+bin+", which is missing or not executable")
			} else {
				r.add("PASS", "requires_bin", c.ID+" uses "+bin)
			}
		}
	}
	if !slices.Contains(cfg.DisableChecks, agentgov.UIStaticCheckID) && !slices.ContainsFunc(cfg.Checks, agentgov.IsUICheck) && len(agentgov.UIPackages(p.View)) > 0 {
		r.add("WARN", "ui_unwired", "UI detected without a check, run waypost prepare --apply")
	}
}
