package verify

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"os"
	"os/signal"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"syscall"
	"time"

	"github.com/Farzin312/waypost/internal/agentgov"
	"github.com/Farzin312/waypost/internal/archgraph"
	"github.com/Farzin312/waypost/internal/changeplan"
	"github.com/Farzin312/waypost/internal/compmap"
	"github.com/Farzin312/waypost/internal/config"
	"github.com/Farzin312/waypost/internal/gitdiff"
	"github.com/Farzin312/waypost/internal/lockfile"
	"github.com/Farzin312/waypost/internal/policy"
	"github.com/Farzin312/waypost/internal/project"
	"github.com/Farzin312/waypost/internal/repoview"
	"github.com/Farzin312/waypost/internal/repowrite"
	"github.com/Farzin312/waypost/internal/uiprovision"
	"github.com/Farzin312/waypost/internal/version"
	"github.com/Farzin312/waypost/internal/workstate"
)

// Options configures a verification run.
type Options struct {
	Mode           string // "local" | "ci"
	Base           string
	Frozen         bool
	All            bool
	Offline        bool
	Jobs           int
	AllowBootstrap bool
	Providers      bool
}

// Run builds and validates the full verification plan before starting external work.
func Run(repoDir string, opts Options) (*Receipt, error) {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	return run(ctx, repoDir, opts)
}

