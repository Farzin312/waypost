package cli

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"path/filepath"
	"runtime"

	"github.com/Farzin312/waypost/internal/verify"
)

func runVerify(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("verify", flag.ContinueOnError)
	dir := fs.String("dir", ".", "repository root directory")
	mode := fs.String("mode", "local", "verification authority: local or ci")
	base := fs.String("base", "", "base git ref for diff and policy floor")
	frozen := fs.Bool("frozen", false, "require committed .waypost.lock to match exactly")
	offline := fs.Bool("offline", false, "restrict remote preset resolution to verified local cache")
	all := fs.Bool("all", false, "force full repository verification")
	jobs := fs.Int("jobs", min(2, runtime.NumCPU()), "maximum concurrent opted-in checks")
	bootstrap := fs.Bool("allow-bootstrap", false, "authorize first adoption without an event base")
	providers := fs.Bool("providers", false, "enable authorized legacy providers")
	receiptPath := fs.String("receipt", "", "optional path to write receipt.v1.json")
	markdownPath := fs.String("markdown", "", "optional path to write PR Markdown summary")
	format := fs.String("format", "text", "output format: text or json")
	preflight := fs.Bool("preflight", false, "report what the CI base floor would refuse or run, without running it (needs --base)")
	if err := parseCommandFlags(fs, args, stdout); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return 0
		}
		fmt.Fprintf(stderr, "waypost verify: %v\n", err)
		return 2
	}

	if fs.NArg() != 0 {
		fmt.Fprintf(stderr, "waypost verify: unexpected argument %q\n", fs.Arg(0))
		return 2
	}
	if preflightSwallowed(fs, args) {
		fmt.Fprintln(stderr, "waypost verify: --preflight was consumed as the value of another flag; --base REF requires a value (is the variable that holds it empty?)")
		return 2
	}
	if *jobs < 1 || (*format != "text" && *format != "json") {
		fmt.Fprintln(stderr, "waypost verify: jobs must be positive and format must be text or json")
		return 2
	}
	if *preflight {
		if err := checkPreflightFlags(fs, *base); err != nil {
			fmt.Fprintf(stderr, "waypost verify: %v\n", err)
			return 2
		}
	}

	absDir, err := filepath.Abs(*dir)
	if err != nil {
		fmt.Fprintf(stderr, "waypost verify: %v\n", err)
		return 1
	}

	if *preflight {
		return runVerifyPreflight(absDir, verify.Options{Base: *base, Frozen: *frozen, All: *all, Offline: *offline}, *format, stdout, stderr)
	}

	rec, err := verify.Run(absDir, verify.Options{
		Mode:    *mode,
		Base:    *base,
		Frozen:  *frozen,
		All:     *all,
		Offline: *offline,
		Jobs:    *jobs, AllowBootstrap: *bootstrap, Providers: *providers,
	})
	if err != nil {
		fmt.Fprintf(stderr, "waypost verify: %v\n", err)
		return 1
	}

	if *receiptPath != "" {
		if err := verify.WriteJSON(*receiptPath, rec); err != nil {
			fmt.Fprintf(stderr, "waypost verify: write receipt: %v\n", err)
			return 1
		}
	}
	if *markdownPath != "" {
		if err := verify.WriteArtifact(*markdownPath, []byte(verify.RenderMarkdown(rec))); err != nil {
			fmt.Fprintf(stderr, "waypost verify: write markdown: %v\n", err)
			return 1
		}
	}

	if *format == "json" {
		if err := writeJSON(stdout, rec); err != nil {
			fmt.Fprintf(stderr, "waypost verify: %v\n", err)
			return 1
		}
	} else {
		fmt.Fprint(stdout, verify.RenderMarkdown(rec))
		if *mode == "local" && rec.Summary.Outcome != verify.StatusFail {
			reviewFooter(stdout, absDir, *base)
		}
	}

	if rec.Summary.Outcome == verify.StatusFail {
		return 1
	}
	return 0
}
