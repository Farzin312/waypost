package cli

import (
	"fmt"
	"io"

	"github.com/Farzin312/waypost/internal/archgraph"
	"github.com/Farzin312/waypost/internal/compmap"
	"github.com/Farzin312/waypost/internal/config"
	"github.com/Farzin312/waypost/internal/repoview"
	"github.com/Farzin312/waypost/internal/repowrite"
)

func updateGraphBaseline(view *repoview.View, cm *compmap.Map, boundaries *config.BoundariesConfig, tx *repowrite.Transaction, stderr io.Writer) (*archgraph.Report, error) {
	repo := view.Repo
	rel := boundaries.BaselinePath()
	if err := config.ValidateBaselinePath(repo, rel); err != nil {
		return nil, err
	}
	old, err := repowrite.Read(repo, rel)
	if err != nil {
		return nil, err
	}
	report, err := archgraph.AnalyzeLive(repo, cm, boundaries, archgraph.AnalyzeOptions{View: view})
	if err != nil {
		return nil, err
	}
	if len(report.ScanErrors) > 0 {
		return nil, fmt.Errorf("cannot update baseline after an incomplete scan: %s", report.ScanErrors[0])
	}
	raw, err := archgraph.EncodeBaseline(report.Violations)
	if err != nil {
		return nil, err
	}
	if err := tx.Commit(repowrite.Mutation{Path: rel, Old: old, New: raw}); err != nil {
		return nil, err
	}
	baseline, err := archgraph.ParseBaseline(raw)
	if err != nil {
		return nil, err
	}
	fmt.Fprintf(stderr, "waypost graph: wrote %d baseline entries to %s\n", len(baseline.Entries), rel)
	if report.BoundariesMode == "ratchet" {
		archgraph.EvaluateBoundariesWithBaseline(report, baseline)
	}
	return report, nil
}
