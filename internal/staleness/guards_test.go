package staleness

import (
	"testing"

	"github.com/Farzin312/waypost/internal/config"
	"github.com/Farzin312/waypost/internal/decisions"
	"github.com/Farzin312/waypost/internal/repoview"
)

func TestOnlyActiveChecksGuardADecision(t *testing.T) {
	t.Parallel()
	record := decisions.Record{ID: "0001", Status: "accepted", Path: "docs/decisions/0001-a.md",
		Guard: []string{"waypost-boundaries", "wall", "boundary:wall", "agent-governance", config.GuardCheckID, config.StalenessCheckID}}
	index := decisions.NewIndex(&repoview.View{Files: map[string]repoview.File{}}, []decisions.Record{record})
	on, off := true, false
	rules := []config.BoundaryRule{{ID: "wall"}}
	for name, tc := range map[string]struct {
		cfg  config.Config
		want int
	}{
		"nothing on":          {config.Config{}, 5},
		"boundaries off":      {config.Config{Boundaries: &config.BoundariesConfig{Enabled: &off, Rules: rules}}, 5},
		"boundaries on":       {config.Config{Boundaries: &config.BoundariesConfig{Enabled: &on, Rules: rules}}, 2},
		"agents and guard on": {config.Config{AgentsPolicy: &config.AgentsPolicyConfig{}, GuardPolicy: &config.GuardPolicyConfig{}}, 3},
	} {
		if got := MissingGuards(index, &tc.cfg); len(got) != tc.want {
			t.Errorf("%s: %d findings, want %d: %+v", name, len(got), tc.want, got)
		}
	}
}
