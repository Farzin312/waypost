// Package syncer checks the live repository for drift and applies reviewable config changes.
package syncer

import (
	"bytes"
	"fmt"
	"maps"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/Farzin312/waypost/internal/agentgov"
	"github.com/Farzin312/waypost/internal/archgraph"
	"github.com/Farzin312/waypost/internal/compmap"
	"github.com/Farzin312/waypost/internal/config"
	"github.com/Farzin312/waypost/internal/lockfile"
	"github.com/Farzin312/waypost/internal/presets"
	"github.com/Farzin312/waypost/internal/project"
	"github.com/Farzin312/waypost/internal/repopath"
	"github.com/Farzin312/waypost/internal/repoview"
)

const applyHint = "run: waypost sync --apply"

type Item struct {
	Kind     string `json:"kind"`
	Subject  string `json:"subject"`
	Detail   string `json:"detail"`
	Hint     string `json:"hint"`
	Severity string `json:"severity"`
	Fixable  bool   `json:"fixable"`
	Applied  bool   `json:"applied,omitempty"`
}

func (i Item) Actionable() bool { return i.Severity == "blocking" }

type Report struct {
	Items         []Item `json:"items"`
	LockRefreshed bool   `json:"lock_refreshed,omitempty"`
}

func (r Report) Pending() bool {
	for _, item := range r.Items {
		if item.Actionable() && !item.Applied {
			return true
		}
	}
	return false
}

type Options struct {
	UIOnly        bool // prepare the UI check without applying unrelated drift
	PrepareChecks bool // update only generated starter checks during prepare
	Apply         bool
	Offline       bool
	Ref           string
}

type inspection struct {
	Report
	uiChecks    map[string]config.Check
	starter     agentgov.StarterUpdate
	additions   map[string]config.ComponentConfig
	pinVersions map[string]string
	baseline    *archgraph.Report
	view        *repoview.View
	baselineRaw []byte
	lockRaw     []byte
}

func (s *inspection) add(kind, subject, detail, hint string) {
	severity := "blocking"
	switch kind {
	case "project_checks_missing", "unwired_script", "ui_unwired", "empty_component", "expired_crutch", "script_unknown", "boundary_violation", "preset_outdated", "untested_fixes", "guidance_churn":
		severity = "advisory"
	}
	s.Items = append(s.Items, Item{Kind: kind, Subject: subject, Detail: detail, Hint: hint, Severity: severity, Fixable: hint == applyHint})
}

// Check reports drift from an existing repository view and canonical policy.
// The caller may reuse its static component map and graph.
func Check(view *repoview.View, resolved *config.ResolvedConfig, cm *compmap.Map, graph *archgraph.Report) ([]Item, error) {
	result, err := inspect(view, resolved, cm, graph, time.Now().UTC())
	if err != nil {
		return nil, err
	}
	return result.Items, nil
}

