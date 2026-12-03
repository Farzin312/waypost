package cli

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"io/fs"
	"path/filepath"
	"slices"

	"github.com/Farzin312/waypost/internal/compmap"
	"github.com/Farzin312/waypost/internal/config"
	"github.com/Farzin312/waypost/internal/gitdiff"
	"github.com/Farzin312/waypost/internal/guard"
	"github.com/Farzin312/waypost/internal/project"
	"github.com/Farzin312/waypost/internal/repoview"
	"github.com/Farzin312/waypost/internal/repowrite"
)

func initGuardPolicy(view *repoview.View, mode string, migrationPaths []string) (*config.GuardPolicyConfig, guard.Report) {
	var report guard.Report
	if mode == "off" {
		return nil, report
	}
	policy := &config.GuardPolicyConfig{Mode: mode}
	if mode == "auto" {
		policy.Mode = "enforce"
	}
	paths := policy.MigrationGlobs()
	for _, pattern := range migrationPaths {
		if !slices.Contains(paths, pattern) {
			paths = append(paths, pattern)
			policy.Database = &config.DatabaseGuardConfig{MigrationPaths: paths}
		}
	}
	if mode == "auto" || mode == "ratchet" {
		report = guard.Analyze(view, policy, nil)
		if mode == "auto" && report.Blocking > 0 {
			policy.Mode = "ratchet"
		}
	}
	return policy, report
}

func runGuard(args []string, stdout, stderr io.Writer) int {
	run := guardInventory
	if len(args) > 0 && args[0] == "baseline" {
		run, args = guardBaseline, args[1:]
	}
	code, err := run(args, stdout)
	if errors.Is(err, flag.ErrHelp) {
		return 0
	}
	if err != nil {
		fmt.Fprintf(stderr, "waypost guard: %v\n", err)
	}
	return code
}

func guardInventory(args []string, w io.Writer) (int, error) {
	f := flag.NewFlagSet("guard", flag.ContinueOnError)
	dir := f.String("dir", ".", "repository root")
	ref := f.String("ref", "", "read-only committed Git snapshot")
	base := f.String("base", "", "comparison base for migration immutability")
	offline := f.Bool("offline", false, "restrict remote presets to verified cache")
	format := f.String("format", "text", "text or json")
	check := f.Bool("check", false, "exit nonzero when guard policy fails")
	if err := parseCommandFlags(f, args, w); err != nil {
		return 2, err
	}
	if f.NArg() != 0 || *format != "text" && *format != "json" {
		return 2, errors.New("invalid guard arguments")
	}
	abs, err := filepath.Abs(*dir)
	if err != nil {
		return 1, err
	}
	store := repoview.NewStore(abs)
	defer store.Close()
	var view *repoview.View
	var changes []gitdiff.Change
	if *ref != "" {
		view, err = store.Commit(*ref)
		if err == nil && *base != "" {
			var baseSHA string
			baseSHA, err = gitdiff.ResolveCommit(abs, *base)
			if err == nil {
				changes, err = gitdiff.Diff(abs, baseSHA, view.SHA)
			}
		}
	} else {
		view, err = repoview.Working(abs)
		if err == nil {
			var snap *gitdiff.Snapshot
			snap, err = gitdiff.Inspect(abs, *base, "local")
			if err == nil {
				changes = snap.Changes
				if *base != "" && snap.BaseSHA == "" {
					err = fmt.Errorf("cannot compare guard policy against %q: %s", *base, snap.MergeBaseError)
				}
			}
		}
	}
	if err != nil {
		return 1, err
	}
	policy, err := loadGuardPolicy(view, *offline)
	if err != nil {
		return 1, err
	}
	report, _ := guard.Inspect(view, policy, changes)
	if *format == "json" {
		if err := writeJSON(w, report); err != nil {
			return 1, err
		}
	} else {
		mode := report.Mode
		if mode == "" {
			mode = "unconfigured"
		}
		fmt.Fprintf(w, "Guard policy (%s) %d files scanned, %d finding(s), %d grandfathered\n",
			mode, report.FilesScanned, len(report.Findings), report.Grandfathered)
		for _, msg := range report.Diagnostics {
			fmt.Fprintf(w, "FAIL %s\n", safeText(msg, true))
		}
		for _, f := range report.Findings {
			status := "WARN"
			if f.Grandfathered {
				status = "BASELINE"
			} else if !f.Advisory && report.Mode != "warn" {
				status = "FAIL"
			}
			fmt.Fprintf(w, "%s [%s] %s:%d %s\n", status, f.Code, safeText(f.Path, true), f.Line, safeText(f.Message, true))
		}
	}
	if *check && (report.Blocking > 0 || len(report.Diagnostics) > 0) {
		return 1, nil
	}
	return 0, nil
}

