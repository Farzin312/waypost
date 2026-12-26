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
	"github.com/Farzin312/waypost/internal/gitdiff"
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
		case "new":
			run, args = runSkillNew, args[1:]
		case "route":
			run, args = runSkillRoute, args[1:]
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
	changed := f.Bool("changed", false, "compare the length of the guidance with the base")
	base := f.String("base", "", "base ref for --changed")
	if err := parseCommandFlags(f, args, w); err != nil {
		return 2, err
	}
	if f.NArg() != 0 || (*format != "text" && *format != "json") || *base != "" && !*changed || *changed && *ref != "" {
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
	inventory := agentgov.Scan(view)
	report, _ := inventory.Inspect(p.Config(), p.Map, time.Now().UTC())
	var growth *agentgov.Growth
	if *changed {
		if growth, err = guidanceGrowth(store, view, inventory, *base); err != nil {
			return 1, err
		}
	}
	if *format == "json" {
		if err := writeJSON(w, struct {
			agentgov.Report
			Growth *agentgov.Growth `json:"growth,omitempty"`
		}{report, growth}); err != nil {
			return 1, err
		}
	} else {
		fmt.Fprintf(w, "Agent governance (%s) %d skills, %d agents, %d auto, %d grandfathered\n", report.Mode, report.Skills, report.Agents, report.Auto, report.Grandfathered)
		if n := report.Reading; n != (agentgov.Reading{}) {
			fmt.Fprintf(w, "Words to read: %d every session, %d in all guidance (%d in skills when used, %d in references and %d in agents on demand)\n", n.Always(), n.Total(), n.Skills, n.References, n.Agents)
		}
		if growth != nil {
			fmt.Fprintln(w, describeGrowth(growth))
		}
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

// guidanceGrowth compares skills, references, agents and the root instructions
// with the base that the other change commands use.
func guidanceGrowth(store *repoview.Store, view *repoview.View, head *agentgov.Inventory, base string) (*agentgov.Growth, error) {
	if view.GitDir == "" {
		return nil, errors.New("--changed needs a Git repository")
	}
	snap, err := gitdiff.InspectWorktree(view.Repo, base, "local", view.SHA)
	if err != nil {
		return nil, err
	}
	if snap.MergeBaseError != "" {
		return nil, errors.New(snap.MergeBaseError)
	}
	if snap.BaseSHA == "" {
		return nil, errors.New("--changed needs a base commit, pass --base REF")
	}
	old, err := store.Tree(snap.BaseSHA)
	if err != nil {
		return nil, err
	}
	growth := head.GrowthSince(agentgov.Scan(old))
	return &growth, nil
}

// describeGrowth names the largest changes, and says what to do instead when
// the guidance grew.
func describeGrowth(g *agentgov.Growth) string {
	if g.Incomplete {
		return fmt.Sprintf("Guidance growth is unknown, because %s could not be read whole here or in the base", safeText(g.Unread, true))
	}
	if len(g.Pages) == 0 {
		return "Guidance is as long as before" + growthNotes(g)
	}
	var pages []string
	for _, p := range g.Pages[:min(3, len(g.Pages))] {
		pages = append(pages, fmt.Sprintf("%s %+d", safeText(p.Path, true), p.Words))
	}
	if n := len(g.Pages) - len(pages); n > 0 {
		pages = append(pages, fmt.Sprintf("%d more", n))
	}
	text := fmt.Sprintf("Guidance changed by %+d words (%s)", g.Words, strings.Join(pages, ", "))
	if g.Words > 0 {
		text += ". " + growthAdvice
	}
	return strings.TrimSuffix(text, ".") + growthNotes(g)
}

// growthNotes adds what the total hides: text that moved to where every session
// reads it, and growth that replaced nothing.
func growthNotes(g *agentgov.Growth) string {
	text := ""
	if g.Always != 0 {
		text = fmt.Sprintf(". Words every session loads changed by %+d", g.Always)
	}
	if g.Advice != "" {
		text += ". " + g.Advice
	}
	if text == "" && g.Words > 0 {
		return "." // the advice before it is a sentence
	}
	return text
}

const growthAdvice = "Let a type, test or check catch the mistake where one can. Otherwise correct the line that allowed it, and cut what it replaces."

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
	data, err := writeAgentsBaseline(view, p.Config(), report, old, rel)
	if err != nil {
		return 1, err
	}
	if err := tx.Commit(repowrite.Mutation{Path: rel, Old: old, New: data}); err != nil {
		return 1, err
	}
	fmt.Fprintf(w, "Wrote %s with %d baseline entries\n", rel, len(report.CurrentBaseline().Entries))
	return 0, nil
}

func writeAgentsBaseline(view *repoview.View, cfg *config.Config, report agentgov.Report, old []byte, rel string) ([]byte, error) {
	if report.Incomplete {
		return nil, errors.New("cannot write an agent baseline after an incomplete scan")
	}
	if err := config.ValidateAgentsBaselineFile(view.Repo, rel); err != nil {
		return nil, err
	}
	next := report.CurrentBaseline()
	// Without a commit, no word limit counts as new.
	trusted, limits := cfg.GovernanceLimits(), cfg.GovernanceLimits()
	var committed *repoview.View
	var tree *agentgov.Inventory
	first := false
	paths := []string{rel}
	if view.SHA != "" {
		store := repoview.NewStore(view.Repo)
		defer store.Close()
		var err error
		if committed, err = store.Tree(view.SHA); err != nil {
			return nil, err
		}
		prior, err := project.Load(committed, config.LoadOptions{Offline: true, ReadOnly: true}, compmap.BuildOptions{SkipInventoryOwnership: true})
		if err != nil {
			return nil, fmt.Errorf("load committed agent policy: %w", err)
		}
		trusted, tree = prior.Config().GovernanceLimits(), agentgov.Scan(committed)
		first = trusted.Mode != "ratchet"
		if cfg := prior.Config(); cfg != nil && cfg.AgentsPolicy != nil && cfg.AgentsPolicy.Mode == "ratchet" && cfg.AgentsPolicy.Baseline != rel {
			paths = append(paths, cfg.AgentsPolicy.Baseline)
		}
	}
	if first && next.Inflated(tree) > 0 {
		return nil, errors.New("a first baseline can record at most the words in the last commit; commit or cut the new guidance before the ratchet starts")
	}
	if old != nil {
		previous, err := agentgov.ParseBaseline(old)
		if err != nil {
			return nil, err
		}
		if n := previous.NewDebt(next, trusted, limits, tree); n > 0 {
			return nil, fmt.Errorf("agent baseline would expand by %d entries; a new word limit can record at most the words in the last commit", n)
		}
	}
	if committed != nil {
		for _, name := range paths {
			allowance, err := agentgov.ReadBaseline(committed, name)
			if err != nil && !errors.Is(err, fs.ErrNotExist) {
				return nil, err
			}
			if allowance != nil && allowance.NewDebt(next, trusted, limits, tree) > 0 {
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
