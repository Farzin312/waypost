package cli

import (
	"cmp"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/Farzin312/waypost/internal/decisions"
	"github.com/Farzin312/waypost/internal/gitdiff"
	"github.com/Farzin312/waypost/internal/project"
	"github.com/Farzin312/waypost/internal/repopath"
	"github.com/Farzin312/waypost/internal/repoview"
	"github.com/Farzin312/waypost/internal/repowrite"
	"github.com/Farzin312/waypost/internal/staleness"
)

// maxShownOutcomes bounds live lessons in a route preview, context or review.
const maxShownOutcomes = 3

// OutcomesOutput is the JSON payload emitted by `waypost outcomes list`.
type OutcomesOutput struct {
	SchemaVersion string              `json:"schema_version"`
	Path          string              `json:"path"`
	Outcomes      []decisions.Outcome `json:"outcomes"`
	ClosedOmitted int                 `json:"closed_omitted,omitempty"`
	Diagnostics   []string            `json:"diagnostics,omitempty"`
}

func runOutcomes(args []string, w io.Writer) error {
	command := "list"
	if len(args) > 0 && !strings.HasPrefix(args[0], "-") {
		command, args = args[0], args[1:]
	}
	switch command {
	case "list":
		return outcomesList(args, w)
	case "add":
		return outcomesAdd(args, w)
	case "close":
		return outcomesClose(args, w)
	case "across":
		return outcomesAcross(args, w)
	}
	return fmt.Errorf("unknown outcomes command %q, use list, add, close or across", command)
}

// parseMixed accepts flags before and after the other arguments.
func parseMixed(f *flag.FlagSet, args []string, w io.Writer) ([]string, error) {
	var rest []string
	for {
		if err := parseCommandFlags(f, args, w); err != nil {
			return nil, err
		}
		if f.NArg() == 0 {
			return rest, nil
		}
		rest, args = append(rest, f.Arg(0)), f.Args()[1:]
	}
}

func outcomesList(args []string, w io.Writer) error {
	f := flag.NewFlagSet("outcomes list", flag.ContinueOnError)
	dir := f.String("dir", ".", "repository root directory")
	open := f.Bool("open", false, "leave out outcomes that are mechanized, graduated or retired")
	format := f.String("format", "text", "text or json")
	rest, err := parseMixed(f, args, w)
	if err != nil {
		return err
	}
	if len(rest) > 0 || *format != "text" && *format != "json" {
		return errors.New("invalid outcomes list arguments")
	}
	log, err := readOutcomes(*dir)
	if err != nil {
		return err
	}
	out := OutcomesOutput{SchemaVersion: "1", Path: log.Path, Outcomes: []decisions.Outcome{}, Diagnostics: log.Diagnostics}
	for _, o := range log.Outcomes {
		if *open && !o.Live() {
			out.ClosedOmitted++
			continue
		}
		out.Outcomes = append(out.Outcomes, o)
	}
	if *format == "json" {
		return writeJSON(w, out)
	}
	if len(out.Outcomes) == 0 && len(out.Diagnostics) == 0 {
		fmt.Fprintf(w, "No outcomes to show. The file is optional: waypost outcomes add starts %s.\n", out.Path)
	}
	for _, o := range out.Outcomes {
		fmt.Fprintf(w, "%s %s %s · %s\n", o.Date, o.ID, o.Status, safeText(outcomeLine(o), false))
		fmt.Fprintf(w, "  scope %s", safeText(strings.Join(o.Scope, ", "), false))
		if o.ReviewAfter != "" {
			fmt.Fprintf(w, " · review after %s", o.ReviewAfter)
		}
		if o.Shared() {
			fmt.Fprint(w, " · shared")
		}
		fmt.Fprintln(w)
	}
	if out.ClosedOmitted > 0 {
		fmt.Fprintf(w, "%d closed not shown.\n", out.ClosedOmitted)
	}
	for _, d := range out.Diagnostics {
		fmt.Fprintf(w, "Unreadable %s\n", safeText(d, false))
	}
	return nil
}

