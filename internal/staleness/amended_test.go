package staleness

import (
	"strings"
	"testing"

	"github.com/Farzin312/waypost/internal/config"
)

func TestAmendedCitationsOnlyAdvise(t *testing.T) {
	records := map[string]string{
		"docs/decisions/0001-map.md":  "---\nid: 0001\nstatus: accepted\n---\n# Map\n",
		"docs/decisions/0023-tide.md": "---\nid: 0023\nstatus: accepted\namends: 0001\n---\n# Tide\n",
	}
	for name, tc := range map[string]struct {
		text string
		want int
	}{
		"alone":       {"Follow ADR-0001.", 1},
		"link":        {"Follow [the map](docs/decisions/0001-map.md).", 1},
		"with both":   {"Follow ADR-0001, amended by ADR-0023.", 0},
		"other text":  {"Follow ADR-0001.\n\nElsewhere ADR-0023.", 1},
		"the new one": {"Follow ADR-0023.", 0},
		"neither":     {"Follow the map.", 0},
	} {
		files := map[string]string{"AGENTS.md": tc.text + "\n"}
		for rel, text := range records {
			files[rel] = text
		}
		got := Inspect(Input{View: tree(t, files), Now: today})
		if len(got.Findings) != tc.want || got.Blocking() != 0 {
			t.Errorf("%s: %v", name, got.Findings)
			continue
		}
		if tc.want == 1 && (got.Findings[0].Code != "amended_decision_cited" || !strings.Contains(got.Findings[0].Message, "0023")) {
			t.Errorf("%s: %s", name, got.Findings[0])
		}
	}
}

func TestGuardsAreLookedUpInThePolicy(t *testing.T) {
	view := tree(t, map[string]string{"docs/decisions/0001-map.md": "---\nid: 0001\nstatus: accepted\nguard: [helm, rule:keel, tide, gone]\n---\n# Map\n"})
	cfg := &config.Config{Checks: []config.Check{{ID: "helm"}}, Rules: []config.Rule{{ID: "keel"}}, Retirements: []config.Retirement{{ID: "tide"}}}
	got := Inspect(Input{View: view, Config: cfg, Now: today})
	if len(got.Findings) != 1 || got.Findings[0].Code != "decision_guard_missing" || !strings.Contains(got.Findings[0].Message, `"gone"`) || got.Blocking() != 0 {
		t.Errorf("%v", got.Findings)
	}
	if got = Inspect(Input{View: view, Now: today}); len(got.Findings) != 0 {
		t.Errorf("without a policy nothing can be looked up: %v", got.Findings)
	}
}
