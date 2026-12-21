package cli

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"io/fs"
	"path/filepath"
	"strings"
	"time"

	"github.com/Farzin312/waypost/internal/agentgov"
	"github.com/Farzin312/waypost/internal/compmap"
	"github.com/Farzin312/waypost/internal/config"
	"github.com/Farzin312/waypost/internal/project"
	"github.com/Farzin312/waypost/internal/repoview"
	"github.com/Farzin312/waypost/internal/repowrite"
	"github.com/Farzin312/waypost/internal/verify"
)

func runSkills(args []string, stdout, stderr io.Writer) int {
	run := runSkillsInventory
	if len(args) > 0 {
		switch args[0] {
		case "baseline":
			run, args = runSkillsBaseline, args[1:]
		case "vet", "fetch":
			run = runSkillIntake
		case "retire":
			run, args = runSkillRetire, args[1:]
		case "mirror":
			run, args = runSkillsMirror, args[1:]
		}
	}
	exit, err := run(args, stdout)
	if errors.Is(err, flag.ErrHelp) {
		return 0
	}
	if err != nil {
		fmt.Fprintf(stderr, "waypost skills: %v\n", err)
	}
	return exit
}

func runSkillsInventory(args []string, w io.Writer) (int, error) {
	f := flag.NewFlagSet("skills", flag.ContinueOnError)
	dir := f.String("dir", ".", "repository root directory")
	ref := f.String("ref", "", "read-only committed Git snapshot")
	format := f.String("format", "text", "text or json")
	offline := f.Bool("offline", false, "restrict remote presets to verified cache")
	check := f.Bool("check", false, "exit nonzero when governance fails")
	if err := parseCommandFlags(f, args, w); err != nil {
		return 2, err
	}
	if f.NArg() != 0 || (*format != "text" && *format != "json") {
		return 2, errors.New("invalid skills arguments")
	}
	abs, err := filepath.Abs(*dir)
	if err != nil {
		return 1, err
	}
	store := repoview.NewStore(abs)
	defer store.Close()
	var view *repoview.View
	if *ref == "" {
		view, err = repoview.Working(abs)
	} else {
		view, err = store.Commit(*ref)
	}
	if err != nil {
		return 1, err
	}
	p, err := project.Load(view, config.LoadOptions{Mode: "ci", Offline: *offline, RequirePinnedRemote: *offline, ReadOnly: true}, compmap.BuildOptions{})
	if err != nil {
		return 1, err
	}
	report, _ := agentgov.Inspect(view, p.Config(), p.Map, time.Now().UTC())
	if *format == "json" {
		if err := writeJSON(w, report); err != nil {
			return 1, err
		}
	} else {
		fmt.Fprintf(w, "Agent governance (%s) %d skills, %d agents, %d auto, %d grandfathered\n", report.Mode, report.Skills, report.Agents, report.Auto, report.Grandfathered)
		for _, f := range report.Findings {
			status := "WARN"
			if f.Grandfathered {
				status = "BASELINE"
			} else if !f.Advisory && report.Mode != "warn" {
				status = "FAIL"
			}
			fmt.Fprintf(w, "%s [%s] %s %s\n", status, f.Code, safeText(f.Subject, true), safeText(verify.RedactAndTrim(f.Message, 0), true))
		}
	}
	if *check && (report.Blocking > 0 || report.Incomplete) {
		return 1, nil
	}
	return 0, nil
}

