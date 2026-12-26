package staleness

import "github.com/Farzin312/waypost/internal/config"

// activeGuards lists what the policy enforces at present, as id and as kind:id.
// Decisions and outcomes both name their guards this way.
func activeGuards(cfg *config.Config) map[string]bool {
	names := make(map[string]bool)
	add := func(kind, id string) { names[id], names[kind+":"+id] = true, true }
	// A built-in check guards something only while the policy turns it on.
	add("check", config.StalenessCheckID)
	if cfg.GuardPolicy != nil {
		add("check", config.GuardCheckID)
	}
	if cfg.AgentsPolicy != nil {
		add("check", "agent-governance")
	}
	for _, c := range cfg.Checks {
		add("check", c.ID)
	}
	for _, r := range cfg.Rules {
		add("rule", r.ID)
	}
	if cfg.Boundaries.IsEnabled() {
		add("check", "waypost-boundaries")
		for _, r := range cfg.Boundaries.Rules {
			add("boundary", r.ID)
		}
	}
	for _, r := range cfg.Retirements {
		add("retirement", r.ID)
	}
	return names
}
