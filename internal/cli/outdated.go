package cli

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"strings"

	"github.com/Farzin312/waypost/internal/agentgov"
	"github.com/Farzin312/waypost/internal/outdated"
)

func runOutdated(args []string, stdout io.Writer) error {
	fs := flag.NewFlagSet("outdated", flag.ContinueOnError)
	dir := fs.String("dir", ".", "repository root directory")
	offline := fs.Bool("offline", false, "inspect local policy without running package tools")
	format := fs.String("format", "text", "output format: text or json")
	if err := parseCommandFlags(fs, args, stdout); err != nil {
		return err
	}
	if fs.NArg() != 0 || (*format != "text" && *format != "json") {
		return errors.New("expected no positional arguments and --format text or json")
	}
	report, err := outdated.Run(*dir, *offline)
	if report == nil {
		return err
	}
	if *format == "json" {
		return errors.Join(err, writeJSON(stdout, report))
	}
	var output strings.Builder
	fmt.Fprintf(&output, "Waypost outdated (offline=%t)\n", report.Offline)
	for _, preset := range report.StalePresets {
		fmt.Fprintf(&output, "  preset %s -> %s\n", preset.Current, preset.Latest)
	}
	for _, crutch := range report.ExpiredCrutches {
		fmt.Fprintf(&output, "  %s %s review date passed (%s)\n", crutch.Kind, crutch.ID, crutch.ReviewAfter)
	}
	for _, crutch := range report.ExpiringCrutches {
		fmt.Fprintf(&output, "  %s %s review due by %s\n", crutch.Kind, crutch.ID, crutch.ReviewAfter)
	}
	for _, d := range report.SupersededDefinitions {
		fmt.Fprintf(&output, "  %s %s superseded by %s", d.Kind, d.ID, strings.Join(d.SupersededBy, ", "))
		if command := agentgov.RetireCommand(d.Kind + ":" + d.ID); command != "" {
			fmt.Fprintf(&output, " — after validating it, run %s", command)
		}
		fmt.Fprintln(&output)
	}
	for _, ref := range report.StaleReferences {
		fmt.Fprintf(&output, "  %s %s %s\n", ref.Code, ref.Path, ref.Message)
	}
	for _, c := range report.ExpiredInlineCrutches {
		fmt.Fprintf(&output, "  inline crutch %s review date passed (%s) at %s:%d, drop it when %s\n", c.ID, c.ReviewAfter, safeText(c.Path, false), c.Line, safeText(c.DropWhen, false))
	}
	for _, o := range report.BrokenOutcomes {
		fmt.Fprintf(&output, "  %s %s %s\n", o.Code, safeText(o.Path, false), safeText(o.Message, false))
	}
	for _, o := range report.ExpiredOutcomeReviews {
		fmt.Fprintf(&output, "  outcome %s review date passed (%s), run waypost outcomes list --open\n", o.ID, o.ReviewAfter)
	}
	for _, o := range report.PortableOutcomes {
		fmt.Fprintf(&output, "  outcome %s may help other repositories (%s), compare them with waypost outcomes across\n", o.ID, o.Pattern)
	}
	for _, c := range report.LegacyReviews {
		fmt.Fprintf(&output, "  component %s (%s) review date passed (%s), run waypost cleanup\n", c.Component, c.Stage, c.ReviewAfter)
	}
	for _, pin := range report.PinNotes {
		fmt.Fprintf(&output, "  pin %s %s (declared=%s, observed=%s)", pin.ID, pin.Status,
			nonEmpty(pin.Declared, "unknown"), nonEmpty(pin.Observed, "unknown"))
		if pin.Detail != "" {
			fmt.Fprintf(&output, " — %s", pin.Detail)
		}
		fmt.Fprintln(&output)
	}
	for _, pkg := range report.OutdatedPackages {
		fmt.Fprintf(&output, "  %s %s %s -> %s (%s)\n", pkg.Ecosystem, pkg.Name, nonEmpty(pkg.Current, "unknown"), pkg.Latest, pkg.Kind)
	}
	for _, note := range report.ToolNotes {
		fmt.Fprintf(&output, "  %s: %s\n", note.Tool, note.Detail)
	}
	if err == nil && len(report.StalePresets)+len(report.ExpiredCrutches)+len(report.ExpiringCrutches)+len(report.SupersededDefinitions)+len(report.StaleReferences)+
		len(report.ExpiredInlineCrutches)+len(report.ExpiredOutcomeReviews)+len(report.PortableOutcomes)+len(report.BrokenOutcomes)+len(report.LegacyReviews)+
		len(report.OutdatedPackages)+len(report.PinNotes)+len(report.ToolNotes) == 0 {
		output.WriteString("  No findings.\n")
	}
	_, writeErr := io.WriteString(stdout, output.String())
	return errors.Join(err, writeErr)
}
