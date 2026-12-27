package cli

import (
	"flag"
	"fmt"
	"io"
	"slices"
	"strings"

	"github.com/Farzin312/waypost/internal/history"
	"github.com/Farzin312/waypost/internal/verify"
)

// preflightConflicts are the verify flags that only mean something when checks
// run or a receipt is written.
var preflightConflicts = []string{"mode", "receipt", "markdown", "providers", "jobs", "allow-bootstrap"}

// checkPreflightFlags refuses a combination that the preflight would have to
// ignore, because silence would look like agreement.
func checkPreflightFlags(fs *flag.FlagSet, base string) error {
	var conflicts []string
	fs.Visit(func(f *flag.Flag) {
		if slices.Contains(preflightConflicts, f.Name) {
			conflicts = append(conflicts, "--"+f.Name)
		}
	})
	if len(conflicts) > 0 {
		return fmt.Errorf("--preflight runs no checks and writes no receipt, so it cannot be combined with %s", strings.Join(conflicts, ", "))
	}
	if strings.TrimSpace(base) == "" {
		return fmt.Errorf("--preflight requires --base REF, the branch or commit CI will compare with")
	}
	return nil
}

// preflightSwallowed reports whether another flag took --preflight as its value,
// as in `--base $BASE --preflight` with an empty BASE. The run would otherwise
// become a real one and execute project commands.
func preflightSwallowed(fs *flag.FlagSet, args []string) bool {
	set := false
	fs.Visit(func(f *flag.Flag) { set = set || f.Name == "preflight" })
	named := func(arg string) bool {
		name, _, _ := strings.Cut(arg, "=")
		return name == "--preflight" || name == "-preflight"
	}
	return named(fs.Lookup("base").Value.String()) || !set && slices.ContainsFunc(args, named)
}

func runVerifyPreflight(dir string, opts verify.Options, format string, stdout, stderr io.Writer) int {
	p, err := verify.RunPreflight(dir, opts)
	if err != nil {
		fmt.Fprintf(stderr, "waypost verify: %v\n", err)
		return 1
	}
	if format == "json" {
		if err := writeJSON(stdout, p); err != nil {
			fmt.Fprintf(stderr, "waypost verify: %v\n", err)
			return 1
		}
	} else {
		fmt.Fprint(stdout, renderPreflight(p))
	}
	if p.Verdict != verify.PreflightClear {
		return 1
	}
	return 0
}

func renderPreflight(p *verify.Preflight) string {
	var b strings.Builder
	line := func(format string, args ...any) {
		b.WriteString(history.EscapeControls(fmt.Sprintf(format, args...)) + "\n")
	}
	list := func(title string, items []string) {
		if len(items) == 0 {
			return
		}
		line("")
		line("%s", title)
		for _, item := range items {
			line("  - %s", item)
		}
	}

	line("CI base-floor preflight: %s", strings.ToUpper(p.Verdict))
	line("%d project checks ran. This is not a verification receipt.", p.ProjectChecksExecuted)
	switch p.Verdict {
	case verify.PreflightClear:
		line("CLEAR means no static CI floor blockers were found. The change is not verified.")
	case verify.PreflightBlocked:
		line("CI would refuse this change before it runs a project check, or fail it on a built-in one.")
	default:
		line("The change could not be judged in full. See the notes.")
	}
	line("head %s | target %s | merge base %s | dirty %v | target ahead %d | full repository %v",
		shortHash(p.HeadSHA), shortHash(p.TargetSHA), shortHash(p.BaseSHA), p.Dirty, p.TargetAhead, p.FullRepoEscalated)
	list("Blockers", p.Blockers)
	list("Floor findings", p.FloorFindings)
	list("Notes", p.Notes)

	if len(p.StaticChecks) > 0 {
		line("")
		line("Built-in checks")
		for _, c := range p.StaticChecks {
			line("  - %s: %s (%s)", c.ID, c.Status, c.Reason)
			if c.Status != verify.PreflightClear && c.Details != "" {
				for detail := range strings.SplitSeq(c.Details, "\n") {
					line("      %s", detail)
				}
			}
		}
	}

	line("")
	if len(p.CICommands) == 0 {
		line("CI would select no project commands.")
	} else {
		line("Project commands CI would run (not run here)")
	}
	for _, c := range p.CICommands {
		suffix := ""
		if c.Modified {
			suffix = " (modified: base and head define it differently)"
		}
		line("  - %s%s", c.ID, suffix)
		for _, r := range c.Runs {
			line("      [%s] %s", r.Source, r.Command)
			line("        %s", describeRun(r))
		}
	}

	line("")
	line("Run these yourself from the repository root (not run here)")
	for _, c := range p.CompanionCommands {
		if c.Command != "" {
			line("  - %s", c.Command)
		} else {
			line("  - arguments: %q", c.Args)
		}
		line("      %s", c.Reason)
	}
	if p.UIContractFloor != "" {
		line("UI contract floor: %s", p.UIContractFloor)
	}
	return b.String()
}

func describeRun(r verify.PreflightRun) string {
	parts := []string{"optional"}
	if r.Required {
		parts[0] = "required"
	}
	if r.FromBaseFloor {
		parts = append(parts, "kept by the base floor")
	}
	if r.Workdir != "" {
		parts = append(parts, "in "+r.Workdir)
	}
	if r.RequiresBin != "" {
		parts = append(parts, "needs "+r.RequiresBin)
	}
	if r.TimeoutSeconds > 0 {
		parts = append(parts, fmt.Sprintf("timeout %ds", r.TimeoutSeconds))
	}
	if r.Report != "" {
		parts = append(parts, "report "+r.Report)
	}
	return strings.Join(append(parts, r.SelectionReason), "; ")
}
