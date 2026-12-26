package compmap

import (
	"path/filepath"
	"slices"
	"sort"
	"strings"
)

// Impact summarizes what components, reverse dependents, and cross-repo pins are
// affected by a set of changed paths.
type Impact struct {
	DirectComponents     []string `json:"direct_components,omitempty"`
	TransitiveDependents []string `json:"transitive_dependents,omitempty"`
	TriggeredPins        []string `json:"triggered_pins,omitempty"`
	UnmappedPaths        []string `json:"unmapped_paths,omitempty"`
}

// OwnersOf returns component IDs whose declared/inferred paths match relPath.
func (m *Map) OwnersOf(relPath string) []string {
	relPath = strings.TrimPrefix(filepath.ToSlash(relPath), "./")
	owners, _ := m.pathOwners(relPath)
	return slices.Clone(owners)
}

// PrimaryOwner is the single most specific owner used for architecture edges.
func (m *Map) PrimaryOwner(relPath string) string {
	_, primary := m.pathOwners(relPath)
	return primary
}

type ownership struct {
	all     []string
	primary string
}

func (m *Map) pathOwners(relPath string) ([]string, string) {
	if m.ownerCache != nil {
		if v, ok := m.ownerCache.Load(relPath); ok {
			o := v.(ownership)
			return o.all, o.primary
		}
	}
	var primary string
	best := -1
	var owners, fallback []string
	for i, c := range m.Components {
		var matches bool
		if m.ownerPaths != nil {
			matches = MatchCompiled(m.ownerPaths[i], relPath)
		} else {
			matches = MatchAnyGlob(c.Paths, relPath)
		}
		if !matches {
			continue
		}
		catchAll := c.Root == "." && len(c.Paths) == 1 && c.Paths[0] == "**"
		score := len(c.Root) * 10
		if catchAll {
			score = 0
		}
		if c.Provenance == ProvenanceDeclared {
			score += 2
		}
		if score > best || (score == best && c.ID < primary) {
			primary, best = c.ID, score
		}
		if catchAll && c.Provenance != ProvenanceDeclared {
			fallback = append(fallback, c.ID)
		} else {
			owners = append(owners, c.ID)
		}
	}
	if len(owners) == 0 {
		owners = fallback
	}
	sort.Strings(owners)
	if m.ownerCache != nil {
		m.ownerCache.Store(relPath, ownership{owners, primary})
	}
	return owners, primary
}

// ImpactedByPaths computes direct component hits, transitive reverse dependents
// ("what builds on what changed"), triggered cross-repo pins, and unmapped paths.
func (m *Map) ImpactedByPaths(changedPaths []string) Impact {
	directSet := make(map[string]bool)
	var unmapped []string
	for _, p := range changedPaths {
		owners := m.OwnersOf(p)
		if len(owners) == 0 {
			unmapped = append(unmapped, p)
			continue
		}
		for _, id := range owners {
			directSet[id] = true
		}
	}

	rev := make(map[string][]string, len(m.Components))
	for _, c := range m.Components {
		rev[c.ID] = c.DependedBy
	}

	depSet := make(map[string]bool)
	queue := make([]string, 0, len(directSet))
	for id := range directSet {
		queue = append(queue, id)
	}
	for len(queue) > 0 {
		curr := queue[0]
		queue = queue[1:]
		for _, parent := range rev[curr] {
			if !directSet[parent] && !depSet[parent] {
				depSet[parent] = true
				queue = append(queue, parent)
			}
		}
	}

	pinSet := make(map[string]bool)
	for _, pin := range m.Pins {
		consumer := pin.ConsumerComponent
		if consumer == "" {
			consumer = pin.Consumer
		}
		if directSet[consumer] || depSet[consumer] {
			pinSet[pin.ID] = true
			continue
		}
		for _, p := range changedPaths {
			if m.PinTouched(pin, p) {
				pinSet[pin.ID] = true
				break
			}
		}
	}

	return Impact{
		DirectComponents:     mapKeysSorted(directSet),
		TransitiveDependents: mapKeysSorted(depSet),
		TriggeredPins:        mapKeysSorted(pinSet),
		UnmappedPaths:        uniqueSorted(unmapped),
	}
}
