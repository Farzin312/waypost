package archgraph

import (
	"fmt"
	"strings"
)

// RenderMermaid formats the live observed architecture graph as a clean Mermaid flowchart.
func RenderMermaid(r *Report) string {
	var b strings.Builder
	b.WriteString("flowchart LR\n")
	ids := make(map[string]bool)
	for _, n := range r.Nodes {
		ids[n.ID] = true
	}
	for _, e := range r.Edges {
		ids[e.From], ids[e.To] = true, true
	}
	nodeIDs := make(map[string]string, len(ids))
	used := make(map[string]bool, len(ids))
	for _, id := range mapKeysSorted(ids) {
		base := mermaidID(id)
		safe := base
		for suffix := 2; used[safe]; suffix++ {
			safe = fmt.Sprintf("%s_%d", base, suffix)
		}
		nodeIDs[id], used[safe] = safe, true
	}
	for _, n := range r.Nodes {
		if n.FanIn == 0 && n.FanOut == 0 && n.FileCount == 0 {
			continue
		}
		safeID := nodeIDs[n.ID]
		b.WriteString(fmt.Sprintf("  %s[\"%s (%s, %d files)\"]\n", safeID, n.ID, n.Criticality, n.FileCount))
	}
	for _, e := range r.Edges {
		b.WriteString(fmt.Sprintf("  %s -->|%d| %s\n", nodeIDs[e.From], e.ImportCount, nodeIDs[e.To]))
	}
	return b.String()
}

func mermaidID(s string) string {
	var b strings.Builder
	for _, r := range s {
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '_' {
			b.WriteRune(r)
		} else {
			b.WriteByte('_')
		}
	}
	id := b.String()
	if id == "" || id == "end" {
		return "component_" + id
	}
	return id
}
