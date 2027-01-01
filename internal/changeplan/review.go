package changeplan

import "slices"

const (
	ReviewNone    = "none"
	ReviewFocused = "focused"
	ReviewDeep    = "deep"

	maxReviewPasses = 2
)

// ReviewSignals carries the evidence that a plan alone cannot supply. The
// caller gathers it, so assessment stays free of I/O.
type ReviewSignals struct {
	Untested       []string
	GuardFindings  []string
	UISurface      []string
	MediaSurface   []string
	PictureSurface []string
	Staleness      []string
	ReviewOutcomes []string
	PlanIncomplete bool
}

type ReviewAssessment struct {
	Tier      string         `json:"tier"`
	Reasons   []ReviewReason `json:"reasons"`
	MaxPasses int            `json:"max_passes"`
}

// Assess advises how much independent review a change deserves. It never
// affects check selection, receipts or history. Reasons that call for a deep
// review come first, and a deep review also lists the focused ones.
func Assess(plan Plan, signals ReviewSignals) ReviewAssessment {
	reasons := make([]ReviewReason, 0, len(plan.Review))
	for _, reason := range plan.Review {
		// Callers clip items in place, so do not share them with the plan.
		reason.Items = slices.Clone(reason.Items)
		reasons = append(reasons, reason)
	}
	reasons = appendReason(reasons, "guard_findings", signals.GuardFindings)
	if plan.Full {
		reasons = appendReason(reasons, "unmapped_paths", plan.Impact.UnmappedPaths)
	}
	tier := ReviewNone
	if len(reasons) > 0 {
		tier = ReviewDeep
	}

	reasons = appendReason(reasons, "untested_components", signals.Untested)
	impact := slices.Clone(plan.Impact.TransitiveDependents)
	if len(plan.Impact.DirectComponents) >= 3 {
		impact = append(impact, plan.Impact.DirectComponents...)
	}
	reasons = appendReason(reasons, "cross_component_impact", impact)
	reasons = appendReason(reasons, "ui_surface", signals.UISurface)
	reasons = appendReason(reasons, "media_surface", signals.MediaSurface)
	reasons = appendReason(reasons, "picture_surface", signals.PictureSurface)
	reasons = appendReason(reasons, "stale_reference", signals.Staleness)
	reasons = appendReason(reasons, "review_outcome", signals.ReviewOutcomes)
	if signals.PlanIncomplete {
		reasons = appendReason(reasons, "incomplete_plan", []string{"change attribution is incomplete"})
	}
	if tier == ReviewNone && len(reasons) > 0 {
		tier = ReviewFocused
	}
	assessment := ReviewAssessment{Tier: tier, Reasons: reasons}
	if tier != ReviewNone {
		assessment.MaxPasses = maxReviewPasses
	}
	return assessment
}

// TrimReasons drops one item from the longest reason and counts it as omitted.
// Every reason keeps at least one item, so no trigger disappears silently.
func TrimReasons(reasons []ReviewReason) bool {
	longest := -1
	for i, reason := range reasons {
		if len(reason.Items) > 1 && (longest < 0 || len(reason.Items) > len(reasons[longest].Items)) {
			longest = i
		}
	}
	if longest < 0 {
		return false
	}
	reason := &reasons[longest]
	reason.Items = reason.Items[:len(reason.Items)-1]
	reason.Omitted++
	return true
}