// readOutcomes opens the two fixed files. Listing the folder first could take
// minutes where there is no Git index to ask, such as a home folder.
func readOutcomes(dir string) (decisions.OutcomeLog, error) {
	root, err := os.OpenRoot(dir)
	if err != nil {
		return decisions.OutcomeLog{}, err
	}
	defer root.Close()
	return decisions.ReadOutcomesWith(func(rel string, limit int) ([]byte, error) { return repopath.ReadRoot(root, rel, limit) }), nil
}

// outcomeLine is one outcome in the words an agent needs before it repeats it.
func outcomeLine(o decisions.Outcome) string {
	line := fmt.Sprintf("%s %s (%s impact", o.Kind, o.Pattern, o.Impact)
	if o.Cost != "" {
		line += ", cost " + o.Cost
	}
	line += "): " + o.Summary
	if o.RemedyKind != "none" || o.RemedyRef != "" {
		line += " [" + strings.TrimSpace(o.RemedyKind+" "+o.RemedyRef) + "]"
	}
	return line
}

func outcomesAdd(args []string, w io.Writer) error {
	today := time.Now().UTC().Format(time.DateOnly)
	var o decisions.Outcome
	f := flag.NewFlagSet("outcomes add", flag.ContinueOnError)
	dir := f.String("dir", ".", "repository root directory")
	f.StringVar(&o.ID, "id", "", "unique id (default: the pattern and the date)")
	f.StringVar(&o.Date, "date", today, "when it was observed, YYYY-MM-DD")
	choice := func(target *string, name, value string, allowed []string) {
		f.StringVar(target, name, value, strings.Join(allowed, ", "))
	}
	choice(&o.Kind, "kind", "", decisions.OutcomeKinds)
	f.StringVar(&o.Pattern, "pattern", "", "short name shared by every repeat, such as stale-cache")
	f.Func("scope", "path, glob or component ID it applies to (repeatable)", func(s string) error { o.Scope = append(o.Scope, s); return nil })
	choice(&o.Impact, "impact", "medium", decisions.OutcomeImpacts)
	f.StringVar(&o.Cost, "cost", "", "what it cost, at most 120 characters")
	f.StringVar(&o.Summary, "summary", "", "what happened and what works, at most 240 characters")
	choice(&o.RemedyKind, "remedy-kind", "none", decisions.OutcomeRemedies)
	f.StringVar(&o.RemedyRef, "remedy-ref", "", "the check, page or commit that holds the remedy")
	choice(&o.Portability, "portability", "repo", decisions.OutcomePortables)
	choice(&o.Status, "status", "open", decisions.OutcomeStatuses)
	f.StringVar(&o.ReviewAfter, "review-after", "", "look at it again after YYYY-MM-DD")
	rest, err := parseMixed(f, args, w)
	if err != nil {
		return err
	}
	if len(rest) > 0 {
		return fmt.Errorf("unexpected outcomes argument %q", rest[0])
	}
	named := o.ID != ""
	if !named {
		o.ID = o.Pattern + "-" + o.Date
	}
	rel, err := editOutcomes(*dir, func(raw []byte, log decisions.OutcomeLog) ([]byte, error) {
		taken := func(id string) bool {
			return slices.ContainsFunc(log.Outcomes, func(have decisions.Outcome) bool { return have.ID == id })
		}
		for n, base := 2, o.ID; !named && taken(o.ID); n++ {
			o.ID = fmt.Sprintf("%s-%d", base, n)
		}
		return decisions.AddOutcome(raw, o)
	})
	if err != nil {
		return err
	}
	fmt.Fprintf(w, "Added %s to %s\n", o.ID, rel)
	planned := o.RemedyKind == "check" && o.RemedyRef != "" // it stays open until the check exists
	if o.Live() && !o.Mechanical() && !planned && o.ReviewAfter == "" {
		fmt.Fprintln(w, "No machine holds this remedy, so give it a --review-after date or it stays open for good.")
	}
	return nil
}

