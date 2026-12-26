// Package syncer checks the live repository for drift and applies reviewable config changes.
package syncer

import (
	"bytes"
	"errors"
	"fmt"
	"maps"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/Farzin312/waypost/internal/advice"
	"github.com/Farzin312/waypost/internal/agentgov"
	"github.com/Farzin312/waypost/internal/archgraph"
	"github.com/Farzin312/waypost/internal/compmap"
	"github.com/Farzin312/waypost/internal/config"
	"github.com/Farzin312/waypost/internal/guard"
	"github.com/Farzin312/waypost/internal/lockfile"
	"github.com/Farzin312/waypost/internal/presets"
	"github.com/Farzin312/waypost/internal/project"
	"github.com/Farzin312/waypost/internal/repopath"
	"github.com/Farzin312/waypost/internal/repoview"
	"github.com/Farzin312/waypost/internal/repowrite"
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

func (s *inspection) blockAuthorizationChanges(raw []byte, resolved *config.ResolvedConfig) bool {
	const hint = "review and publish through waypost upgrade --apply"
	add := func(detail string) { s.add("authorization_changed", lockfile.LockFileName, detail, hint) }
	if raw == nil {
		if slices.ContainsFunc(resolved.Effective.Providers, func(p config.ProviderConfig) bool { return p.Authorized }) ||
			slices.ContainsFunc(resolved.Effective.Skills, func(s config.SkillRef) bool { return s.Authorized }) {
			add("missing lock for authorized providers or skills")
			return true
		}
		return false
	}
	locked, digest, err := lockfile.ParseBytes(raw)
	if err != nil {
		s.add("lock_stale", lockfile.LockFileName, err.Error(), "restore the previous lockfile")
		return true
	}
	validation := lockfile.VerifyParsed(locked, digest, resolved)
	if len(validation.AuthorizationEscalation) > 0 {
		for _, finding := range validation.AuthorizationEscalation {
			add(finding)
		}
		return true
	}
	candidate := lockfile.Generate(resolved)
	providersChanged := !slices.Equal(locked.Providers, candidate.Providers)
	skillsChanged := !slices.Equal(locked.Skills, candidate.Skills)
	if providersChanged {
		add("provider definitions changed")
	}
	if skillsChanged {
		add("skill definitions changed")
	}
	return providersChanged || skillsChanged
}

func Run(repo string, opts Options) (Report, error) {
	abs, err := filepath.Abs(repo)
	if err != nil {
		return Report{}, err
	}
	repo, err = filepath.EvalSymlinks(abs)
	if err != nil {
		return Report{}, err
	}
	if opts.Apply && opts.Ref != "" {
		return Report{}, errors.New("--ref is read-only")
	}
	var tx *repowrite.Transaction
	if opts.Apply {
		var close func()
		tx, close, err = repowrite.Acquire(repo)
		if err != nil {
			return Report{}, err
		}
		defer close()
	} else if opts.Ref == "" {
		if err := repowrite.CheckReady(repo); err != nil {
			return Report{}, err
		}
	}
	var view *repoview.View
	if opts.Ref == "" {
		view, err = repoview.Working(repo)
	} else {
		store := repoview.NewStore(repo)
		defer store.Close()
		view, err = store.Commit(opts.Ref)
	}
	if err != nil {
		return Report{}, err
	}
	raw, err := view.Read(config.ConfigFileName, repopath.MaxPolicyBytes)
	if err != nil {
		return Report{}, err
	}
	rawLock, _, lockErr := view.Lookup(lockfile.LockFileName, repopath.MaxPolicyBytes)
	lock, digest, _ := lockfile.ParseBytes(rawLock)
	load := config.LoadOptions{
		Mode: "ci", HasRootBytes: true, OverrideRootRaw: raw, PinnedRemoteSHAs: lockfile.PinnedRemoteSHAs(lock),
		PinnedBuiltins: lockfile.PinnedBuiltins(lock), RequirePinnedRemote: opts.Offline || opts.Ref != "", RequireBuiltinAnchor: opts.Ref != "", Offline: opts.Offline, ReadOnly: !opts.Apply,
	}
	load.RepoFileReader = func(rel string) ([]byte, bool, error) { return view.Lookup(rel, repopath.MaxPolicyBytes) }
	res, err := config.Load(repo, load)
	if err != nil {
		return Report{}, err
	}
	state, err := inspect(view, res, nil, nil, time.Now().UTC())
	if err != nil {
		return Report{}, err
	}
	if lockErr == nil && !repowrite.Same(rawLock, state.lockRaw) {
		return Report{}, errors.New("lock changed during sync")
	}
	if opts.UIOnly || opts.PrepareChecks {
		if lockErr != nil || lock == nil || !lockfile.VerifyParsed(lock, digest, res).Valid {
			return Report{}, errors.New("prepare requires a current lock, review waypost sync first")
		}
		if opts.UIOnly {
			for _, check := range state.uiChecks {
				if check.RequiresBin != "waypost-ui" {
					return Report{}, errors.New("review the waypost:ui script with waypost sync before applying")
				}
			}
		}
		for _, item := range state.Items {
			if integrityError(item.Kind) {
				return Report{}, fmt.Errorf("cannot prepare checks with %s. Review waypost sync", item.Kind)
			}
		}
		state.additions = nil
		state.Items = slices.DeleteFunc(state.Items, func(item Item) bool { return !opts.UIOnly || item.Kind != "ui_check_missing" })
		if opts.PrepareChecks && len(state.starter.Checks) > 0 {
			state.add("starter_checks", "checks", state.starter.Message, applyHint)
		}
	}
	if !opts.Apply || !state.Pending() {
		return state.Report, nil
	}
	err = state.apply(repo, tx, raw, res, load)
	return state.Report, err
}

func integrityError(kind string) bool {
	switch kind {
	case "baseline_error", "guard_baseline_error", "agents_baseline_error", "proof_link_error", "reference_error", "manifest_error", "pin_source_error", "authorization_changed":
		return true
	}
	return false
}

func (s *inspection) apply(repo string, tx *repowrite.Transaction, raw []byte, res *config.ResolvedConfig, load config.LoadOptions) error {
	var mutations []repowrite.Mutation
	initial := raw
	for _, item := range s.Items {
		if integrityError(item.Kind) {
			return nil
		}
	}
	refreshLock := false
	for _, item := range s.Items {
		if item.Kind == "lock_stale" {
			if item.Hint != applyHint {
				return nil
			}
			refreshLock = true
		}
	}
	doc, err := parseDocument(raw)
	if err != nil {
		return err
	}
	var edited []int
	for i := range s.Items {
		item := &s.Items[i]
		if item.Hint != applyHint {
			continue
		}
		switch item.Kind {
		case "stale_component":
			if doc.removeComponent(item.Subject) {
				edited = append(edited, i)
			} else {
				item.Hint = "remove the component from its source config"
				item.Fixable = false
			}
		case "starter_checks":
			if err := doc.addStarterChecks(s.starter); err != nil {
				return err
			}
			edited = append(edited, i)
		case "ui_check_missing":
			if err := doc.wireUI(s.uiChecks[item.Subject], res.Effective.Policy.TrustPaths); err != nil {
				item.Hint, item.Fixable = err.Error(), false
				continue
			}
			edited = append(edited, i)
		case "pin_drift":
			if doc.updatePin(item.Subject, s.pinVersions[item.Subject]) {
				edited = append(edited, i)
			} else {
				item.Hint = "update the pin in its source config"
				item.Fixable = false
			}
		}
	}

	if len(s.additions) > 0 {
		seq, ok := doc.sequence("components")
		if !ok {
			for i := range s.Items {
				if _, found := s.additions[s.Items[i].Subject]; s.Items[i].Kind == "unmapped_dir" && found {
					s.Items[i].Hint = "declare this component in an editable components list"
					s.Items[i].Fixable = false
				}
			}
		} else {
			candidate := res.Effective
			for _, i := range edited {
				if s.Items[i].Kind == "stale_component" {
					id := s.Items[i].Subject
					candidate.Components = withoutComponent(candidate.Components, id)
				}
			}
			candidate.Components = slices.Clone(candidate.Components)
			for _, rel := range sortedKeys(s.additions) {
				candidate.Components = append(candidate.Components, s.additions[rel])
			}
			if err := inferDependencies(s.view, candidate, s.additions); err != nil {
				return err
			}
			for i, item := range s.Items {
				if c, found := s.additions[item.Subject]; item.Kind == "unmapped_dir" && found {
					if err := appendComponent(seq, c); err != nil {
						return err
					}
					edited = append(edited, i)
				}
			}
		}
	}

	// Recheck before changing a baseline if this sync will also change ownership.
	var baselineItem *Item
	for i := range s.Items {
		if s.Items[i].Kind == "baseline_shrink" || s.Items[i].Kind == "baseline_graduate" {
			baselineItem = &s.Items[i]
			break
		}
	}
	if baselineItem != nil && len(edited) > 0 {
		load.OverrideRootRaw, err = doc.marshal()
		if err != nil {
			return err
		}
		candidate, err := config.Load(repo, load)
		if err != nil {
			return err
		}
		s.baseline, err = analyze(repo, &candidate.Effective)
		if err != nil {
			return err
		}
		if len(s.baseline.ScanErrors) > 0 || len(s.baseline.Violations) > 0 {
			baselineItem.Hint = "run: waypost graph --check-boundaries after the config changes"
			baselineItem.Fixable = false
			baselineItem = nil
		}
	}
	graduate := baselineItem != nil && s.baseline.GrandfatheredCount == 0
	if graduate && !doc.graduate() {
		baselineItem.Hint = "promote to enforce in the source config"
		baselineItem.Fixable = false
		baselineItem = nil
		graduate = false
	}

	if len(edited) > 0 || graduate {
		raw, err = doc.marshal()
		if err != nil {
			return err
		}
	}
	load.OverrideRootRaw = raw
	candidate, err := config.Load(repo, load)
	if err != nil {
		return err
	}
	// Inherited inputs may have changed during planning. Compare the final
	// candidate against the same previously authorized lock before publication.
	if s.blockAuthorizationChanges(s.lockRaw, candidate) {
		return nil
	}

	if err := project.ValidateProofs(s.view, &candidate.Effective); err != nil {
		return err
	}
	cm, err := compmap.BuildWithOptions(repo, &candidate.Effective, nil, compmap.BuildOptions{View: s.view})
	if err != nil {
		return err
	}
	if err := project.ValidateReferences(&candidate.Effective, cm); err != nil {
		return err
	}
	if !bytes.Equal(initial, raw) {
		mutations = append(mutations, repowrite.Mutation{Path: config.ConfigFileName, Old: initial, New: raw})
	}
	if len(edited) > 0 || graduate || refreshLock {
		data, err := lockfile.Marshal(lockfile.Generate(candidate))
		if err != nil {
			return err
		}
		parsed, digest, err := lockfile.ParseBytes(data)
		if err != nil {
			return err
		}
		if !lockfile.VerifyParsed(parsed, digest, candidate).Valid {
			return errors.New("sync candidate lock failed validation")
		}
		if !repowrite.Same(data, s.lockRaw) {
			mutations = append(mutations, repowrite.Mutation{Path: lockfile.LockFileName, Old: s.lockRaw, New: data})
		}
	}
	if baselineItem != nil {
		rel := res.Effective.Boundaries.BaselinePath()
		previous, err := archgraph.ParseBaseline(s.baselineRaw)
		if err != nil {
			return err
		}
		var data []byte
		if !graduate {
			data, err = archgraph.EncodeBaseline(s.baseline.Grandfathered())
			if err != nil {
				return err
			}
			parsed, err := archgraph.ParseBaseline(data)
			if err != nil {
				return err
			}
			if archgraph.BaselineExpansion(previous, parsed) > 0 {
				return errors.New("sync candidate would expand the baseline")
			}
		}
		mutations = append(mutations, repowrite.Mutation{Path: rel, Old: s.baselineRaw, New: data})
	}
	for _, input := range []repowrite.Mutation{{Path: config.ConfigFileName, Old: initial}, {Path: lockfile.LockFileName, Old: s.lockRaw}} {
		live, err := repowrite.Read(repo, input.Path)
		if err != nil || !repowrite.Same(live, input.Old) {
			return fmt.Errorf("%s changed during sync", input.Path)
		}
	}
	if res.Effective.Boundaries != nil {
		rel := res.Effective.Boundaries.BaselinePath()
		live, err := repowrite.Read(repo, rel)
		if err != nil || !repowrite.Same(live, s.baselineRaw) {
			return fmt.Errorf("%s changed during sync", rel)
		}
	}
	if err := tx.Commit(mutations...); err != nil {
		return err
	}
	for _, i := range edited {
		s.Items[i].Applied = true
	}
	for _, m := range mutations {
		if m.Path == lockfile.LockFileName {
			s.LockRefreshed = true
		}
	}
	if refreshLock {
		for i := range s.Items {
			if s.Items[i].Kind == "lock_stale" {
				s.Items[i].Applied = true
			}
		}
	}
	if baselineItem != nil {
		baselineItem.Applied = true
	}
	return nil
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

// inspectAdvice appends its items directly, because add blocks on any kind it
// does not know.
func (s *inspection) inspectAdvice(inventory *agentgov.Inventory, cfg *config.Config, now time.Time) {
	for _, f := range advice.Inspect(s.view, cfg, inventory, now).Findings {
		s.Items = append(s.Items, Item{Kind: f.Code, Subject: f.Subject, Detail: f.Message, Hint: f.Hint, Severity: "advisory"})
	}
}

func (s *inspection) inspectGovernance(inventory *agentgov.Inventory, cfg *config.Config, cm *compmap.Map, now time.Time) {
	if cfg.AgentsPolicy == nil {
		return
	}
	report, baseline := inventory.Inspect(cfg, cm, now)
	for _, f := range report.Findings {
		// inspectAdvice lists the markers, with or without a governance policy.
		if f.Grandfathered || f.Code == "expired_inline_crutch" || f.Code == "invalid_inline_crutch" {
			continue
		}
		severity, hint := "advisory", "run waypost skills for details"
		if !f.Advisory && report.Mode != "warn" {
			severity = "blocking"
		}
		if f.Code == "superseded_definition" {
			hint = "prune the definition after validating the replacement"
		}
		if command := agentgov.RetireCommand(f.Subject); command != "" {
			switch f.Code {
			case "superseded_definition":
				hint = "after validating the replacement, run " + command
			case "expired_crutch":
				hint = "extend review_after if still needed, or run " + command
			}
		}
		s.Items = append(s.Items, Item{Kind: f.Code, Subject: f.Subject, Detail: f.Message, Hint: hint, Severity: severity})
	}
	if report.Mode != "ratchet" || baseline == nil || report.Blocking > 0 || report.Incomplete {
		return
	}
	current := report.CurrentBaseline()
	kind, detail, hint := "", "", ""
	switch {
	case len(current.Entries) == 0:
		kind, detail, hint = "agents_baseline_graduate", "no governed debt remains", "promote agents_policy.mode to enforce and remove the baseline"
	case current.Expansion(baseline) > 0:
		kind, detail, hint = "agents_baseline_shrink", "governance debt has decreased", "run waypost skills baseline --write"
	}
	if kind != "" {
		s.Items = append(s.Items, Item{Kind: kind, Subject: cfg.AgentsPolicy.Baseline, Detail: detail, Hint: hint, Severity: "advisory"})
	}
}

func (s *inspection) inspectUIChecks(cfg *config.Config) {
	if slices.Contains(cfg.DisableChecks, agentgov.UIStaticCheckID) {
		return
	}
	if slices.ContainsFunc(cfg.Checks, func(c config.Check) bool {
		return (c.Workdir == "" || c.Workdir == ".") && agentgov.IsUICheck(c)
	}) {
		return
	}
	checks, needsSetup := agentgov.UIChecks(s.view, agentgov.UIPackages(s.view), false)
	if needsSetup && len(checks) == 0 && !slices.ContainsFunc(cfg.Checks, agentgov.IsUICheck) {
		s.add("ui_unwired", agentgov.UIStaticCheckID, "UI detected without a contract or check", "run: waypost prepare --apply")
	}
	s.uiChecks = make(map[string]config.Check)
	for _, check := range checks {
		if slices.Contains(cfg.DisableChecks, check.ID) || slices.ContainsFunc(cfg.Checks, func(c config.Check) bool {
			return c.ID == check.ID || c.Workdir == check.Workdir && agentgov.IsUICheck(c)
		}) {
			continue
		}
		s.uiChecks[check.ID] = check
		s.add("ui_check_missing", check.ID, "the detected UI contract or waypost:ui script has no static check", applyHint)
	}
}

func (s *inspection) inspectGuard(cfg *config.Config) {
	if cfg.GuardPolicy == nil || cfg.GuardPolicy.Defaults().Mode != "ratchet" {
		return
	}
	report, baseline := guard.Inspect(s.view, cfg.GuardPolicy, nil)
	for _, message := range report.Diagnostics {
		s.Items = append(s.Items, Item{Kind: "guard_baseline_error", Subject: cfg.GuardPolicy.Defaults().Baseline,
			Detail: message, Hint: "run waypost guard for details", Severity: "blocking"})
	}
	if baseline == nil || report.Blocking > 0 || len(report.Diagnostics) > 0 {
		return
	}
	current := report.CurrentBaseline()
	kind, detail, hint := "", "", ""
	switch {
	case len(current.Entries) == 0:
		kind, detail, hint = "guard_baseline_graduate", "no guard debt remains", "promote guard_policy.mode to enforce and remove the baseline"
	case current.Expansion(baseline) > 0:
		kind, detail, hint = "guard_baseline_shrink", "guard debt has decreased", "run waypost guard baseline --write"
	}
	if kind != "" {
		s.Items = append(s.Items, Item{Kind: kind, Subject: cfg.GuardPolicy.Defaults().Baseline, Detail: detail, Hint: hint, Severity: "advisory"})
	}
}
