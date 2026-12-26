package syncer

import (
	"bytes"
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"time"

	"github.com/Farzin312/waypost/internal/archgraph"
	"github.com/Farzin312/waypost/internal/compmap"
	"github.com/Farzin312/waypost/internal/config"
	"github.com/Farzin312/waypost/internal/lockfile"
	"github.com/Farzin312/waypost/internal/project"
	"github.com/Farzin312/waypost/internal/repopath"
	"github.com/Farzin312/waypost/internal/repoview"
	"github.com/Farzin312/waypost/internal/repowrite"
)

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