func outcomesClose(args []string, w io.Writer) error {
	f := flag.NewFlagSet("outcomes close", flag.ContinueOnError)
	dir := f.String("dir", ".", "repository root directory")
	status := f.String("status", "", "mechanized, graduated or retired")
	kind := f.String("remedy-kind", "", strings.Join(decisions.OutcomeRemedies, ", ")+" (default: keep it, or check when a mechanized outcome gets a --remedy-ref)")
	ref := f.String("remedy-ref", "", "the check, page or commit that holds the remedy")
	rest, err := parseMixed(f, args, w)
	if err != nil {
		return err
	}
	if len(rest) != 1 {
		return errors.New("outcomes close needs one outcome id")
	}
	if !slices.Contains([]string{"mechanized", "graduated", "retired"}, *status) {
		return errors.New("outcomes close needs --status mechanized, graduated or retired")
	}
	bare := false
	rel, err := editOutcomes(*dir, func(raw []byte, log decisions.OutcomeLog) ([]byte, error) {
		for _, o := range log.Outcomes {
			bare = bare || o.ID == rest[0] && *status == "mechanized" && *ref == "" && o.RemedyRef == ""
		}
		return decisions.CloseOutcome(raw, rest[0], *status, *kind, *ref)
	})
	if err != nil {
		return err
	}
	fmt.Fprintf(w, "Closed %s as %s in %s\n", rest[0], *status, rel)
	if bare {
		fmt.Fprintln(w, "Nothing names the check that prevents it now. Add it with --remedy-ref.")
	}
	return nil
}

// editOutcomes changes the outcomes file and nothing else.
func editOutcomes(dir string, edit func([]byte, decisions.OutcomeLog) ([]byte, error)) (string, error) {
	abs, err := filepath.Abs(dir)
	if err != nil {
		return "", err
	}
	tx, close, err := repowrite.Acquire(abs)
	if err != nil {
		return "", err
	}
	defer close()
	log, err := readOutcomes(abs)
	if err != nil {
		return "", err
	}
	old, err := repowrite.Read(abs, log.Path)
	if err != nil {
		return "", err
	}
	next, err := edit(old, log)
	if err != nil {
		return "", fmt.Errorf("%s: %w", log.Path, err)
	}
	return log.Path, tx.Commit(repowrite.Mutation{Path: log.Path, Old: old, New: next})
}

// AcrossOutput is the JSON payload emitted by `waypost outcomes across`.
type AcrossOutput struct {
	SchemaVersion string             `json:"schema_version"`
	Repositories  []acrossRepository `json:"repositories"`
	Patterns      []acrossPattern    `json:"patterns"`
}

type acrossRepository struct {
	Name        string   `json:"name"`
	Path        string   `json:"path"`
	Outcomes    int      `json:"outcomes"`
	Diagnostics []string `json:"diagnostics,omitempty"`
}

type acrossPattern struct {
	Pattern      string   `json:"pattern"`
	Repositories []string `json:"repositories"`
	Outcomes     []string `json:"outcomes"`
	Mechanical   bool     `json:"mechanical"` // a check, boundary or retirement holds it somewhere
	Suggestion   string   `json:"suggestion"`
}

const (
	suggestSkill = "Write it once in a shared or user-level skill, then close it here as graduated."
	suggestCore  = "A machine already holds it in one of them, so propose the check for Waypost itself."
)

