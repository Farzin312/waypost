package cli

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"strings"
	"time"

	"github.com/Farzin312/waypost/internal/cleanup"
)

// runCleanup reports. It has no flag that changes anything, on purpose.
func runCleanup(args []string, w io.Writer) error {
	f := flag.NewFlagSet("cleanup", flag.ContinueOnError)
	dir := f.String("dir", ".", "repository root directory")
	opts := cleanup.Options{Now: time.Now()}
	f.StringVar(&opts.ID, "id", "", "look at one component")
	f.StringVar(&opts.Path, "path", "", "look at one tracked file or folder, relative to the repository")
	f.StringVar(&opts.LocalDir, "local-dir", "", "measure one folder that Git does not track, relative to the repository")
	f.BoolVar(&opts.Offline, "offline", false, "do not ask the remote about archive tags")
	format := f.String("format", "text", "text or json")
	if err := parseCommandFlags(f, args, w); err != nil {
		return err
	}
	if f.NArg() != 0 {
		return fmt.Errorf("unexpected cleanup argument %q", f.Arg(0))
	}
	if *format != "text" && *format != "json" {
		return errors.New("invalid cleanup arguments")
	}
	p, close, err := readSnapshot(*dir, "")
	defer close()
	if err != nil {
		return err
	}
	report, err := cleanup.Evaluate(p, opts)
	if err != nil {
		return err
	}
	if *format == "json" {
		return writeJSON(w, report)
	}
	renderCleanup(w, report)
	return nil
}

func renderCleanup(w io.Writer, r *cleanup.Report) {
	safe := func(s string) string { return safeText(clip(s, 512), false) }
	fmt.Fprintln(w, "Waypost cleanup · advice only, nothing was changed")
	if len(r.Candidates) == 0 {
		fmt.Fprintln(w, "Nothing is archived, deprecated or past its review date. Name something with --id, --path or --local-dir.")
	}
	for _, c := range r.Candidates {
		fmt.Fprintf(w, "\n%s %s %s", strings.ToUpper(c.Disposition), strings.ReplaceAll(c.Kind, "_", " "), safe(c.ID))
		if c.Stage != "" {
			fmt.Fprintf(w, " (%s)", c.Stage)
		}
		if c.Files > 0 {
			fmt.Fprintf(w, " · %s", amount(c.Files, c.Bytes, c.AtLeast))
		}
		fmt.Fprintln(w)
		for _, reason := range c.Reasons {
			fmt.Fprintf(w, "  - %s\n", safe(reason.Detail))
		}
		if c.Recovery != nil {
			fmt.Fprintf(w, "  Recovery: %s\n", safe(c.Recovery.String()))
		}
		for _, gap := range c.CoverageGaps {
			fmt.Fprintf(w, "  Gap: %s\n", safe(gap))
		}
		for _, command := range c.Suggested {
			// Never shortened: half a command names another path.
			fmt.Fprintf(w, "  You could: %s\n", safeText(command, false))
		}
	}
	if len(r.Questions) > 0 {
		fmt.Fprintln(w, "\nQuestions for the owner")
		for n, q := range r.Questions {
			fmt.Fprintf(w, "%d. %s\n   %s\n   %s · %d active and %d test-only consumers · %s\n   Recommended: %s\n",
				n+1, q.Question, safe(strings.Join(q.Scope, ", ")), amount(q.Files, q.Bytes, false), q.Active, q.TestOnly, safe(q.Recovery), q.Recommended)
		}
		if r.QuestionsOmitted > 0 {
			fmt.Fprintf(w, "%d more after these are answered.\n", r.QuestionsOmitted)
		}
	}
	if len(r.CoverageGaps) > 0 {
		fmt.Fprintln(w, "\nCoverage gaps")
		for _, gap := range r.CoverageGaps {
			fmt.Fprintf(w, "- %s\n", safe(gap))
		}
	}
}

func amount(files int, bytes int64, atLeast bool) string {
	size, unit := float64(bytes), "B"
	for _, next := range []string{"KiB", "MiB", "GiB", "TiB"} {
		if size < 1024 {
			break
		}
		size, unit = size/1024, next
	}
	text := fmt.Sprintf("%d files, %.1f %s", files, size, unit)
	if unit == "B" {
		text = fmt.Sprintf("%d files, %d B", files, bytes)
	}
	if atLeast {
		return "at least " + text
	}
	return text
}
