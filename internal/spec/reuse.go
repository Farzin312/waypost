package spec

import (
	"strings"
	"unicode/utf8"

	"github.com/Farzin312/waypost/internal/config"
	"github.com/Farzin312/waypost/internal/history"
	"github.com/Farzin312/waypost/internal/project"
)

// ReuseHint contains project data only. A description may mention a local
// search command, but it never grants permission to execute it.
type ReuseHint struct {
	Component   string   `json:"component"`
	Description string   `json:"description,omitempty"`
	Entrypoints []string `json:"entrypoints"`
}

// ReuseFor prefers directly touched owners, then their immediate dependencies.
// Only literal, present repository files qualify. Do not crawl asset trees or
// expand wildcard entrypoints into arbitrary samples.
func ReuseFor(p *project.Snapshot, ids []string) []ReuseHint {
	cfg := p.Config()
	if cfg == nil || len(ids) == 0 {
		return nil
	}
	byID := make(map[string]config.ComponentConfig, len(cfg.Components))
	for _, c := range cfg.Components {
		byID[c.ID] = c
	}
	seen := map[string]bool{}
	files := map[string]bool{}
	var hints []ReuseHint
	add := func(id string) {
		if seen[id] || len(hints) >= 2 {
			return
		}
		seen[id] = true
		c := byID[id]
		var paths []string
		for _, name := range c.Entrypoints {
			if files[name] || strings.ContainsAny(name, "*?[") || len(name) > 180 || history.EscapeControls(name) != name || !p.View.Files[name].Regular() {
				continue
			}
			paths = append(paths, name)
			files[name] = true
			if len(paths) == 2 {
				break
			}
		}
		if len(paths) > 0 {
			hints = append(hints, ReuseHint{bounded(id, 96), bounded(c.Description, 180), paths})
		}
	}
	for _, id := range ids {
		add(id)
	}
	for _, id := range ids {
		if len(hints) == 2 {
			break
		}
		for _, dep := range byID[id].DependsOn {
			add(dep)
		}
	}
	return hints
}

func bounded(value string, limit int) string {
	s := history.EscapeControls(strings.TrimSpace(value))
	if len(s) <= limit {
		return s
	}
	end := limit - len("...")
	for !utf8.RuneStart(s[end]) {
		end--
	}
	return s[:end] + "..."
}
