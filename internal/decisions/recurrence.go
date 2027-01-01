package decisions

import (
	"cmp"
	"fmt"
	"slices"
	"strings"
)

// Covers reports whether the outcome applies to any of the paths or components.
func (o Outcome) Covers(paths, components []string) bool {
	return slices.ContainsFunc(o.Scope, func(scope string) bool { return matches(scope, paths, components) })
}

// SelectOutcomes returns the live outcomes whose scope covers the change, the
// review questions first, then by impact and date. Once a check owns a lesson it is not read again.
func SelectOutcomes(outcomes []Outcome, paths, components []string, limit int) ([]Outcome, int) {
	var out []Outcome
	for _, o := range outcomes {
		if o.Live() && o.Covers(paths, components) {
			out = append(out, o)
		}
	}
	slices.SortStableFunc(out, func(a, b Outcome) int {
		if a.NeedsReview() != b.NeedsReview() {
			if a.NeedsReview() {
				return -1
			}
			return 1
		}
		return cmp.Or(cmp.Compare(slices.Index(OutcomeImpacts, b.Impact), slices.Index(OutcomeImpacts, a.Impact)),
			cmp.Compare(b.Date, a.Date), cmp.Compare(a.ID, b.ID))
	})
	keep := min(len(out), max(0, limit))
	return out[:keep], len(out) - keep
}

// Findings is advice about the list itself. today is YYYY-MM-DD.
func (l OutcomeLog) Findings(today string) []Finding {
	var out []Finding
	add := func(code, subject, format string, args ...any) {
		out = append(out, Finding{Code: code, Path: l.Path, Subject: subject, Message: fmt.Sprintf(format, args...)})
	}
	for _, note := range l.Diagnostics {
		add("outcomes_unreadable", l.Path, "%s", note)
	}
	repeats, guards := make(map[string][]Outcome), make(map[string]Outcome)
	live := 0
	for _, o := range l.Outcomes {
		if o.Live() {
			live++
		}
		if have, ok := guards[o.Pattern]; o.Mechanical() && (!ok || o.Date > have.Date) {
			guards[o.Pattern] = o
		}
		// A review question describes what to inspect, not a new escape.
		if o.Kind == "failure" && o.RemedyKind != "review" && !o.Mechanical() && o.Status != "retired" {
			repeats[o.Pattern] = append(repeats[o.Pattern], o)
		}
		if o.ReviewDue(today) {
			add("outcome_review_due", o.ID, "was due for review on %s; close it, or say what it still teaches", o.ReviewAfter)
		}
	}
	for _, o := range l.Outcomes {
		failures := repeats[o.Pattern]
		delete(repeats, o.Pattern)
		// A check that was meant to prevent the failure outranks counting it.
		if guard, ok := guards[o.Pattern]; ok {
			escaped := slices.DeleteFunc(slices.Clone(failures), func(f Outcome) bool { return !f.Live() && f.Date <= guard.Date })
			if len(escaped) > 0 {
				held := "its remedy"
				if guard.RemedyRef != "" {
					held = guard.RemedyRef
				}
				add("outcome_regressed", o.Pattern, "was closed as mechanized (%s) and still fails (%s), so %s does not catch every case", guard.ID, outcomeIDs(escaped), held)
			}
			continue
		}
		if len(failures) > 1 {
			add("recurring_outcome", o.Pattern, "failed %d times (%s) without a mechanical guard",
				len(failures), outcomeIDs(failures))
		}
	}
	if live > MaxOpenOutcomes {
		add("outcome_bloat", l.Path, "%d outcomes are open or active (advice %d); close what a check owns and retire what no longer applies", live, MaxOpenOutcomes)
	}
	return out
}

func outcomeIDs(outcomes []Outcome) string {
	var ids []string
	for _, o := range outcomes[:min(5, len(outcomes))] {
		ids = append(ids, o.ID)
	}
	return strings.Join(ids, ", ")
}