func run(ctx context.Context, repoDir string, opts Options) (*Receipt, error) {
	mode := opts.Mode
	if mode == "" {
		mode = "local"
	}
	if mode != "local" && mode != "ci" {
		return nil, fmt.Errorf("unknown verification mode %q", mode)
	}
	jobs := opts.Jobs
	if jobs == 0 {
		jobs = min(2, runtime.NumCPU())
	}
	if jobs < 1 {
		return nil, fmt.Errorf("jobs must be positive")
	}

	v, started := version.Verifier(), time.Now().UTC()
	rec := &Receipt{
		ReceiptVersion: "1", SchemaVersion: v.SchemaVersion, ResolverVersion: v.ResolverVersion,
		CLIVersion: v.CLIVersion, Platform: v.Platform, GeneratedAt: started.Format(time.RFC3339),
		Authority: mode, Verifier: v, Checks: []CheckResult{},
	}
	fail := func(err error) {
		if err != nil {
			rec.Policy.PreflightFailures = append(rec.Policy.PreflightFailures, err.Error())
		}
	}
	if mode == "ci" && opts.Base == "" {
		opts.Base = os.Getenv("WAYPOST_CI_BASE")
	}
	bootstrap := false
	if mode == "ci" && (opts.Base == "" || allZero(opts.Base)) && opts.AllowBootstrap {
		bootstrap = true
		opts.Base = ""
	}
	snap, err := gitdiff.Inspect(repoDir, opts.Base, mode)
	if mode == "local" && err != nil {
		return nil, err
	}
	fail(err)
	// A half-published policy can parse and pass, so check for it as doctor does.
	fail(repowrite.CheckReady(repoDir))
	rec.Git = ReceiptGit{
		IsGitRepo: snap.IsGitRepo, HeadSHA: snap.HeadSHA, TreeHash: snap.TreeHash,
		BaseRef: snap.BaseRef, TargetSHA: snap.TargetSHA, BaseSHA: snap.BaseSHA,
		Dirty: snap.Dirty, MergeBaseError: snap.MergeBaseError,
	}
	rec.Impact.ChangedPaths = snap.AffectedPaths
	selfBase := snap.TargetSHA != "" && (snap.TargetSHA == snap.HeadSHA || snap.BaseSHA == snap.HeadSHA)
	if mode == "ci" {
		if selfBase {
			fail(errors.New("CI comparison target or merge-base points to the worktree HEAD"))
		}
		if !snap.IsGitRepo {
			fail(errors.New("CI requires a Git worktree"))
		}
		if snap.Dirty {
			fail(errors.New("CI worktree is dirty (uncommitted changes would mix live inputs with committed HEAD identity)"))
		}
		if snap.MergeBaseError != "" {
			fail(fmt.Errorf("CI diff range invalid: %s", snap.MergeBaseError))
		}
		if (!gitdiff.ValidSHA(snap.BaseSHA) || !gitdiff.ValidSHA(snap.TargetSHA)) && !bootstrap {
			fail(errors.New("CI requires a verified target base (pass --base <ref> or set WAYPOST_CI_BASE)"))
		}
	}

	store := repoview.NewStore(repoDir)
	defer store.Close()
	var head, target, prior *project.Snapshot
	var headView *repoview.View
	var fingerprint, stateError string
	var selection workstate.Selection
	if mode == "ci" {
		if gitdiff.ValidSHA(snap.HeadSHA) {
			headView, err = store.Tree(snap.HeadSHA)
		}
	} else {
		headView, err = repoview.Working(repoDir)
		if headView != nil && headView.SHA != "" {
			defer func() {
				if err := saveWorkState(headView, selection, fingerprint, stateError, rec); err != nil {
					rec.Policy.EscalationReasons = append(rec.Policy.EscalationReasons, "cannot save work state: "+err.Error())
				}
			}()
			var fingerprintErr error
			fingerprint, fingerprintErr = workstate.Fingerprint(headView)
			if fingerprintErr != nil {
				stateError = fingerprintErr.Error()
				rec.Policy.EscalationReasons = append(rec.Policy.EscalationReasons, "work state unavailable: "+stateError)
			}
		}
	}
	fail(err)
	load := config.LoadOptions{Mode: mode, RequirePinnedRemote: opts.Frozen || opts.Offline || mode == "ci", Offline: opts.Offline || len(rec.Policy.PreflightFailures) > 0}
	if headView != nil {
		head, err = project.Load(headView, load, compmap.BuildOptions{})

		fail(err)
	}
	if head == nil || head.Policy == nil {
		fail(errors.New("repository has no readable .waypost.yaml policy"))
	}
	readCommit := func(sha string) (*project.Snapshot, error) {
		if sha == "" {
			return nil, nil
		}
		view, err := store.Tree(sha)
		if err != nil {
			return nil, err
		}
		return project.Load(view, config.LoadOptions{Offline: load.Offline}, compmap.BuildOptions{})
	}
	if snap.TargetSHA != "" && (mode == "ci" || snap.TargetSHA != snap.BaseSHA) {
		target, err = readCommit(snap.TargetSHA)
		if mode == "ci" && err != nil {
			fail(fmt.Errorf("unable to load base policy floor: %w", err))
		}
	}
	if snap.BaseSHA == snap.TargetSHA && target != nil {
		prior = target
	} else if snap.BaseSHA != "" {
		prior, err = readCommit(snap.BaseSHA)
		if mode == "ci" && err != nil {
			fail(fmt.Errorf("unable to load merge-base inventory: %w", err))
		}
	}
	if mode == "ci" && target != nil && target.Policy == nil {
		if !opts.AllowBootstrap {
			fail(errors.New("CI target lacks .waypost.yaml; first adoption requires --allow-bootstrap"))
		} else {
			bootstrap = true
		}
	}
	if bootstrap {
		if err := verifyBootstrap(repoDir, snap.HeadSHA, snap.TargetSHA); err != nil {
			fail(err)
		}
	}

	lockRequired := opts.Frozen || (mode == "ci" && (head == nil || head.Config() == nil || config.BoolVal(head.Config().Policy.RequireFrozenLockInCI, true)))
	if target != nil && target.Config() != nil && config.BoolVal(target.Config().Policy.RequireFrozenLockInCI, true) && mode == "ci" {
		lockRequired = true
	}
	rec.Policy.LockRequired = lockRequired
	if head != nil && head.Policy != nil {
		count := len(head.Config().Checks)
		rec.Summary.ProjectChecks = &count
		canonical := head.Policy
		if head.Policy.LocalOverrideApplied {
			canonicalLoad := load
			canonicalLoad.Mode = "ci"
			canonicalLoad.PinnedBuiltins = lockfile.PinnedBuiltins(head.Lock)
			canonicalLoad.PinnedRemoteSHAs = lockfile.PinnedRemoteSHAs(head.Lock)
			canonical, err = config.Load(repoDir, canonicalLoad)
			fail(err)
		}
		if head.Lock != nil && canonical != nil {
			lv := lockfile.VerifyParsed(head.Lock, head.LockDigest, canonical)
			rec.Policy.LockValid = lv.Valid
			rec.Policy.LockMismatches = lv.Mismatches
			rec.Policy.AuthorizationEscalations = lv.AuthorizationEscalation
		}
		rec.Policy.LocalOverrideApplied = head.Policy.LocalOverrideApplied
		rec.Policy.LocalOverrideIgnored = head.Policy.LocalOverrideIgnored
		if mode == "ci" {
			_, err := os.Lstat(filepath.Join(repoDir, config.LocalConfigFileName))
			rec.Policy.LocalOverrideIgnored = err == nil
		}
		rec.Digests.ConfigSHA256 = head.Policy.RawRootSHA256
		rec.Digests.EffectivePolicyDigest = head.Policy.PolicyDigest
		rec.Digests.HeadPolicyDigest = head.Policy.PolicyDigest
		rec.Digests.LockDigest = head.LockDigest
		fail(project.ValidateProofs(headView, head.Config()))
		fail(project.ValidateReferences(head.Config(), head.Map))
	}
	if lockRequired && !rec.Policy.LockValid {
		fail(errors.New("frozen lockfile validation failed; aborting before executing commands"))
	}

	enforce := mode == "ci" && !selfBase && target.Config() != nil && config.BoolVal(target.Config().Policy.EnforceBaseFloorInCI, true)
	governanceFloor := mode == "ci" && !selfBase && target.Config() != nil && target.Config().AgentsPolicy != nil
	guardFloor := mode == "ci" && !selfBase && guardPolicy(target) != nil
	var retirementTarget *project.Snapshot
	if mode == "ci" && !selfBase && hasBlockingRetirement(target) {
		retirementTarget = target
	}
	var baseBaseline *archgraph.BaselineFile
	var blockingFloor []string
	boundaryPreflightOK := len(rec.Policy.PreflightFailures) == 0
	if mode == "ci" && target != nil && target.Policy != nil {
		rec.Digests.TargetPolicyDigest = target.Policy.PolicyDigest
		if (target.Lock == nil && config.BoolVal(target.Config().Policy.RequireFrozenLockInCI, true)) || (target.Lock != nil && !lockfile.VerifyParsed(target.Lock, target.LockDigest, target.Policy).Valid) {
			fail(errors.New("trusted target lock is missing or does not match resolved policy"))
		}
	}
	if enforce && head != nil && head.Config() != nil {
		fail(project.ValidateProofs(headView, target.Config()))
		var findings []string
		findings, blockingFloor, baseBaseline = policy.CompareFloor(target, head, prior)
		rec.Policy.TamperingFindings = findings
		for _, item := range blockingFloor {
			fail(errors.New(item))
		}
	}
	rec.Policy.PolicyFloorEnforced = enforce || governanceFloor || guardFloor || retirementTarget != nil
	if rec.Policy.PolicyFloorEnforced && rec.Digests.HeadPolicyDigest != "" && rec.Digests.TargetPolicyDigest != rec.Digests.HeadPolicyDigest {
		digest := sha256.Sum256([]byte("waypost-v1-base:" + rec.Digests.TargetPolicyDigest + "\x00head:" + rec.Digests.HeadPolicyDigest))
		rec.Digests.EffectivePolicyDigest = fmt.Sprintf("%x", digest)
	}

	complete := snap.IsGitRepo && snap.BaseSHA != "" && snap.MergeBaseError == "" && prior != nil
	if bootstrap {
		complete = len(rec.Policy.PreflightFailures) == 0
	}
	if mode == "local" && !snap.IsGitRepo {
		complete = false
	}
	side := func(p *project.Snapshot) changeplan.Side {
		if p == nil {
			return changeplan.Side{}
		}
		return changeplan.Side{Config: p.Config(), Map: p.Map}
	}
	buildPlan := func() changeplan.Plan {
		plan := changeplan.Create(side(prior), side(head), snap.Changes, opts.All || bootstrap, complete, false)
		if enforce {
			obligations := changeplan.Create(side(target), side(head), snap.Changes, plan.Full, complete, true)
			plan.Checks = obligations.Checks
			plan.Review = mergeReviews(plan.Review, obligations.Review)
			plan.Full = obligations.Full
			plan.TrustHits = merged(plan.TrustHits, obligations.TrustHits)
			plan.Impact.TriggeredPins = merged(plan.Impact.TriggeredPins, obligations.Impact.TriggeredPins)
		} else if governanceFloor || guardFloor {
			trust := changeplan.GovernanceTrustPaths(target.Config(), snap.AffectedPaths)
			for _, rel := range snap.AffectedPaths {
				if changeplan.GuardTrustPath(target.Config(), rel) {
					trust = append(trust, rel)
				}
			}
			if len(trust) > 0 {
				plan = changeplan.Create(side(prior), side(head), snap.Changes, true, complete, false)
				plan.TrustHits = merged(plan.TrustHits, trust)
			}
		}
		return plan
	}
	plan := buildPlan()

	if opts.Providers && head != nil && head.Config() != nil && len(rec.Policy.PreflightFailures) == 0 {
		// Discovery can select a previously unselected check.
		for _, check := range head.Config().Checks {
			if err := ValidateWorkdir(repoDir, check.Workdir); err != nil {
				fail(fmt.Errorf("check %q: %w", check.ID, err))
			}
		}
	}

	var input handoff
	if len(rec.Policy.PreflightFailures) == 0 {
		var cleanup func()
		input, cleanup, err = handoffFile(snap)
		defer cleanup()
		if mode == "ci" {
			fail(err)
		}
	}
	for _, check := range plan.Checks {
		if check.Selected {
			if err := ValidateWorkdir(repoDir, check.Check.Workdir); err != nil {
				fail(fmt.Errorf("check %q: %w", check.Check.ID, err))
			}
		}
	}

	// Static boundary diagnostics remain available when policy-floor preflight
	// blocks execution. Git and lock failures still prevent every evaluation.
	if boundaryPreflightOK && head != nil && (head.Boundaries().IsEnabled() || enforce && target.Boundaries().IsEnabled()) {
		check, scanned := checkArchitecture(target, head, enforce, baseBaseline, blockingFloor)
		rec.addCheck(check)
		if mode == "ci" && !scanned {
			fail(errors.New("CI boundary inventory could not be scanned completely"))
		}
	}

	if head != nil && head.Config() != nil && (head.Config().AgentsPolicy != nil || governanceFloor) {
		var floor *project.Snapshot
		if governanceFloor {
			floor = target
		}
		check, governanceFailures := checkGovernance(floor, head, prior, mode == "ci", started)
		rec.addCheck(check)
		rec.Policy.PreflightFailures = append(rec.Policy.PreflightFailures, governanceFailures...)
		rec.Policy.TamperingFindings = append(rec.Policy.TamperingFindings, governanceFailures...)
	}

	if guardPolicy(head) != nil || guardFloor {
		var floor *project.Snapshot
		if guardFloor {
			floor = target
		}
		check, failures := checkGuard(floor, head, prior, snap.Changes)
		rec.addCheck(check)
		rec.Policy.PreflightFailures = append(rec.Policy.PreflightFailures, failures...)
		rec.Policy.TamperingFindings = append(rec.Policy.TamperingFindings, failures...)
	}

	if check, failures, err := checkStaleness(retirementTarget, head, prior, snap.Changes, started); err != nil {
		fail(err)
	} else if check != nil {
		rec.addCheck(*check)
		rec.Policy.PreflightFailures = append(rec.Policy.PreflightFailures, failures...)
		rec.Policy.TamperingFindings = append(rec.Policy.TamperingFindings, failures...)
	}

	// A provider is opt-in. CI also requires the same tool and command on the target.
	if opts.Providers && ctx.Err() == nil && len(rec.Policy.PreflightFailures) == 0 && head != nil &&
		rec.Policy.LockValid && !rec.Policy.LocalOverrideApplied && len(head.Config().Providers) > 0 {
		options := compmap.BuildOptions{View: headView, Context: ctx, AllowProviders: mode != "ci" || enforce}
		if mode == "ci" && enforce {
			options.AllowedProviderCommands = make(map[string]string)
			for _, old := range target.Config().Providers {
				for _, current := range head.Config().Providers {
					if old.Authorized && old.ID == current.ID && old.Tool == current.Tool {
						options.AllowedProviderCommands[old.ID] = old.Command
					}
				}
			}
		}
		discovery, err := compmap.BuildWithOptions(repoDir, head.Config(), nil, options)
		if err != nil {
			fail(err)
		} else {
			rec.Policy.Providers = discovery.ProviderStatuses
			discovery.PinInputs = head.Map.PinInputs
			head.Map = discovery
			plan = buildPlan()
		}
	}
	selection = workstate.Selection{BaseSHA: snap.BaseSHA, TargetSHA: snap.TargetSHA, PlanDigest: plan.Digest(),
		Verifier: version.Build(), NextReview: agentgov.NextReview(head.Config(), started)}
	for _, r := range plan.Invariants {
		rec.Policy.ApplicableRules = append(rec.Policy.ApplicableRules, r.ID)
	}
	if enforce {
		for _, r := range target.Config().Rules {
			if r.Kind == "invariant" {
				rec.Policy.ApplicableRules = append(rec.Policy.ApplicableRules, r.ID)
			}
		}
	}
	rec.Policy.ApplicableRules = merged(rec.Policy.ApplicableRules, nil)
	rec.Policy.ReviewReasons = plan.Review
	rec.Policy.ReviewRecommended = len(plan.Review) > 0
	rec.Policy.TrustBoundaryTriggered = len(plan.TrustHits) > 0
	rec.Policy.FullRepoEscalated = plan.Full
	if len(plan.TrustHits) > 0 {
		rec.Policy.EscalationReasons = append(rec.Policy.EscalationReasons, fmt.Sprintf("trust-boundary paths modified: %q", plan.TrustHits))
	}
	if !complete {
		rec.Policy.EscalationReasons = append(rec.Policy.EscalationReasons, "change attribution incomplete")
	}
	if len(plan.Impact.UnmappedPaths) > 0 && plan.Full {
		rec.Policy.EscalationReasons = append(rec.Policy.EscalationReasons, "unmapped changed paths escalated verification")
	}
	if opts.All {
		rec.Policy.EscalationReasons = append(rec.Policy.EscalationReasons, "--all requested full verification")
	}
	rec.Impact.DirectComponents = plan.Impact.DirectComponents
	rec.Impact.TransitiveDependents = plan.Impact.TransitiveDependents
	rec.Impact.TriggeredPins = plan.Impact.TriggeredPins
	rec.Impact.UnmappedPaths = plan.Impact.UnmappedPaths

	rec.PlanComplete = complete && len(rec.Policy.PreflightFailures) == 0
	if len(rec.Policy.PreflightFailures) > 0 {
		for _, c := range plan.Checks {
			result := checkResult(c, "full")
			result.Status = StatusSkip
			result.Reason = "aborted before execution due to preflight failure"
			rec.addCheck(result)
		}
		rec.Summary.Outcome = StatusFail
		return rec, nil
	}
	baseSHA := snap.BaseSHA
	if baseSHA == "" && mode == "local" {
		// Without a default branch, gitdiff compares the worktree with HEAD.
		baseSHA = snap.HeadSHA
	}
	if missing := agentgov.PlanStarterChecks(head.View, head.Config(), head.Map); missing.Message != "" {
		rec.addCheck(CheckResult{ID: "waypost-project-checks", Command: "waypost verify (built-in)", Lane: "full", DefinitionSource: "head",
			SelectionReason: "project check discovery", Status: StatusWarn, Reason: missing.Message})
	}
	if check := checkUnwiredUI(head, prior, target, plan, store, baseSHA); check != nil {
		rec.addCheck(*check)
	}
	if ctx.Err() == nil && slices.ContainsFunc(plan.Checks, func(check changeplan.Check) bool {
		return check.Selected && check.Check.RequiresBin == uiprovision.Binary
	}) {
		cleanup := input.resolveUI(ctx, mode == "local", opts.Offline, usesSharpness(head, prior))
		defer cleanup()
	}
	safe := mode == "local" && !plan.Full && input.file != "" && safeChanges(plan, headView, head.Map)
	production := slices.ContainsFunc(plan.Changes, func(ch changeplan.Ownership) bool {
		return project.ProductionFile(ch.Path)
	})
	reportBudget := 32 << 10
	for _, result := range schedule(plan.Checks, jobs, func(check changeplan.Check) CheckResult {
		if safe && check.Selected && check.Check.LocalCommand != "" &&
			(!production || explicitTestCommand(check.Check.LocalCommand, check.Check.Workdir, headView)) {
			local := check
			local.Check.Command = check.Check.LocalCommand
			result := executeCheckContext(ctx, repoDir, local, "local_changed", input)
			if result.ExitCode != noTestsExitCode || ctx.Err() != nil {
				return result
			}
			full := executeCheckContext(ctx, repoDir, check, "full", input)
			full.DurationMS += result.DurationMS
			full.Reason = "local selector found no tests; ran full command: " + full.Reason
			return full
		}
		return executeCheckContext(ctx, repoDir, check, "full", input)
	}) {
		fitReport(&result, &reportBudget)
		rec.addCheck(result)
	}
	if rec.Summary.Passed+rec.Summary.Failed+rec.Summary.Warned == 0 {
		rec.NoWorkReason = "no checks matched the changes"
	}
	switch {
	case ctx.Err() != nil:
		rec.PlanComplete = false
		fail(ctx.Err())
		rec.Summary.Outcome = StatusFail
	case rec.Summary.Failed > 0:
		rec.Summary.Outcome = StatusFail
	case rec.Summary.Warned > 0:
		rec.Summary.Outcome = StatusWarn
	default:
		rec.Summary.Outcome = StatusPass
	}
	return rec, nil
}

