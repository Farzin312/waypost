package verify

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/Farzin312/waypost/internal/changeplan"
	"github.com/Farzin312/waypost/internal/compmap"
	"github.com/Farzin312/waypost/internal/config"
	"github.com/Farzin312/waypost/internal/gitdiff"
	"github.com/Farzin312/waypost/internal/lockfile"
	"github.com/Farzin312/waypost/internal/policy"
	"github.com/Farzin312/waypost/internal/project"
	"github.com/Farzin312/waypost/internal/repoview"
	"github.com/Farzin312/waypost/internal/repowrite"
	"github.com/Farzin312/waypost/internal/workstate"
)

// inspectGit records what is being compared. Only a local run stops on an error;
// CI reports it with the rest.
func (v *verification) inspectGit() error {
	snap, err := gitdiff.Inspect(v.repoDir, v.opts.Base, v.mode)
	if v.mode == "local" && err != nil {
		return err
	}
	v.snap = snap
	v.fail(err)
	// A half-published policy can parse and pass, so check for it as doctor does.
	v.fail(repowrite.CheckReady(v.repoDir))
	v.rec.Git = ReceiptGit{
		IsGitRepo: v.snap.IsGitRepo, HeadSHA: v.snap.HeadSHA, TreeHash: v.snap.TreeHash,
		BaseRef: v.snap.BaseRef, TargetSHA: v.snap.TargetSHA, BaseSHA: v.snap.BaseSHA,
		Dirty: v.snap.Dirty, MergeBaseError: v.snap.MergeBaseError,
	}
	v.rec.Impact.ChangedPaths = v.snap.AffectedPaths
	v.selfBase = v.snap.TargetSHA != "" && (v.snap.TargetSHA == v.snap.HeadSHA || v.snap.BaseSHA == v.snap.HeadSHA)
	if v.mode == "ci" {
		if v.selfBase {
			v.fail(errors.New("CI comparison target or merge-base points to the worktree HEAD"))
		}
		if !v.snap.IsGitRepo {
			v.fail(errors.New("CI requires a Git worktree"))
		}
		if v.snap.Dirty {
			v.fail(errors.New("CI worktree is dirty (uncommitted changes would mix live inputs with committed HEAD identity)"))
		}
		if v.snap.MergeBaseError != "" {
			v.fail(fmt.Errorf("CI diff range invalid: %s", v.snap.MergeBaseError))
		}
		if (!gitdiff.ValidSHA(v.snap.BaseSHA) || !gitdiff.ValidSHA(v.snap.TargetSHA)) && !v.bootstrap {
			v.fail(errors.New("CI requires a verified target base (pass --base <ref> or set WAYPOST_CI_BASE)"))
		}
	}
	return nil
}

func (v *verification) readHead() {
	var err error
	if v.mode == "ci" {
		if gitdiff.ValidSHA(v.snap.HeadSHA) {
			v.headView, err = v.store.Tree(v.snap.HeadSHA)
		}
	} else {
		v.headView, err = repoview.Working(v.repoDir)
		if v.headView != nil && v.headView.SHA != "" {
			var fingerprintErr error
			v.fingerprint, fingerprintErr = workstate.Fingerprint(v.headView)
			if fingerprintErr != nil {
				v.stateError = fingerprintErr.Error()
				v.rec.Policy.EscalationReasons = append(v.rec.Policy.EscalationReasons, "work state unavailable: "+v.stateError)
			}
		}
	}
	v.fail(err)
	v.load = config.LoadOptions{Mode: v.mode, RequirePinnedRemote: v.opts.Frozen || v.opts.Offline || v.mode == "ci", Offline: v.opts.Offline || len(v.rec.Policy.PreflightFailures) > 0, ReadOnly: v.readOnly}
	if v.headView != nil {
		v.head, err = project.Load(v.headView, v.load, compmap.BuildOptions{})
		v.fail(err)
	}
	if v.head == nil || v.head.Policy == nil {
		v.fail(errors.New("repository has no readable .waypost.yaml policy"))
	}
}

