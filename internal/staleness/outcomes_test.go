package staleness

import (
	"slices"
	"testing"
	"time"

	"github.com/Farzin312/waypost/internal/config"
	"github.com/Farzin312/waypost/internal/decisions"
	"github.com/Farzin312/waypost/internal/repoview"
)

func outcomeView(names ...string) *repoview.View {
	view := &repoview.View{Files: make(map[string]repoview.File)}
	for _, rel := range names {
		view.Files[rel] = repoview.File{Path: rel, Mode: "100644"}
	}
	return view
}

func TestRemedyReferences(t *testing.T) {
	t.Parallel()
	off := false
	view := outcomeView("internal/cli/run_test.go", ".agents/skills/release/SKILL.md", ".agents/agents/auditor.md", "AGENTS.md")
	cfg := &config.Config{
		Checks: []config.Check{{ID: "go-test-race"}}, DisableChecks: []string{"lint"}, Rules: []config.Rule{{ID: "small-steps"}},
		Boundaries:  &config.BoundariesConfig{Enabled: &off, Rules: []config.BoundaryRule{{ID: "ui-wall"}}},
		Retirements: []config.Retirement{{ID: "old-name"}}, Skills: []config.SkillRef{{ID: "vendor-skill", Source: "https://example.test"}},
	}
	for ref, missing := range map[string]bool{
		"": false, "go-test-race": false, "check:go-test-race": false, "rule:small-steps": false, "retirement:old-name": false, "old-name": false,
		"skill:release": false, "release": false, "agent:auditor": false, "skill:vendor-skill": false, ".agents/skills/release/SKILL.md": false,
		"internal/cli/run_test.go": false, "internal/cli/run_test.go::TestRun": false, "internal/cli/*_test.go": false, "`internal/cli`": false,
		"go-test-race, internal/cli/run_test.go": false, "waypost-staleness": false,

		"check:gone": true, "gone-check": true, "lint": true, "boundary:ui-wall": true, "ui-wall": true, "waypost-boundaries": true, "retirement:gone": true,
		"skill:gone": true, "agent:gone": true, "internal/cli/gone_test.go": true, "internal/gone": true, "gone_test.go": true,
		"go-test-race, internal/cli/gone_test.go": true, "docs/gone.md": true,

		// None of these can be looked up here, so none may raise an alarm.
		"810efa2": false, "810efa24b5c6d7e8f9a0b1c2d3e4f5a6b7c8d9e0": false, "types": false, "a stricter type in the parser": false,
		"https://example.test/pull/4": false, "acme/app#41": false, "feature/new-parser": false, "Node.js": false, "see the review, then the parser": false,
	} {
		for status, checked := range map[string]bool{"mechanized": true, "active": true, "open": false, "graduated": false} {
			log := decisions.OutcomeLog{Path: decisions.OutcomesFile, Outcomes: []decisions.Outcome{{ID: "o", Kind: "win", Pattern: "p", Scope: []string{"."}, RemedyKind: "check", RemedyRef: ref, Status: status}}}
			got := Outcomes(view, cfg, log, time.Now())
			if want := missing && checked; (len(got) == 1) != want || want && got[0].Code != "outcome_remedy_missing" {
				t.Errorf("%s %q: %+v", status, ref, got)
			}
		}
	}
	// Without a policy nobody knows which checks exist.
	log := decisions.OutcomeLog{Outcomes: []decisions.Outcome{{ID: "o", Scope: []string{"."}, RemedyKind: "check", RemedyRef: "gone-check", Status: "mechanized"}}}
	if got := Outcomes(view, nil, log, time.Now()); len(got) != 0 {
		t.Errorf("no policy: %+v", got)
	}
}

func TestOutcomeScopes(t *testing.T) {
	t.Parallel()
	view := outcomeView("src/app/[id]/page.tsx", "go.mod", decisions.OutcomesFile)
	cfg := &config.Config{Components: []config.ComponentConfig{{ID: "web", Root: "src"}}}
	find := func(view *repoview.View, status string, scope ...string) (out []string) {
		log := decisions.OutcomeLog{Path: decisions.OutcomesFile, Outcomes: []decisions.Outcome{{ID: "o", Scope: scope, Status: status, RemedyKind: "none"}}}
		for _, f := range Outcomes(view, cfg, log, time.Now()) {
			out = append(out, f.Code)
		}
		return out
	}
	if got := find(view, "open", ".", "web", "src", "src/", "./src/app", "src/**", "src/app/[id]", "go.mod", "**/*.tsx"); len(got) != 0 {
		t.Errorf("known scopes: %q", got)
	}
	if got := find(view, "active", "srcc/typo", "nocomponent", "lib/**"); !slices.Equal(got, slices.Repeat([]string{"outcome_scope_unmatched"}, 3)) {
		t.Errorf("unknown scopes: %q", got)
	}
	if got := find(view, "mechanized", "srcc/typo"); len(got) != 0 {
		t.Errorf("nobody has to be reminded of a closed one: %q", got)
	}
	if got := find(outcomeView(config.ConfigFileName, decisions.OutcomesFile), "open", "src"); len(got) != 0 {
		t.Errorf("a new project has no files yet: %q", got)
	}
}