func allZero(ref string) bool {
	return (len(ref) == 40 || len(ref) == 64) && strings.Trim(ref, "0") == ""
}

func verifyBootstrap(repo, head, target string) error {
	if !gitdiff.ValidSHA(head) {
		return errors.New("bootstrap requires a committed HEAD")
	}
	shallow, err := gitdiff.Git(repo, "rev-parse", "--is-shallow-repository")
	if err != nil || strings.TrimSpace(string(shallow)) != "false" {
		return errors.New("bootstrap requires complete Git history to establish prior policy")
	}
	if gitdiff.ValidSHA(target) {
		history, err := gitdiff.Git(repo, "log", "--full-history", "--format=%H", target, "--", config.ConfigFileName)
		if err != nil {
			return fmt.Errorf("bootstrap cannot establish the prior policy: %w", err)
		}
		if len(strings.Fields(string(history))) > 0 {
			return errors.New("bootstrap requires previous trees with no Waypost policy")
		}
		return nil
	}
	history, err := gitdiff.Git(repo, "log", "--full-history", "--format=%H", head, "--", config.ConfigFileName)
	if err != nil {
		return fmt.Errorf("bootstrap cannot establish the prior policy: %w", err)
	}
	for _, sha := range strings.Fields(string(history)) {
		if sha != head {
			return errors.New("bootstrap requires previous trees with no Waypost policy")
		}
	}
	return nil
}