func (v *verification) readCommit(sha string) (*project.Snapshot, error) {
	if sha == "" {
		return nil, nil
	}
	view, err := v.store.Tree(sha)
	if err != nil {
		return nil, err
	}
	return project.Load(view, config.LoadOptions{Offline: v.load.Offline, ReadOnly: v.readOnly}, compmap.BuildOptions{})
}

// readComparison loads the trusted target and the merge base.
func (v *verification) readComparison() {
	var err error
	if v.snap.TargetSHA != "" && (v.mode == "ci" || v.snap.TargetSHA != v.snap.BaseSHA) {
		v.target, err = v.readCommit(v.snap.TargetSHA)
		if v.mode == "ci" && err != nil {
			v.fail(fmt.Errorf("unable to load base policy floor: %w", err))
		}
	}
	if v.snap.BaseSHA == v.snap.TargetSHA && v.target != nil {
		v.prior = v.target
	} else if v.snap.BaseSHA != "" {
		v.prior, err = v.readCommit(v.snap.BaseSHA)
		if v.mode == "ci" && err != nil {
			v.fail(fmt.Errorf("unable to load merge-base inventory: %w", err))
		}
	}
	if v.mode == "ci" && v.target != nil && v.target.Policy == nil {
		if !v.opts.AllowBootstrap {
			v.fail(errors.New("CI target lacks .waypost.yaml; first adoption requires --allow-bootstrap"))
		} else {
			v.bootstrap = true
		}
	}
	if v.bootstrap {
		if err := verifyBootstrap(v.repoDir, v.snap.HeadSHA, v.snap.TargetSHA); err != nil {
			v.fail(err)
		}
	}
}

// validatePolicy checks the lock and records which policy this run used.
func (v *verification) validatePolicy() {
	lockRequired := v.opts.Frozen || (v.mode == "ci" && (v.head == nil || v.head.Config() == nil || config.BoolVal(v.head.Config().Policy.RequireFrozenLockInCI, true)))
	if v.target != nil && v.target.Config() != nil && config.BoolVal(v.target.Config().Policy.RequireFrozenLockInCI, true) && v.mode == "ci" {
		lockRequired = true
	}
	v.rec.Policy.LockRequired = lockRequired
	if v.head != nil && v.head.Policy != nil {
		count := len(v.head.Config().Checks)
		v.rec.Summary.ProjectChecks = &count
		canonical := v.head.Policy
		if v.head.Policy.LocalOverrideApplied {
			canonicalLoad := v.load
			canonicalLoad.Mode = "ci"
			canonicalLoad.PinnedBuiltins = lockfile.PinnedBuiltins(v.head.Lock)
			canonicalLoad.PinnedRemoteSHAs = lockfile.PinnedRemoteSHAs(v.head.Lock)
			var err error
			canonical, err = config.Load(v.repoDir, canonicalLoad)
			v.fail(err)
		}
		if v.head.Lock != nil && canonical != nil {
			lv := lockfile.VerifyParsed(v.head.Lock, v.head.LockDigest, canonical)
			v.rec.Policy.LockValid = lv.Valid
			v.rec.Policy.LockMismatches = lv.Mismatches
			v.rec.Policy.AuthorizationEscalations = lv.AuthorizationEscalation
		}
		v.rec.Policy.LocalOverrideApplied = v.head.Policy.LocalOverrideApplied
		v.rec.Policy.LocalOverrideIgnored = v.head.Policy.LocalOverrideIgnored
		if v.mode == "ci" {
			_, err := os.Lstat(filepath.Join(v.repoDir, config.LocalConfigFileName))
			v.rec.Policy.LocalOverrideIgnored = err == nil
		}
		v.rec.Digests.ConfigSHA256 = v.head.Policy.RawRootSHA256
		v.rec.Digests.EffectivePolicyDigest = v.head.Policy.PolicyDigest
		v.rec.Digests.HeadPolicyDigest = v.head.Policy.PolicyDigest
		v.rec.Digests.LockDigest = v.head.LockDigest
		v.fail(project.ValidateProofs(v.headView, v.head.Config()))
		v.fail(project.ValidateReferences(v.head.Config(), v.head.Map))
	}
	if lockRequired && !v.rec.Policy.LockValid {
		v.fail(errors.New("frozen lockfile validation failed; aborting before executing commands"))
	}
}