func loadGuardPolicy(view *repoview.View, offline bool) (*config.GuardPolicyConfig, error) {
	p, err := project.Load(view, config.LoadOptions{Mode: "ci", Offline: offline, RequirePinnedRemote: offline, ReadOnly: true},
		compmap.BuildOptions{SkipInventoryOwnership: true})
	if err != nil || p.Config() == nil {
		return nil, err
	}
	return p.Config().GuardPolicy, nil
}

func guardBaseline(args []string, w io.Writer) (int, error) {
	f := flag.NewFlagSet("guard baseline", flag.ContinueOnError)
	dir := f.String("dir", ".", "repository root")
	write := f.Bool("write", false, "create or tighten the guard baseline")
	offline := f.Bool("offline", false, "restrict remote presets to verified cache")
	if err := parseCommandFlags(f, args, w); err != nil {
		return 2, err
	}
	if !*write || f.NArg() != 0 {
		return 2, errors.New("guard baseline requires --write")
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
	policy, err := loadGuardPolicy(view, *offline)
	if err != nil {
		return 1, err
	}
	p := policy.Defaults()
	if p.Mode != "ratchet" {
		return 1, errors.New("guard baseline requires guard_policy.mode: ratchet")
	}
	report := guard.Analyze(view, policy, nil)
	mutation, err := guardBaselineMutation(view, p.Baseline, report)
	if err != nil {
		return 1, err
	}
	if err := tx.Commit(mutation); err != nil {
		return 1, err
	}
	fmt.Fprintf(w, "Wrote %s with %d baseline entries\n", p.Baseline, len(report.CurrentBaseline().Entries))
	return 0, nil
}

func guardBaselineMutation(view *repoview.View, rel string, report guard.Report) (repowrite.Mutation, error) {
	m := repowrite.Mutation{Path: rel}
	if len(report.Diagnostics) > 0 {
		return m, fmt.Errorf("cannot baseline an incomplete guard scan: %s", report.Diagnostics[0])
	}
	if err := config.ValidateGuardBaselineFile(view.Repo, rel); err != nil {
		return m, err
	}
	old, err := repowrite.Read(view.Repo, rel)
	if err != nil {
		return m, err
	}
	next := report.CurrentBaseline()
	if old != nil {
		previous, err := guard.ParseBaseline(old)
		if err != nil {
			return m, err
		}
		if previous.Expansion(next) > 0 {
			return m, errors.New("guard baseline would expand")
		}
	}
	if view.SHA != "" {
		store := repoview.NewStore(view.Repo)
		defer store.Close()
		committed, err := store.Tree(view.SHA)
		if err != nil {
			return m, err
		}
		prior, err := loadGuardPolicy(committed, true)
		if err != nil {
			return m, err
		}
		paths := []string{rel}
		if p := prior.Defaults(); p.Mode == "ratchet" && p.Baseline != rel {
			paths = append(paths, p.Baseline)
		}
		for _, path := range paths {
			trusted, err := guard.ReadBaseline(committed, path)
			if err != nil && !errors.Is(err, fs.ErrNotExist) {
				return m, err
			}
			if trusted != nil && trusted.Expansion(next) > 0 {
				return m, fmt.Errorf("guard baseline would expand committed baseline %q", path)
			}
		}
	}
	m.Old = old
	m.New, err = next.Encode()
	return m, err
}
