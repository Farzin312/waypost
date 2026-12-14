package cli

import (
	"fmt"
	"io"
	"slices"
	"strings"

	"github.com/Farzin312/waypost/internal/config"
	"github.com/Farzin312/waypost/internal/gitdiff"
	"github.com/Farzin312/waypost/internal/project"
	"github.com/Farzin312/waypost/internal/spec"
)

func preparationReuse(p *project.Snapshot) []spec.ReuseHint {
	cfg := p.Config()
	if cfg == nil || p.View.GitDir == "" || !slices.ContainsFunc(cfg.Components, func(c config.ComponentConfig) bool { return len(c.Entrypoints) > 0 }) {
		return nil
	}
	changes, err := gitdiff.InspectWorktree(p.View.Repo, "", "local", p.View.SHA)
	if err != nil {
		return nil
	}
	return spec.ReuseFor(p, p.Map.ImpactedByPaths(changes.AffectedPaths).DirectComponents)
}

func renderReuse(w io.Writer, hints []spec.ReuseHint, markdown bool) {
	if len(hints) == 0 {
		return
	}
	fmt.Fprintln(w, "Consider these project sources. Adapt what fits or make an original when it serves the brief better.")
	for _, hint := range hints {
		fmt.Fprintf(w, "- %s · %s", safeText(hint.Component, markdown), safeText(strings.Join(hint.Entrypoints, ", "), markdown))
		if hint.Description != "" {
			fmt.Fprintf(w, " · project note %q", safeText(hint.Description, markdown))
		}
		fmt.Fprintln(w)
	}
}
