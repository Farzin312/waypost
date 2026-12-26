package cli

import (
	"flag"
	"fmt"
	"io"
	"path/filepath"
	"slices"
	"strings"

	"github.com/Farzin312/waypost/internal/decisions"
	"github.com/Farzin312/waypost/internal/repoview"
)

const maxChangedDecisions = 8

// DecisionsOutput is the JSON payload emitted by `waypost decisions`.
type DecisionsOutput struct {
	SchemaVersion     string             `json:"schema_version"`
	Snapshot          repoview.Identity  `json:"snapshot"`
	Decisions         []decisions.Record `json:"decisions"`
	SupersededOmitted int                `json:"superseded_omitted,omitempty"`
	Diagnostics       []string           `json:"diagnostics,omitempty"`
}

func runDecisions(args []string, w io.Writer) error {
	f := flag.NewFlagSet("decisions", flag.ContinueOnError)
	dir := f.String("dir", ".", "repository root directory")
	ref := f.String("ref", "", "Git commit snapshot")
	lens := f.String("lens", "", "show one lens, ignoring case")
	all := f.Bool("all", false, "include superseded records")
	format := f.String("format", "text", "text, markdown, or json")
	if err := parseCommandFlags(f, args, w); err != nil {
		return err
	}
	if err := readFormat(*format); err != nil {
		return err
	}
	if f.NArg() != 0 {
		return fmt.Errorf("unexpected decisions argument %q", f.Arg(0))
	}
	abs, err := filepath.Abs(*dir)
	if err != nil {
		return err
	}
	// Records stay readable when the repository has no policy or a broken one.
	store := repoview.NewStore(abs)
	defer store.Close()
	var view *repoview.View
	if *ref == "" {
		view, err = repoview.Working(abs)
	} else {
		view, err = store.Commit(*ref)
	}
	if err != nil {
		return err
	}
	found := decisions.Discover(view)
	records := found.Records
	if want := strings.TrimSpace(*lens); want != "" {
		records = slices.DeleteFunc(records, func(r decisions.Record) bool { return !strings.EqualFold(r.Lens, want) })
	}
	out := DecisionsOutput{SchemaVersion: "1", Snapshot: view.Identity, Decisions: records, Diagnostics: found.Diagnostics}
	if !*all {
		out.Decisions = decisions.Active(records)
		out.SupersededOmitted = len(records) - len(out.Decisions)
	}
	if *format == "json" {
		if out.Decisions == nil {
			out.Decisions = []decisions.Record{}
		}
		return writeJSON(w, out)
	}
	renderDecisions(w, out, *format == "markdown")
	return nil
}

func renderDecisions(w io.Writer, out DecisionsOutput, markdown bool) {
	heading(w, "Waypost decisions", markdown)
	if len(out.Decisions) == 0 {
		fmt.Fprintln(w, "No matching decision records. They are optional and live in docs/decisions/*.md, adr/*.md or design/decisions.md.")
	}
	for _, r := range out.Decisions {
		fmt.Fprint(w, "- ")
		renderDecision(w, r, "  - ", true, markdown)
	}
	if out.SupersededOmitted > 0 {
		fmt.Fprintf(w, "\n%d superseded not shown. Use --all to include them.\n", out.SupersededOmitted)
	}
	if len(out.Diagnostics) > 0 {
		fmt.Fprintln(w)
	}
	for _, d := range out.Diagnostics {
		fmt.Fprintf(w, "- Unreadable %s\n", safeText(d, markdown))
	}
}

// renderDecision writes one record after the caller's bullet. A missing status
// is stated so that readers do not assume the decision was accepted.
func renderDecision(w io.Writer, r decisions.Record, indent string, full, markdown bool) {
	if label := r.Label(); label != "" {
		fmt.Fprintf(w, "%s ", safeText(label, markdown))
	}
	fmt.Fprintf(w, "%s (%s) %s\n", safeText(r.Title, markdown), safeText(nonEmpty(r.Status, "status not recorded"), markdown), safeText(r.Path, markdown))
	for _, field := range []struct {
		name, value string
		detail      bool
	}{
		{"date", r.Date, true}, {"lens", r.Lens, true}, {"scope", strings.Join(r.Scope, ", "), true}, {"supersedes", r.Supersedes, true},
		{"amends", r.Amends, true}, {"guard", strings.Join(r.Guard, ", "), true},
		{"reopen when", r.ReopenWhen, false}, {"learned", r.Learned, false},
	} {
		if field.value != "" && (full || !field.detail) {
			fmt.Fprintf(w, "%s%s: %s\n", indent, field.name, safeText(field.value, markdown))
		}
	}
}

func (o *ContextOutput) addDecisions(view *repoview.View, limit int) {
	found := decisions.Discover(view)
	active := decisions.Active(found.Records)
	keep := min(len(active), max(0, limit))
	o.Decisions, o.DecisionsOmitted = clipDecisions(active[:keep]), len(active)-keep
	o.CoverageGaps = append(o.CoverageGaps, found.Diagnostics...)
}

func renderContextDecisions(w io.Writer, o *ContextOutput) {
	if len(o.Decisions) == 0 {
		return
	}
	fmt.Fprintf(w, "\nDecisions (%d", len(o.Decisions))
	if o.DecisionsOmitted > 0 {
		fmt.Fprintf(w, " shown, +%d more", o.DecisionsOmitted)
	}
	fmt.Fprintln(w, "):")
	for _, r := range o.Decisions {
		fmt.Fprint(w, "  - ")
		renderDecision(w, r, "      ", true, true)
	}
}

func (r *ContextChanged) addDecisions(view *repoview.View, paths, components []string) {
	found := decisions.Discover(view)
	selected, omitted := decisions.SelectForChanges(found.Records, paths, components, maxChangedDecisions)
	r.Decisions = clipDecisions(selected)
	if omitted > 0 {
		r.Omitted["decisions"] = omitted
	}
	r.CoverageGaps = append(r.CoverageGaps, found.Diagnostics...)
}

// clipDecisions bounds each field so one long record cannot crowd out the rest.
// The decisions command prints the complete text.
func clipDecisions(records []decisions.Record) []decisions.Record {
	var out []decisions.Record
	for _, r := range records {
		out = append(out, decisions.Record{
			ID: clip(r.ID, 96), Title: clip(r.Title, 160), Status: clip(r.Status, 64), Date: clip(r.Date, 32), Lens: clip(r.Lens, 64),
			Scope: clipList(r.Scope, 8), ReopenWhen: clip(r.ReopenWhen, 240), Learned: clip(r.Learned, 240), Supersedes: clip(r.Supersedes, 96), Path: clip(r.Path, 160),
			Amends: clip(r.Amends, 120), Guard: clipList(r.Guard, 4), AmendedBy: clipList(r.AmendedBy, 4),
		})
	}
	return out
}

// clipList keeps the first items and says how many it left out.
func clipList(items []string, limit int) []string {
	out := slices.Clone(items)
	if more := len(out) - limit; more > 0 {
		out = append(out[:limit], fmt.Sprintf("... +%d more", more))
	}
	for i := range out {
		out[i] = clip(out[i], 120)
	}
	return out
}