// applyFloor holds the checkout to the trusted target's policy.
func (v *verification) applyFloor() {
	v.enforce = v.mode == "ci" && !v.selfBase && v.target.Config() != nil && config.BoolVal(v.target.Config().Policy.EnforceBaseFloorInCI, true)
	v.governanceFloor = v.mode == "ci" && !v.selfBase && v.target.Config() != nil && v.target.Config().AgentsPolicy != nil
	v.guardFloor = v.mode == "ci" && !v.selfBase && guardPolicy(v.target) != nil
	if v.mode == "ci" && !v.selfBase && hasBlockingRetirement(v.target) {
		v.retirementTarget = v.target
	}
	v.boundaryPreflightOK = len(v.rec.Policy.PreflightFailures) == 0
	if v.mode == "ci" && v.target != nil && v.target.Policy != nil {
		v.rec.Digests.TargetPolicyDigest = v.target.Policy.PolicyDigest
		if (v.target.Lock == nil && config.BoolVal(v.target.Config().Policy.RequireFrozenLockInCI, true)) || (v.target.Lock != nil && !lockfile.VerifyParsed(v.target.Lock, v.target.LockDigest, v.target.Policy).Valid) {
			v.fail(errors.New("trusted target lock is missing or does not match resolved policy"))
		}
	}
	if v.enforce && v.head != nil && v.head.Config() != nil {
		v.fail(project.ValidateProofs(v.headView, v.target.Config()))
		var findings []string
		findings, v.blockingFloor, v.baseBaseline = policy.CompareFloor(v.target, v.head, v.prior)
		v.rec.Policy.TamperingFindings = findings
		for _, item := range v.blockingFloor {
			v.fail(errors.New(item))
		}
	}
	v.rec.Policy.PolicyFloorEnforced = v.enforce || v.governanceFloor || v.guardFloor || v.retirementTarget != nil
	if v.rec.Policy.PolicyFloorEnforced && v.rec.Digests.HeadPolicyDigest != "" && v.rec.Digests.TargetPolicyDigest != v.rec.Digests.HeadPolicyDigest {
		digest := sha256.Sum256([]byte("waypost-v1-base:" + v.rec.Digests.TargetPolicyDigest + "\x00head:" + v.rec.Digests.HeadPolicyDigest))
		v.rec.Digests.EffectivePolicyDigest = fmt.Sprintf("%x", digest)
	}
}

func (v *verification) attributionComplete() bool {
	complete := v.snap.IsGitRepo && v.snap.BaseSHA != "" && v.snap.MergeBaseError == "" && v.prior != nil
	if v.bootstrap {
		complete = len(v.rec.Policy.PreflightFailures) == 0
	}
	if v.mode == "local" && !v.snap.IsGitRepo {
		complete = false
	}
	return complete
}

func (v *verification) validateProviderWorkdirs() {
	if v.opts.Providers && v.head != nil && v.head.Config() != nil && len(v.rec.Policy.PreflightFailures) == 0 {
		// Discovery can select a previously unselected check.
		for _, check := range v.head.Config().Checks {
			if err := ValidateWorkdir(v.repoDir, check.Workdir); err != nil {
				v.fail(fmt.Errorf("check %q: %w", check.ID, err))
			}
		}
	}
}

func (v *verification) validateSelectedWorkdirs(plan changeplan.Plan) {
	for _, check := range plan.Checks {
		if check.Selected {
			if err := ValidateWorkdir(v.repoDir, check.Check.Workdir); err != nil {
				v.fail(fmt.Errorf("check %q: %w", check.Check.ID, err))
			}
		}
	}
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
