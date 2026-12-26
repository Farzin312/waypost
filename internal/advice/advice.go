// Package advice gathers the notes that sync and outdated share. Everything here
// is advisory: nothing it returns may block a command.
package advice

import (
	"fmt"
	"time"

	"github.com/Farzin312/waypost/internal/agentgov"
	"github.com/Farzin312/waypost/internal/config"
	"github.com/Farzin312/waypost/internal/decisions"
	"github.com/Farzin312/waypost/internal/repoview"
	"github.com/Farzin312/waypost/internal/staleness"
)

// Finding is one note.
type Finding struct {
	Code    string
	Subject string
	Path    string
	Line    int
	Message string
	Hint    string
}

// Outcome is re-exported for callers that read the list and nothing else.
type Outcome = decisions.Outcome

// Report keeps the source entries next to the notes about them.
type Report struct {
	Findings []Finding
	// Due holds the live outcomes past their review date, Portable the live ones
	// marked as useful to other repositories.
	Due, Portable []Outcome
	// Broken holds the notes about outcomes whose remedy or scope no longer holds.
	Broken   []Finding
	Crutches []agentgov.InlineCrutch // expired markers inside pages
	Legacy   []config.ComponentConfig
}

const cleanupHint = "run waypost cleanup"

// Decisions covers the links between records and the recorded outcomes. They
// need no policy, so cfg can be nil.
func Decisions(view *repoview.View, cfg *config.Config, now time.Time) Report {
	var r Report
	today := now.UTC().Format(time.DateOnly)
	index := decisions.NewIndex(view, decisions.Discover(view).Records)
	links := staleness.MissingGuards(index, cfg)
	for _, f := range index.Consistency() {
		if f.Code == "decision_amends_missing" {
			links = append(links, f)
		}
	}
	for _, f := range links {
		r.Findings = append(r.Findings, Finding{Code: f.Code, Subject: f.Subject, Path: f.Path, Message: "decision " + f.Subject + " " + f.Message, Hint: "edit " + f.Path})
	}
	log := decisions.ReadOutcomes(view)
	for _, f := range staleness.Outcomes(view, cfg, log, now) {
		note := Finding{Code: f.Code, Subject: f.Subject, Path: f.Path, Message: f.Subject + " " + f.Message, Hint: staleness.NextRemedy(f)}
		r.Findings = append(r.Findings, note)
		switch f.Code {
		case "outcome_remedy_missing", "outcome_regressed", "outcome_scope_unmatched":
			r.Broken = append(r.Broken, note)
		}
	}
	for _, o := range log.Outcomes {
		if o.ReviewDue(today) {
			r.Due = append(r.Due, o)
		}
		if o.Live() && o.Shared() {
			r.Portable = append(r.Portable, o)
		}
	}
	return r
}

// Lifecycle lists the components whose review date has passed. It reads the
// policy only.
func (r *Report) Lifecycle(cfg *config.Config, now time.Time) {
	if cfg == nil {
		return
	}
	for _, c := range cfg.Components {
		if c.Lifecycle.Legacy() && c.Lifecycle.ReviewDue(now) {
			r.Legacy = append(r.Legacy, c)
			r.Findings = append(r.Findings, Finding{Code: "legacy_review_due", Subject: c.ID, Path: c.Root,
				Message: fmt.Sprintf("component %s (%s) was due for review on %s", c.ID, c.Lifecycle.EffectiveStage(), c.Lifecycle.ReviewAfter), Hint: cleanupHint})
		}
	}
}

// Inline lists the markers inside pages that are expired or unreadable.
func (r *Report) Inline(inventory *agentgov.Inventory, now time.Time) {
	today := now.UTC().Format(time.DateOnly)
	for _, c := range inventory.InlineCrutches() {
		switch {
		case c.Problem != "":
			r.Findings = append(r.Findings, Finding{Code: "invalid_inline_crutch", Subject: c.Path, Path: c.Path, Line: c.Line,
				Message: fmt.Sprintf("%s:%d has a waypost:crutch marker that cannot be read: %s", c.Path, c.Line, c.Problem), Hint: "correct the marker"})
		case c.Expired(today):
			r.Crutches = append(r.Crutches, c)
			r.Findings = append(r.Findings, Finding{Code: "expired_inline_crutch", Subject: c.ID, Path: c.Path, Line: c.Line,
				Message: fmt.Sprintf("%s:%d crutch %s was due for review on %s", c.Path, c.Line, c.ID, c.ReviewAfter), Hint: "drop it when " + c.DropWhen})
		}
	}
}

// Inspect gathers everything.
func Inspect(view *repoview.View, cfg *config.Config, inventory *agentgov.Inventory, now time.Time) Report {
	r := Decisions(view, cfg, now)
	r.Lifecycle(cfg, now)
	r.Inline(inventory, now)
	return r
}

// Gather is Inspect for a caller that has no inventory yet.
func Gather(view *repoview.View, cfg *config.Config, now time.Time) Report {
	return Inspect(view, cfg, agentgov.Scan(view), now)
}