func inspect(view *repoview.View, resolved *config.ResolvedConfig, cm *compmap.Map, graph *archgraph.Report, now time.Time) (*inspection, error) {
	state := &inspection{
		Report:      Report{Items: []Item{}},
		additions:   make(map[string]config.ComponentConfig),
		pinVersions: make(map[string]string),
	}
	cfg := &resolved.Effective
	if latest, stale := presets.StaleUpgrade(cfg.Extends); stale {
		state.add("preset_outdated", "extends", fmt.Sprintf("built-in preset %s is older than %s", cfg.Extends, latest),
			"run: waypost upgrade --to "+latest+" --apply")
	}
	repo := view.Repo
	state.view = view
	var err error
	if cm == nil {
		cm, err = compmap.BuildWithOptions(repo, cfg, nil, compmap.BuildOptions{View: view})
		if err != nil {
			return nil, err
		}
	}

	for _, diagnostic := range cm.DiscoveryErrors {
		// Package manifests are checked separately for script and pin wiring.
		if filepath.Base(diagnostic.Path) != "package.json" {
			state.add("manifest_error", diagnostic.Path, diagnostic.Error(), "fix the discovery manifest")
		}
	}
	if err := project.ValidateProofs(view, cfg); err != nil {
		for _, failure := range strings.Split(err.Error(), "\n") {
			state.add("proof_link_error", "verified_by", failure, "link a regular tracked test file")
		}
	}
	if err := project.ValidateReferences(cfg, cm); err != nil {
		for _, failure := range strings.Split(err.Error(), "\n") {
			state.add("reference_error", "policy", failure, "repair the component reference")
		}
	}
	for _, rule := range cfg.Rules {
		if rule.Kind != "crutch" || rule.ReviewAfter == "" {
			continue
		}
		date, err := time.Parse(time.DateOnly, rule.ReviewAfter)
		if err != nil {
			continue
		}
		today := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, time.UTC)
		if date.Before(today) {
			state.add("expired_crutch", rule.ID, fmt.Sprintf("rule %q passed its review date %s", rule.ID, rule.ReviewAfter), "review whether the crutch is still needed")
		}
	}
	if err := state.inspectComponents(cfg, cm); err != nil {
		return nil, err
	}
	state.inspectManifests(repo, cfg)
	state.starter = agentgov.PlanStarterChecks(view, cfg, cm)
	if state.starter.Message != "" {
		state.add("project_checks_missing", "checks", state.starter.Message, "review the available checks")
	}
	inventory := agentgov.Scan(view)
	state.inspectGovernance(inventory, cfg, cm, now)
	state.inspectAdvice(inventory, cfg, now)
	state.inspectGuard(cfg)
	state.inspectUIChecks(cfg)
	commits := state.recentCommits(now)
	state.inspectUntestedFixes(commits, cm)
	state.inspectGuidanceChurn(commits)
	if cfg.Boundaries != nil {
		rel := cfg.Boundaries.BaselinePath()
		state.baselineRaw, _, err = view.Lookup(rel, archgraph.MaxBaselineBytes)
		var baseline *archgraph.BaselineFile
		if err == nil && state.baselineRaw != nil {
			baseline, err = archgraph.ParseBaseline(state.baselineRaw)
		}
		if err == nil && baseline == nil && cfg.Boundaries.IsEnabled() && cfg.Boundaries.EffectiveMode() == "ratchet" {
			err = fmt.Errorf("ratchet requires a baseline: %s", rel)
		}
		if err != nil {
			state.add("baseline_error", rel, err.Error(), "restore a valid regular baseline")
		}
		if cfg.Boundaries.IsEnabled() && err == nil {
			if graph == nil {
				graph, err = archgraph.AnalyzeWithOptions(repo, cm, cfg.Boundaries, archgraph.AnalyzeOptions{
					View:           view,
					BaselineReader: func(string) (*archgraph.BaselineFile, error) { return baseline, nil },
				})
				if err != nil {
					return nil, err
				}
			}
			state.baseline = graph
			switch {
			case len(graph.ScanErrors) > 0:
				state.add("baseline_error", rel, graph.ScanErrors[0], "fix the boundary scan")
			case len(graph.Violations) > 0:
				state.add("boundary_violation", rel, fmt.Sprintf("%d live boundary violation(s)", len(graph.Violations)), "run: waypost graph --check-boundaries")
			case cfg.Boundaries.EffectiveMode() != "ratchet":
			case graph.GrandfatheredCount == 0:
				state.add("baseline_graduate", rel, "no boundary violations remain; promote to enforce", applyHint)
			default:
				encoded, err := archgraph.EncodeBaseline(graph.Grandfathered())
				if err != nil {
					return nil, err
				}
				candidate, err := archgraph.ParseBaseline(encoded)
				if err != nil {
					return nil, err
				}
				if archgraph.BaselineExpansion(candidate, baseline) > 0 {
					state.add("baseline_shrink", rel, "live cycles or violation counts are smaller than the recorded allowance", applyHint)
				}
			}
		}
	}
	expected, err := lockfile.Marshal(lockfile.Generate(resolved))
	if err != nil {
		return nil, err
	}
	rawLock, present, err := view.Lookup(lockfile.LockFileName, repopath.MaxPolicyBytes)
	if present && rawLock == nil {
		rawLock = []byte{}
	}
	state.lockRaw = rawLock
	if err != nil {
		state.add("lock_stale", lockfile.LockFileName, err.Error(), "restore a regular lockfile")
	} else if !bytes.Equal(rawLock, expected) && !state.blockAuthorizationChanges(rawLock, resolved) {
		state.add("lock_stale", lockfile.LockFileName, "frozen lock is missing or out of sync", applyHint)
	}
	return state, nil
}

func analyze(repo string, cfg *config.Config) (*archgraph.Report, error) {
	cm, err := compmap.Build(repo, cfg, nil)
	if err != nil {
		return nil, err
	}
	return archgraph.Analyze(repo, cm, cfg.Boundaries)
}

func sortedKeys[V any](m map[string]V) []string { return slices.Sorted(maps.Keys(m)) }

func withoutComponent(components []config.ComponentConfig, id string) []config.ComponentConfig {
	return slices.DeleteFunc(slices.Clone(components), func(c config.ComponentConfig) bool { return c.ID == id })
}