func merged(a, b []string) []string {
	out := append(slices.Clone(a), b...)
	slices.Sort(out)
	return slices.Compact(out)
}

func mergeReviews(a, b []changeplan.ReviewReason) []changeplan.ReviewReason {
	for _, incoming := range b {
		i := slices.IndexFunc(a, func(r changeplan.ReviewReason) bool { return r.Code == incoming.Code })
		if i < 0 {
			a = append(a, incoming)
			continue
		}
		items := merged(a[i].Items, incoming.Items)
		n := min(12, len(items))
		a[i].Omitted = max(a[i].Omitted, incoming.Omitted) + len(items) - n
		a[i].Items = items[:n]
	}
	return a
}

func saveWorkState(view *repoview.View, selection workstate.Selection, fingerprint, diagnostic string, receipt *Receipt) error {
	summary := workstate.Summary{Overall: receipt.Summary.Outcome}
	for _, c := range receipt.Checks {
		if c.Status == StatusFail {
			summary.Failing = append(summary.Failing, c.ID)
		}
		if c.Required && c.Status == StatusSkip {
			summary.Unrun = append(summary.Unrun, c.ID)
		}
	}
	for _, values := range []*[]string{&summary.Failing, &summary.Unrun} {
		*values = merged(*values, nil)
		if len(*values) > 12 {
			summary.Omitted += len(*values) - 12
			*values = (*values)[:12]
		}
	}
	return workstate.Save(view, selection, fingerprint, diagnostic, summary)
}

func safeChanges(plan changeplan.Plan, view *repoview.View, cm *compmap.Map) bool {
	if len(plan.Changes) == 0 || len(plan.Impact.UnmappedPaths) > 0 {
		return false
	}
	tested := make(map[string]bool)
	for name, file := range view.Files {
		if file.Regular() && project.TestFile(name) {
			for _, owner := range cm.OwnersOf(name) {
				tested[owner] = true
			}
		}
	}
	for _, change := range plan.Changes {
		if (change.Status != "M" && change.Status != "A") || !view.Files[change.Path].Regular() {
			return false
		}
		if project.ProductionFile(change.Path) && slices.ContainsFunc(change.NewOwners, func(id string) bool { return !tested[id] }) {
			return false
		}
	}
	return true
}
