package decisions

import (
	"slices"
	"strings"
	"testing"
)

// A remedy that is only planned prevents nothing, and a check that let the
// failure back in is worse news than two failures without one.
func TestRecurrenceAndRegression(t *testing.T) {
	o := func(id, date, kind, remedy, status string) Outcome {
		return Outcome{ID: id, Date: date, Kind: kind, Pattern: "p", RemedyKind: remedy, RemedyRef: "the-check", Status: status}
	}
	for name, tc := range map[string]struct {
		outcomes []Outcome
		want     []string
	}{
		"planned checks still recur":         {[]Outcome{o("a", "2026-01-01", "failure", "check", "open"), o("b", "2026-01-02", "failure", "check", "active")}, []string{"recurring_outcome"}},
		"two graduates before the guard":     {[]Outcome{o("a", "2026-01-01", "failure", "skill_edit", "graduated"), o("b", "2026-01-02", "failure", "skill_edit", "graduated"), o("c", "2026-01-03", "failure", "check", "mechanized")}, nil},
		"one failure is no pattern":          {[]Outcome{o("a", "2026-01-01", "failure", "check", "open")}, nil},
		"all closed by a check":              {[]Outcome{o("a", "2026-01-01", "failure", "check", "mechanized"), o("b", "2026-01-02", "failure", "check", "mechanized")}, nil},
		"open after the check":               {[]Outcome{o("a", "2026-01-01", "failure", "check", "mechanized"), o("b", "2026-01-02", "failure", "none", "open")}, []string{"outcome_regressed"}},
		"still open from before the check":   {[]Outcome{o("a", "2026-02-01", "failure", "check", "mechanized"), o("b", "2026-01-02", "failure", "none", "active")}, []string{"outcome_regressed"}},
		"later failure, closed as a skill":   {[]Outcome{o("a", "2026-01-01", "failure", "check", "mechanized"), o("b", "2026-01-02", "failure", "skill_edit", "graduated")}, []string{"outcome_regressed"}},
		"earlier failure, closed":            {[]Outcome{o("a", "2026-02-01", "failure", "check", "mechanized"), o("b", "2026-01-02", "failure", "skill_edit", "graduated")}, nil},
		"later failure that applies no more": {[]Outcome{o("a", "2026-01-01", "failure", "check", "mechanized"), o("b", "2026-01-02", "failure", "none", "retired")}, nil},
		"a second check holds it":            {[]Outcome{o("a", "2026-01-01", "failure", "check", "mechanized"), o("b", "2026-01-02", "failure", "none", "graduated"), o("c", "2026-01-03", "failure", "check", "mechanized")}, nil},
		"a win is no failure":                {[]Outcome{o("a", "2026-01-01", "failure", "check", "mechanized"), o("b", "2026-01-02", "win", "none", "open")}, nil},
		"reported once, not as both":         {[]Outcome{o("a", "2026-01-01", "failure", "check", "mechanized"), o("b", "2026-01-02", "failure", "none", "open"), o("c", "2026-01-03", "failure", "none", "open")}, []string{"outcome_regressed"}},
	} {
		var got []string
		for _, f := range (OutcomeLog{Outcomes: tc.outcomes}).Findings("2026-06-01") {
			got = append(got, f.Code)
			if f.Subject != "p" || !strings.Contains(f.Message, "b") {
				t.Errorf("%s: names neither pattern nor outcome: %+v", name, f)
			}
		}
		if !slices.Equal(got, tc.want) {
			t.Errorf("%s: %q, want %q", name, got, tc.want)
		}
	}
}

func TestReviewQuestionsDoNotClaimAnotherEscape(t *testing.T) {
	question := Outcome{ID: "copy", Kind: "failure", Pattern: "format", RemedyKind: "review", Status: "active"}
	second := question
	second.ID, second.Status = "layout", "open"
	log := OutcomeLog{Outcomes: []Outcome{question, second}}
	if got := log.Findings("2026-12-31"); len(got) != 0 {
		t.Fatalf("two questions: %+v", got)
	}
	log.Outcomes = append(log.Outcomes, Outcome{ID: "guard", Kind: "failure", Pattern: "format", RemedyKind: "check", Status: "mechanized", RemedyRef: "tests/format.go"})
	if got := log.Findings("2026-12-31"); len(got) != 0 {
		t.Fatalf("question alongside guard: %+v", got)
	}
	log.Outcomes = append(log.Outcomes, Outcome{ID: "again", Kind: "failure", Pattern: "format", RemedyKind: "none", Status: "open"})
	if got := log.Findings("2026-12-31"); len(got) != 1 || got[0].Code != "outcome_regressed" || !strings.Contains(got[0].Message, "(again)") {
		t.Fatalf("real escape: %+v", got)
	}
}
