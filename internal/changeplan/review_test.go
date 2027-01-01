package changeplan

import (
	"fmt"
	"reflect"
	"slices"
	"testing"

	"github.com/Farzin312/waypost/internal/compmap"
)

func reasonCodes(reasons []ReviewReason) []string {
	var codes []string
	for _, reason := range reasons {
		codes = append(codes, reason.Code)
	}
	return codes
}

func TestAssessTiers(t *testing.T) {
	one := compmap.Impact{DirectComponents: []string{"api"}}
	unmapped := compmap.Impact{UnmappedPaths: []string{"stray.go"}}
	review := func(code string) Plan {
		return Plan{Impact: one, Review: []ReviewReason{{Code: code, Items: []string{"x"}}}}
	}
	for _, tc := range []struct {
		name    string
		plan    Plan
		signals ReviewSignals
		tier    string
		codes   []string
	}{
		{"no changes", Plan{}, ReviewSignals{}, ReviewNone, nil},
		{"tested single component", Plan{Impact: one}, ReviewSignals{}, ReviewNone, nil},
		{"two components without dependents", Plan{Impact: compmap.Impact{DirectComponents: []string{"a", "b"}}}, ReviewSignals{}, ReviewNone, nil},
		{"unmapped without escalation", Plan{Impact: unmapped}, ReviewSignals{}, ReviewNone, nil},
		{"full run alone", Plan{Impact: one, Full: true}, ReviewSignals{}, ReviewNone, nil},

		{"trust path", review("trust_path"), ReviewSignals{}, ReviewDeep, []string{"trust_path"}},
		{"policy floor", review("policy_floor"), ReviewSignals{}, ReviewDeep, []string{"policy_floor"}},
		{"contract pin", review("contract_pin"), ReviewSignals{}, ReviewDeep, []string{"contract_pin"}},
		{"guard", Plan{Impact: one}, ReviewSignals{GuardFindings: []string{"unsafe_sink a.ts"}}, ReviewDeep, []string{"guard_findings"}},
		{"unmapped escalation", Plan{Impact: unmapped, Full: true}, ReviewSignals{}, ReviewDeep, []string{"unmapped_paths"}},

		{"review question", Plan{Impact: one}, ReviewSignals{ReviewOutcomes: []string{"check-copy"}}, ReviewFocused, []string{"review_outcome"}},
		{"review keeps deep", review("trust_path"), ReviewSignals{ReviewOutcomes: []string{"check-copy"}}, ReviewDeep, []string{"trust_path", "review_outcome"}},
		{"stale reference", Plan{Impact: one}, ReviewSignals{Staleness: []string{"retired_reference AGENTS.md:1 old"}}, ReviewFocused, []string{"stale_reference"}},
		{"untested", Plan{Impact: one}, ReviewSignals{Untested: []string{"api"}}, ReviewFocused, []string{"untested_components"}},
		{"dependents", Plan{Impact: compmap.Impact{DirectComponents: []string{"a"}, TransitiveDependents: []string{"b"}}}, ReviewSignals{}, ReviewFocused, []string{"cross_component_impact"}},
		{"three components", Plan{Impact: compmap.Impact{DirectComponents: []string{"a", "b", "c"}}}, ReviewSignals{}, ReviewFocused, []string{"cross_component_impact"}},
		{"ui", Plan{Impact: one}, ReviewSignals{UISurface: []string{"a.tsx"}}, ReviewFocused, []string{"ui_surface"}},
		{"media", Plan{Impact: one}, ReviewSignals{MediaSurface: []string{"episodes/a.md"}}, ReviewFocused, []string{"media_surface"}},
		{"pictures", Plan{Impact: one}, ReviewSignals{PictureSurface: []string{"public/hero.webp"}}, ReviewFocused, []string{"picture_surface"}},
		{"incomplete", Plan{}, ReviewSignals{PlanIncomplete: true}, ReviewFocused, []string{"incomplete_plan"}},

		{"deep keeps focused reasons", review("trust_path"), ReviewSignals{Untested: []string{"api"}, UISurface: []string{"a.tsx"}}, ReviewDeep,
			[]string{"trust_path", "untested_components", "ui_surface"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := Assess(tc.plan, tc.signals)
			passes := 2
			if tc.tier == ReviewNone {
				passes = 0
			}
			if got.Tier != tc.tier || got.MaxPasses != passes || !slices.Equal(reasonCodes(got.Reasons), tc.codes) || got.Reasons == nil {
				t.Fatalf("got %+v, want %s %v", got, tc.tier, tc.codes)
			}
		})
	}
}

func TestAssessReasonsAreBoundedAndDeterministic(t *testing.T) {
	var many []string
	for i := range 30 {
		many = append(many, fmt.Sprintf("c%02d", 29-i), fmt.Sprintf("c%02d", 29-i))
	}
	plan := Plan{Review: []ReviewReason{{Code: "trust_path", Items: []string{"a", "b"}, Omitted: 3}}}
	first, second := Assess(plan, ReviewSignals{Untested: many}), Assess(plan, ReviewSignals{Untested: many})
	if !reflect.DeepEqual(first, second) {
		t.Fatalf("not deterministic: %+v, %+v", first, second)
	}
	if got := first.Reasons[1]; len(got.Items) != 12 || got.Items[0] != "c00" || got.Omitted != 18 {
		t.Fatalf("reason is not sorted, unique and bounded: %+v", got)
	}
	first.Reasons[0].Items[0] = "changed"
	if plan.Review[0].Items[0] != "a" || first.Reasons[0].Omitted != 3 {
		t.Fatalf("assessment shares or alters the plan: %+v", plan.Review)
	}
	for TrimReasons(first.Reasons) {
	}
	for i, omitted := range []int{4, 29} {
		if got := first.Reasons[i]; len(got.Items) != 1 || got.Omitted != omitted {
			t.Fatalf("trimmed reason %+v, want %d omitted", got, omitted)
		}
	}
}
