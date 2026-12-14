package cli

import (
	"fmt"
	"io"
	"slices"
	"strings"

	"github.com/Farzin312/waypost/internal/compmap"
	"github.com/Farzin312/waypost/internal/gitdiff"
	"github.com/Farzin312/waypost/internal/project"
	"github.com/Farzin312/waypost/internal/spec"
)

func (r *preparation) findReuse(p *project.Snapshot) {
	if !slices.ContainsFunc(p.Map.Components, func(c compmap.Component) bool { return len(c.Entrypoints) > 0 }) {
		return
	}
	if p.View.GitDir != "" {
		changes, err := gitdiff.InspectWorktree(p.View.Repo, "", "local", p.View.SHA)
		if err != nil {
			r.Warnings = append(r.Warnings, "Cannot scope reusable sources to Git changes. "+clip(err.Error(), 160))
		} else {
			r.Reuse = spec.ReuseFor(p, p.Map.ImpactedByPaths(changes.AffectedPaths).DirectComponents, changes.AffectedPaths)
		}
	}
	if len(r.Reuse) == 0 {
		r.Steps = append(r.Steps, "Before building, check waypost spec --component ID for nearby sources. Reuse what fits or choose an original approach.")
	}
}

func renderReuse(w io.Writer, hints []spec.ReuseHint, markdown bool) {
	if len(hints) == 0 {
		return
	}
	fmt.Fprintln(w, "Consider these project sources. Adapt what fits or make an original when it serves the brief better.")
	for _, hint := range hints {
		fmt.Fprintf(w, "- %s · %s", safeText(hint.Component, markdown), safeText(strings.Join(hint.Entrypoints, ", "), markdown))
		if hint.Description != "" {
			fmt.Fprintf(w, ` · project note "%s"`, safeText(hint.Description, markdown))
		}
		fmt.Fprintln(w)
	}
}
