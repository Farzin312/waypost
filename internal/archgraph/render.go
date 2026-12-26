package archgraph

import (
	"fmt"
	"strings"
)

// RenderText formats a concise AI-first report of the live architecture & boundary checks.
func RenderText(r *Report) string {
	var b strings.Builder
	b.WriteString(fmt.Sprintf("Waypost Architecture Graph (files=%d, imports=%d, edges=%d, cycles=%d, violations=%d, boundaries=%s)\n",
		r.FilesScanned, r.ImportsScanned, len(r.Edges), len(r.Cycles), len(r.Violations), r.BoundariesMode))
	if r.BoundariesMode == "ratchet" {
		fmt.Fprintf(&b, "  baseline: %d grandfathered, %d resolved\n", r.GrandfatheredCount, r.ResolvedBaselineCount)
	}
	if note := r.CoverageNote(); note != "" {
		fmt.Fprintf(&b, "  coverage: %s\n", note)
		if len(r.UnparsedComponents) > 0 {
			fmt.Fprintf(&b, "  imports_unknown: %s\n", strings.Join(r.UnparsedComponents, ", "))
		}
	}
	if len(r.Hubs) > 0 {
		b.WriteString(fmt.Sprintf("  high_fan_in_hubs: %s\n", strings.Join(r.Hubs, ", ")))
	}

	b.WriteString(fmt.Sprintf("\nSubsystems (%d):\n", len(r.Nodes)))
	for _, n := range r.Nodes {
		if n.FileCount == 0 && n.FanIn == 0 && n.FanOut == 0 {
			continue
		}
		b.WriteString(fmt.Sprintf("  - %s [%s, files=%d, fan_in=%d, fan_out=%d]\n", n.ID, n.Criticality, n.FileCount, n.FanIn, n.FanOut))
		if len(n.ObservedDependsOn) > 0 {
			b.WriteString(fmt.Sprintf("      imports:     %s\n", strings.Join(n.ObservedDependsOn, ", ")))
		}
		if len(n.ObservedDependedBy) > 0 {
			b.WriteString(fmt.Sprintf("      imported_by: %s\n", strings.Join(n.ObservedDependedBy, ", ")))
		}
		if len(n.UndeclaredImports) > 0 {
			b.WriteString(fmt.Sprintf("      undeclared:  %s\n", strings.Join(n.UndeclaredImports, ", ")))
		}
	}

	if len(r.Cycles) > 0 {
		b.WriteString(fmt.Sprintf("\nLive Import Cycles (%d):\n", len(r.Cycles)))
		for _, c := range r.Cycles {
			fmt.Fprintf(&b, "  - %s (witness: %s)\n", strings.Join(c.Members, ", "), strings.Join(c.Path, " -> "))
			for _, w := range c.Witnesses {
				b.WriteString(fmt.Sprintf("      at %s:%d (%q -> %s)\n", w.File, w.Line, w.Specifier, w.TargetFile))
			}
		}
	}

	if r.BoundariesMode == "off" && len(r.ScanErrors) > 0 {
		b.WriteString("\nScan errors:\n")
		for _, err := range r.ScanErrors {
			fmt.Fprintf(&b, "  - %s\n", err)
		}
	}
	if len(r.Violations) > 0 {
		b.WriteString(fmt.Sprintf("\nBoundary Violations (%d):\n", len(r.Violations)))
		maxShow := 30
		for i, v := range r.Violations {
			if i >= maxShow {
				b.WriteString(fmt.Sprintf("  ... +%d more violations\n", len(r.Violations)-maxShow))
				break
			}
			b.WriteString(fmt.Sprintf("  - [%s/%s] %s: %s\n", v.Severity, v.Kind, v.RuleID, v.Message))
		}
	}

	if len(r.Advisories) > 0 {
		fmt.Fprintf(&b, "\nAdvice (%d):\n", len(r.Advisories))
		for _, a := range r.Advisories {
			fmt.Fprintf(&b, "  - [%s] %s\n", a.Code, a.Message)
		}
	}

	if r.Blast != nil {
		b.WriteString("\nBlast Radius (--changed):\n")
		b.WriteString(fmt.Sprintf("  changed_files:        %d\n", len(r.Blast.ChangedFiles)))
		b.WriteString(fmt.Sprintf("  direct_importers:     %d\n", len(r.Blast.DirectImporters)))
		b.WriteString(fmt.Sprintf("  transitive_files:     %d\n", len(r.Blast.TransitiveFiles)))
		if len(r.Blast.DirectComponents) > 0 {
			b.WriteString(fmt.Sprintf("  direct_components:    %s\n", strings.Join(r.Blast.DirectComponents, ", ")))
		}
		if len(r.Blast.TransitiveDependents) > 0 {
			b.WriteString(fmt.Sprintf("  transitive_dependents:%s\n", " "+strings.Join(r.Blast.TransitiveDependents, ", ")))
		}
		if len(r.Blast.DirectImporters) > 0 {
			limit := len(r.Blast.DirectImporters)
			if limit > 15 {
				limit = 15
			}
			b.WriteString("  directly_affected_files:\n")
			for _, f := range r.Blast.DirectImporters[:limit] {
				b.WriteString("    - " + f + "\n")
			}
			if len(r.Blast.DirectImporters) > limit {
				b.WriteString(fmt.Sprintf("    ... +%d more\n", len(r.Blast.DirectImporters)-limit))
			}
		}
	}

	return b.String()
}