func outcomesAcross(args []string, w io.Writer) error {
	f := flag.NewFlagSet("outcomes across", flag.ContinueOnError)
	format := f.String("format", "text", "text or json")
	dirs, err := parseMixed(f, args, w)
	if err != nil {
		return err
	}
	if *format != "text" && *format != "json" {
		return errors.New("invalid outcomes across arguments")
	}
	out := AcrossOutput{SchemaVersion: "1", Repositories: []acrossRepository{}, Patterns: []acrossPattern{}}
	seen := make(map[string]bool)
	found := make(map[string]*acrossPattern)
	for _, dir := range dirs {
		abs, err := filepath.Abs(dir)
		if err != nil {
			return err
		}
		log, err := readOutcomes(abs)
		if err != nil {
			return fmt.Errorf("%s: %w", dir, err)
		}
		// Two worktrees of one repository are one piece of evidence.
		if key := repositoryKey(abs); seen[key] {
			continue
		} else {
			seen[key] = true
		}
		repo := acrossRepository{Name: filepath.Base(abs), Path: abs, Outcomes: len(log.Outcomes), Diagnostics: log.Diagnostics}
		if slices.ContainsFunc(out.Repositories, func(r acrossRepository) bool { return r.Name == repo.Name }) {
			repo.Name = abs
		}
		out.Repositories = append(out.Repositories, repo)
		for _, o := range log.Outcomes {
			if o.Status == "retired" {
				continue
			}
			p := found[o.Pattern]
			if p == nil {
				p = &acrossPattern{Pattern: o.Pattern}
				found[o.Pattern] = p
			}
			if !slices.Contains(p.Repositories, repo.Name) {
				p.Repositories = append(p.Repositories, repo.Name)
			}
			p.Outcomes = append(p.Outcomes, repo.Name+":"+o.ID)
			p.Mechanical = p.Mechanical || o.Mechanical()
		}
	}
	if len(out.Repositories) < 2 {
		return errors.New("outcomes across needs at least two different repositories")
	}
	for _, p := range found {
		if len(p.Repositories) < 2 {
			continue
		}
		p.Suggestion = suggestSkill
		if len(p.Repositories) >= 3 && p.Mechanical {
			p.Suggestion = suggestCore
		}
		out.Patterns = append(out.Patterns, *p)
	}
	slices.SortFunc(out.Patterns, func(a, b acrossPattern) int {
		return cmp.Or(cmp.Compare(len(b.Repositories), len(a.Repositories)), cmp.Compare(a.Pattern, b.Pattern))
	})
	if *format == "json" {
		return writeJSON(w, out)
	}
	fmt.Fprintf(w, "Waypost outcomes across %d repositories\n", len(out.Repositories))
	for _, r := range out.Repositories {
		for _, d := range r.Diagnostics {
			fmt.Fprintf(w, "Unreadable %s: %s\n", safeText(r.Name, false), safeText(d, false))
		}
	}
	if len(out.Patterns) == 0 {
		fmt.Fprintln(w, "No pattern appears in more than one of them.")
	}
	for _, p := range out.Patterns {
		fmt.Fprintf(w, "- %s in %s. %s\n", p.Pattern, safeText(strings.Join(p.Repositories, ", "), false), p.Suggestion)
	}
	return nil
}

func repositoryKey(dir string) string {
	if raw, err := gitdiff.Git(dir, "rev-parse", "--path-format=absolute", "--git-common-dir", "--show-prefix"); err == nil {
		return string(raw)
	}
	if real, err := filepath.EvalSymlinks(dir); err == nil {
		return real
	}
	return dir
}

func shownOutcomes(log decisions.OutcomeLog, paths, components []string) (shown []decisions.Outcome, omitted int, notes []string) {
	shown, omitted = decisions.SelectOutcomes(log.Outcomes, paths, components, maxShownOutcomes)
	shown = slices.Clone(shown)
	for i := range shown {
		shown[i].Scope = clipList(shown[i].Scope, 4)
	}
	for _, d := range log.Diagnostics {
		notes = append(notes, "outcomes: "+d)
	}
	return shown, omitted, notes
}

func (r *ContextChanged) addOutcomes(view *repoview.View, paths, components []string) {
	shown, omitted, notes := shownOutcomes(decisions.ReadOutcomes(view), paths, components)
	r.Outcomes = shown
	if omitted > 0 {
		r.Omitted["outcomes"] = omitted
	}
	r.CoverageGaps = append(r.CoverageGaps, notes...)
}

func (r *ReviewOutput) addOutcomes(c *changeInspection) {
	log := decisions.ReadOutcomes(c.project.View)
	shown, omitted, notes := shownOutcomes(log, c.snap.AffectedPaths, r.DirectComponents)
	r.Outcomes = shown
	if omitted > 0 {
		r.Omitted["outcomes"] = omitted
	}
	c.gaps = append(c.gaps, notes...)
	r.NextRemedy = nextRemedy(c.project, log, c.snap.AffectedPaths, r.DirectComponents)
}

// nextRemedy names the first thing to repair among the outcomes that this change
// touches. Closed ones count, because their check can be the thing that is gone.
func nextRemedy(p *project.Snapshot, log decisions.OutcomeLog, paths, components []string) string {
	touched := make(map[string]bool)
	for _, o := range log.Outcomes {
		if o.Covers(paths, components) {
			touched[o.ID], touched[o.Pattern] = true, true
		}
	}
	if len(touched) == 0 {
		return ""
	}
	for _, f := range staleness.Outcomes(p.View, p.Config(), log, time.Now()) {
		if touched[f.Subject] {
			return clip(f.Subject+" "+f.Message+". Next: "+staleness.NextRemedy(f), 400)
		}
	}
	return ""
}
