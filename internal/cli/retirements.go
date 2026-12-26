package cli

import (
	"encoding/json"
	"fmt"
	"io"
	"time"

	"github.com/Farzin312/waypost/internal/config"
	"github.com/Farzin312/waypost/internal/decisions"
	"github.com/Farzin312/waypost/internal/project"
	"github.com/Farzin312/waypost/internal/staleness"
)

const (
	maxRetirementNotes = 8
	retirementBytes    = 2 << 10
	maxStaleItems      = 12
)

// retirementNote tells an agent what not to bring back.
type retirementNote struct {
	ID         string `json:"id"`
	Retired    string `json:"retired"`
	ReplacedBy string `json:"replaced_by,omitempty"`
	Decision   string `json:"decision,omitempty"`
}

func (n retirementNote) String() string {
	text := n.ID + ": " + n.Retired + " is retired"
	if n.ReplacedBy != "" {
		text += ", use " + n.ReplacedBy
	}
	if n.Decision != "" {
		text += " (decision " + n.Decision + ")"
	}
	return text
}

// retirementNotes returns the notes that apply to the paths, or all of them
// without paths, and the number left out.
func retirementNotes(cfg *config.Config, paths []string) ([]retirementNote, int) {
	if cfg == nil || len(cfg.Retirements) == 0 {
		return nil, 0
	}
	selected := staleness.Select(cfg.Retirements, paths)
	var notes []retirementNote
	for _, r := range selected[:min(len(selected), maxRetirementNotes)] {
		next := append(notes, retirementNote{clip(r.ID, 96), clip(r.Retired, 160), clip(r.ReplacedBy, 240), clip(r.Decision, 120)})
		if raw, err := json.Marshal(next); err != nil || len(raw) > retirementBytes {
			break
		}
		notes = next
	}
	return notes, len(selected) - len(notes)
}

func (r *ContextChanged) addRetirements(cfg *config.Config, paths []string) {
	notes, omitted := retirementNotes(cfg, paths)
	r.Retirements = notes
	if omitted > 0 {
		r.Omitted["retirements"] = omitted
	}
	if cfg != nil && len(cfg.Retirements) > 0 {
		r.SelectedChecks = append(r.SelectedChecks, config.StalenessCheckID)
	}
}

func (r *ReviewOutput) addRetirements(c *changeInspection) {
	notes, omitted := retirementNotes(c.project.Config(), c.snap.AffectedPaths)
	r.Retirements = notes
	if omitted > 0 {
		r.Omitted["retirements"] = omitted
	}
}

func renderContextRetirements(w io.Writer, o *ContextOutput) {
	if len(o.Retirements) == 0 {
		return
	}
	fmt.Fprintf(w, "\nRetired (%d", len(o.Retirements))
	if o.RetirementsOmitted > 0 {
		fmt.Fprintf(w, " shown, +%d more", o.RetirementsOmitted)
	}
	fmt.Fprintln(w, "):")
	for _, note := range o.Retirements {
		fmt.Fprintf(w, "  - %s\n", safeText(note.String(), true))
	}
}

// staleReferences lists what this change touches and leaves stale.
func (c *changeInspection) staleReferences() []string {
	cfg := c.project.Config()
	if cfg == nil || len(c.snap.AffectedPaths) == 0 {
		return nil
	}
	var items []string
	for _, f := range staleness.Inspect(staleness.Input{View: c.project.View, Retirements: cfg.Retirements, Config: cfg, Now: time.Now()}).Findings {
		if f.Path == config.ConfigFileName {
			continue
		}
		for _, rel := range f.In(c.snap.AffectedPaths) {
			f.Path = rel
			items = append(items, f.Code+" "+f.Place()+" "+f.Subject)
		}
	}
	return items
}

// checkStaleness has no base tree, so a ratchet only warns here. verify
// compares it with the base.
func (r *doctorReport) checkStaleness(p *project.Snapshot, now time.Time) {
	report := staleness.Inspect(staleness.Input{View: p.View, Retirements: p.Config().Retirements, Config: p.Config(), Now: now})
	if n := len(p.Config().Retirements); n > 0 {
		r.summary("retirements", fmt.Sprintf("%d declared", n), report.Blocking(), len(report.Findings))
	}
	for i, f := range report.Findings {
		if i == maxStaleItems {
			r.add("WARN", "stale_reference", fmt.Sprintf("%d more findings are not listed", len(report.Findings)-i))
			break
		}
		status := "WARN"
		if f.Blocking {
			status = "FAIL"
		}
		r.add(status, f.Code, f.Place()+" "+f.Message)
	}
}

// checkOutcomes warns about recorded lessons that no longer hold. The rest of
// the list is routine and belongs to waypost outcomes and sync.
func (r *doctorReport) checkOutcomes(p *project.Snapshot, now time.Time) {
	shown := 0
	for _, f := range staleness.Outcomes(p.View, p.Config(), decisions.ReadOutcomes(p.View), now) {
		switch f.Code {
		case "outcomes_unreadable", "outcome_remedy_missing", "outcome_regressed", "outcome_scope_unmatched":
		default:
			continue
		}
		if shown++; shown > maxStaleItems {
			r.add("WARN", f.Code, "more outcomes need attention, run waypost sync")
			return
		}
		r.add("WARN", f.Code, f.Subject+" "+f.Message+"; "+staleness.NextRemedy(f))
	}
}
