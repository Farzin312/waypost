package syncer

import (
	"fmt"
	"path"
	"slices"
	"strings"

	"github.com/Farzin312/waypost/internal/archgraph"
	"github.com/Farzin312/waypost/internal/config"
)

const maxNamedConsumers = 3

// componentConsumers names the policy that still refers to a component. Sync
// keeps such a component, since removing it would break or widen that policy.
func componentConsumers(cfg *config.Config, id string) []string {
	var out []string
	add := func(kind, name string) { out = append(out, fmt.Sprintf("%s %q", kind, name)) }
	for _, check := range cfg.Checks {
		if slices.Contains(check.Components, id) {
			add("check", check.ID)
		}
	}
	for _, c := range cfg.Components {
		if slices.Contains(c.DependsOn, id) {
			add("component", c.ID)
		}
	}
	for _, pin := range cfg.Pins {
		if pin.Consumer == id || pin.ConsumerComponent == id {
			add("pin", pin.ID)
		}
	}
	for _, skill := range cfg.Skills {
		if slices.Contains(skill.Components, id) {
			add("skill", skill.ID)
		}
	}
	for _, agent := range cfg.Agents {
		if slices.Contains(agent.Components, id) {
			add("agent", agent.ID)
		}
	}
	if cfg.Boundaries != nil {
		for _, rule := range cfg.Boundaries.Rules {
			patterns := append([]string{rule.From, rule.Target}, rule.DenyDependsOn...)
			if rule.AllowDependsOn != nil {
				patterns = append(patterns, (*rule.AllowDependsOn)...)
			}
			if slices.ContainsFunc(patterns, func(p string) bool { return archgraph.MatchesComponentPattern(p, id) }) {
				add("boundary rule", rule.ID)
			}
		}
	}
	if extra := len(out) - maxNamedConsumers; extra > 0 {
		out = append(out[:maxNamedConsumers], fmt.Sprintf("%d more", extra))
	}
	return out
}

// moduleRoot takes the module above a conventional src folder. Languages such as
// Java nest every package in its own directory, and one component per package
// would bury the map.
func moduleRoot(dir string) string {
	parts := strings.Split(dir, "/")
	switch i := slices.Index(parts, "src"); {
	case i > 0:
		return path.Join(parts[:i]...)
	case i == 0:
		return "src"
	}
	return dir
}