func runSkillsBaseline(args []string, w io.Writer) (int, error) {
	f := flag.NewFlagSet("skills baseline", flag.ContinueOnError)
	dir := f.String("dir", ".", "repository root directory")
	write := f.Bool("write", false, "create or tighten the ratchet baseline")
	offline := f.Bool("offline", false, "restrict remote presets to verified cache")
	if err := parseCommandFlags(f, args, w); err != nil {
		return 2, err
	}
	if !*write || f.NArg() != 0 {
		return 2, errors.New("skills baseline requires --write")
	}
	abs, err := filepath.Abs(*dir)
	if err != nil {
		return 1, err
	}
	tx, close, err := repowrite.Acquire(abs)
	if err != nil {
		return 1, err
	}
	defer close()
	view, err := repoview.Working(abs)
	if err != nil {
		return 1, err
	}
	p, err := project.Load(view, config.LoadOptions{Mode: "ci", Offline: *offline, RequirePinnedRemote: *offline, ReadOnly: true}, compmap.BuildOptions{})
	if err != nil {
		return 1, err
	}
	if p.Config() == nil || p.Config().AgentsPolicy == nil || p.Config().AgentsPolicy.Mode != "ratchet" {
		return 1, errors.New("skills baseline requires agents_policy.mode: ratchet")
	}
	rel := p.Config().AgentsPolicy.Baseline
	old, err := repowrite.Read(abs, rel)
	if err != nil {
		return 1, err
	}
	report := agentgov.Scan(view).Evaluate(p.Config(), p.Map, time.Now().UTC(), nil)
	data, err := writeAgentsBaseline(view, report, old, rel)
	if err != nil {
		return 1, err
	}
	if err := tx.Commit(repowrite.Mutation{Path: rel, Old: old, New: data}); err != nil {
		return 1, err
	}
	fmt.Fprintf(w, "Wrote %s with %d baseline entries\n", rel, len(report.CurrentBaseline().Entries))
	return 0, nil
}

func writeAgentsBaseline(view *repoview.View, report agentgov.Report, old []byte, rel string) ([]byte, error) {
	if report.Incomplete {
		return nil, errors.New("cannot write an agent baseline after an incomplete scan")
	}
	if err := config.ValidateAgentsBaselineFile(view.Repo, rel); err != nil {
		return nil, err
	}
	next := report.CurrentBaseline()
	if old != nil {
		previous, err := agentgov.ParseBaseline(old)
		if err != nil {
			return nil, err
		}
		if n := previous.Expansion(next); n > 0 {
			return nil, fmt.Errorf("agent baseline would expand by %d entries", n)
		}
	}
	if view.SHA != "" {
		store := repoview.NewStore(view.Repo)
		defer store.Close()
		committed, err := store.Tree(view.SHA)
		if err != nil {
			return nil, err
		}
		paths := []string{rel}
		prior, err := project.Load(committed, config.LoadOptions{Offline: true, ReadOnly: true}, compmap.BuildOptions{SkipInventoryOwnership: true})
		if err != nil {
			return nil, fmt.Errorf("load committed agent policy: %w", err)
		}
		if cfg := prior.Config(); cfg != nil && cfg.AgentsPolicy != nil && cfg.AgentsPolicy.Mode == "ratchet" && cfg.AgentsPolicy.Baseline != rel {
			paths = append(paths, cfg.AgentsPolicy.Baseline)
		}
		for _, name := range paths {
			trusted, err := agentgov.ReadBaseline(committed, name)
			if err != nil && !errors.Is(err, fs.ErrNotExist) {
				return nil, err
			}
			if trusted != nil && trusted.Expansion(next) > 0 {
				return nil, errors.New("agent baseline would expand the committed allowance")
			}
		}
	}
	return next.Encode()
}

type governanceContext struct {
	Mode     string   `json:"mode"`
	Skills   int      `json:"skills"`
	Agents   int      `json:"agents"`
	Auto     int      `json:"auto"`
	Blocking int      `json:"blocking"`
	Warnings []string `json:"warnings,omitempty"`
	Omitted  int      `json:"omitted,omitempty"`
}

func summarizeGovernance(r agentgov.Report) *governanceContext {
	out := &governanceContext{Mode: r.Mode, Skills: r.Skills, Agents: r.Agents, Auto: r.Auto, Blocking: r.Blocking}
	for _, f := range r.Findings {
		if f.Grandfathered {
			continue
		}
		if len(out.Warnings) == 6 {
			out.Omitted++
			continue
		}
		out.Warnings = append(out.Warnings, clip(verify.RedactAndTrim(strings.Join([]string{f.Code, f.Subject, f.Message}, " "), 0), 180))
	}
	return out
}

func renderGovernanceContext(w io.Writer, g *governanceContext) {
	fmt.Fprintf(w, "Agent governance (%s) %d skills, %d agents, %d auto\n", g.Mode, g.Skills, g.Agents, g.Auto)
	for _, warning := range g.Warnings {
		fmt.Fprintf(w, "- %s\n", warning)
	}
	if g.Omitted > 0 {
		fmt.Fprintf(w, "Run waypost skills for %d more governance findings\n", g.Omitted)
	}
}
