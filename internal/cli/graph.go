package cli

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"

	"github.com/Farzin312/waypost/internal/archgraph"
	"github.com/Farzin312/waypost/internal/compmap"
	"github.com/Farzin312/waypost/internal/config"
	"github.com/Farzin312/waypost/internal/gitdiff"
	"github.com/Farzin312/waypost/internal/lockfile"
	"github.com/Farzin312/waypost/internal/repoview"
	"github.com/Farzin312/waypost/internal/repowrite"
)

func runGraph(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("graph", flag.ContinueOnError)
	dir := fs.String("dir", ".", "repository root directory")
	changed := fs.Bool("changed", false, "compute file-level and component-level blast radius for git diff")
	base := fs.String("base", "", "base git ref for --changed")
	checkBounds := fs.Bool("check-boundaries", false, "enforce configured boundaries and exit non-zero on violations")
	updateBaseline := fs.Bool("update-baseline", false, "replace the baseline with live violations, including an empty baseline when clean")
	mermaid := fs.Bool("mermaid", false, "render live observed architecture as a Mermaid flowchart")
	offline := fs.Bool("offline", false, "restrict remote preset resolution to verified local cache")
	format := fs.String("format", "text", "output format: text or json")
	if err := parseCommandFlags(fs, args, stdout); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return 0
		}
		fmt.Fprintf(stderr, "waypost graph: %v\n", err)
		return 2
	}

	absDir, err := filepath.Abs(*dir)
	if err != nil {
		fmt.Fprintf(stderr, "waypost graph: %v\n", err)
		return 1
	}

	var tx *repowrite.Transaction
	if *updateBaseline {
		var close func()
		tx, close, err = repowrite.Acquire(absDir)
		if err != nil {
			fmt.Fprintf(stderr, "waypost graph: %v\n", err)
			return 1
		}
		defer close()
	}

	var snap *gitdiff.Snapshot
	if *changed {
		snap, err = gitdiff.Inspect(absDir, *base, "local")
		if err != nil {
			fmt.Fprintf(stderr, "waypost graph: %v\n", err)
			return 1
		}
		if snap.MergeBaseError != "" {
			fmt.Fprintf(stderr, "waypost graph: %s\n", snap.MergeBaseError)
			return 1
		}
	}

	var cfgPtr *config.Config
	var bCfg *config.BoundariesConfig
	if _, err := os.Stat(filepath.Join(absDir, config.ConfigFileName)); err == nil {
		existingLock, _, _ := lockfile.Read(absDir)
		mode := "local"
		if *updateBaseline {
			mode = "ci"
		}
		res, err := config.Load(absDir, config.LoadOptions{
			Mode:                mode,
			PinnedRemoteSHAs:    lockfile.PinnedRemoteSHAs(existingLock),
			PinnedBuiltins:      lockfile.PinnedBuiltins(existingLock),
			RequirePinnedRemote: *offline,
			Offline:             *offline,
		})
		if err != nil {
			fmt.Fprintf(stderr, "waypost graph: %v\n", err)
			return 1
		}
		cfgPtr = &res.Effective
		bCfg = res.Effective.Boundaries
	}
	if *updateBaseline && !bCfg.IsEnabled() {
		fmt.Fprintln(stderr, "waypost graph: --update-baseline requires enabled boundaries")
		return 1
	}
	if *checkBounds && !bCfg.IsEnabled() {
		if bCfg == nil {
			bCfg = &config.BoundariesConfig{}
		}
		bCfg.Enabled = config.BoolPtr(true)
	}

	view, err := repoview.Working(absDir)
	if err != nil {
		fmt.Fprintf(stderr, "waypost graph: %v\n", err)
		return 1
	}
	cm, err := compmap.BuildWithOptions(absDir, cfgPtr, nil, compmap.BuildOptions{View: view})
	if err != nil {
		fmt.Fprintf(stderr, "waypost graph: %v\n", err)
		return 1
	}

	var rep *archgraph.Report
	if *updateBaseline {
		rep, err = updateGraphBaseline(view, cm, bCfg, tx, stderr)
	} else {
		rep, err = archgraph.AnalyzeWithOptions(absDir, cm, bCfg, archgraph.AnalyzeOptions{View: view})
	}
	if err != nil {
		fmt.Fprintf(stderr, "waypost graph: %v\n", err)
		return 1
	}

	if snap != nil {
		br := rep.ComputeBlastRadius(snap.AffectedPaths)
		rep.Blast = &br
	}

	switch {
	case *mermaid:
		fmt.Fprint(stdout, archgraph.RenderMermaid(rep))
		if *checkBounds {
			for _, v := range rep.Violations {
				fmt.Fprintf(stderr, "waypost graph: [%s] %s\n", v.Severity, v.Message)
			}
		}
	case *format == "json":
		if err := writeJSON(stdout, rep); err != nil {
			fmt.Fprintf(stderr, "waypost graph: %v\n", err)
			return 1
		}
	default:
		fmt.Fprint(stdout, archgraph.RenderText(rep))
	}

	if *checkBounds && len(rep.Violations) > 0 && bCfg.EffectiveMode() != "warn" {
		return 1
	}
	return 0
}
