package verify

import (
	"fmt"
	"slices"

	"github.com/Farzin312/waypost/internal/agentgov"
	"github.com/Farzin312/waypost/internal/changeplan"
	"github.com/Farzin312/waypost/internal/compmap"
	"github.com/Farzin312/waypost/internal/project"
	"github.com/Farzin312/waypost/internal/repoview"
	"github.com/Farzin312/waypost/internal/version"
	"github.com/Farzin312/waypost/internal/workstate"
)

func planSide(p *project.Snapshot) changeplan.Side {
	if p == nil {
		return changeplan.Side{}
	}
	return changeplan.Side{Config: p.Config(), Map: p.Map}
}

// plan selects the checks and reviews the changes call for.
func (v *verification) plan() changeplan.Plan {
	plan := changeplan.Create(planSide(v.prior), planSide(v.head), v.snap.Changes, v.opts.All || v.bootstrap, v.complete, false)
	if v.enforce {
		obligations := changeplan.Create(planSide(v.target), planSide(v.head), v.snap.Changes, plan.Full, v.complete, true)
		plan.Checks = obligations.Checks
		plan.Review = mergeReviews(plan.Review, obligations.Review)
		plan.Full = obligations.Full
		plan.TrustHits = merged(plan.TrustHits, obligations.TrustHits)
		plan.Impact.TriggeredPins = merged(plan.Impact.TriggeredPins, obligations.Impact.TriggeredPins)
	} else if v.governanceFloor || v.guardFloor {
		trust := changeplan.GovernanceTrustPaths(v.target.Config(), v.snap.AffectedPaths)
		for _, rel := range v.snap.AffectedPaths {
			if changeplan.GuardTrustPath(v.target.Config(), rel) {
				trust = append(trust, rel)
			}
		}
		if len(trust) > 0 {
			plan = changeplan.Create(planSide(v.prior), planSide(v.head), v.snap.Changes, true, v.complete, false)
			plan.TrustHits = merged(plan.TrustHits, trust)
		}
	}
	return plan
}

func (v *verification) recordPlan(plan changeplan.Plan) {
	v.selection = workstate.Selection{BaseSHA: v.snap.BaseSHA, TargetSHA: v.snap.TargetSHA, PlanDigest: plan.Digest(),
		Verifier: version.Build(), NextReview: agentgov.NextReview(v.head.Config(), v.started)}
	for _, r := range plan.Invariants {
		v.rec.Policy.ApplicableRules = append(v.rec.Policy.ApplicableRules, r.ID)
	}
	if v.enforce {
		for _, r := range v.target.Config().Rules {
			if r.Kind == "invariant" {
				v.rec.Policy.ApplicableRules = append(v.rec.Policy.ApplicableRules, r.ID)
			}
		}
	}
	v.rec.Policy.ApplicableRules = merged(v.rec.Policy.ApplicableRules, nil)
	v.rec.Policy.ReviewReasons = plan.Review
	v.rec.Policy.ReviewRecommended = len(plan.Review) > 0
	v.rec.Policy.TrustBoundaryTriggered = len(plan.TrustHits) > 0
	v.rec.Policy.FullRepoEscalated = plan.Full
	if len(plan.TrustHits) > 0 {
		v.rec.Policy.EscalationReasons = append(v.rec.Policy.EscalationReasons, fmt.Sprintf("trust-boundary paths modified: %q", plan.TrustHits))
	}
	if !v.complete {
		v.rec.Policy.EscalationReasons = append(v.rec.Policy.EscalationReasons, "change attribution incomplete")
	}
	if len(plan.Impact.UnmappedPaths) > 0 && plan.Full {
		v.rec.Policy.EscalationReasons = append(v.rec.Policy.EscalationReasons, "unmapped changed paths escalated verification")
	}
	if v.opts.All {
		v.rec.Policy.EscalationReasons = append(v.rec.Policy.EscalationReasons, "--all requested full verification")
	}
	v.rec.Impact.DirectComponents = plan.Impact.DirectComponents
	v.rec.Impact.TransitiveDependents = plan.Impact.TransitiveDependents
	v.rec.Impact.TriggeredPins = plan.Impact.TriggeredPins
	v.rec.Impact.UnmappedPaths = plan.Impact.UnmappedPaths

	v.rec.PlanComplete = v.complete && len(v.rec.Policy.PreflightFailures) == 0
}

// skipChecks reports every check that preflight kept from running.
func (v *verification) skipChecks(plan changeplan.Plan) {
	for _, c := range plan.Checks {
		result := checkResult(c, "full")
		result.Status = StatusSkip
		result.Reason = "aborted before execution due to preflight failure"
		v.rec.addCheck(result)
	}
	v.rec.Summary.Outcome = StatusFail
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

// saveWorkState remembers a local result for the next run.
func (v *verification) saveWorkState() {
	if v.mode != "local" || v.headView == nil || v.headView.SHA == "" {
		return
	}
	if err := saveWorkState(v.headView, v.selection, v.fingerprint, v.stateError, v.rec); err != nil {
		v.rec.Policy.EscalationReasons = append(v.rec.Policy.EscalationReasons, "cannot save work state: "+err.Error())
	}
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
