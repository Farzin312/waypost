package cli

import (
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"strings"
)

// Run executes the waypost CLI with the given arguments and IO writers, returning an exit code.
func Run(args []string, stdout, stderr io.Writer) int {
	if len(args) == 0 {
		printUsage(stdout)
		return 0
	}
	sub := args[0]
	rest := args[1:]

	var err error
	switch sub {
	case "prepare":
		err = runPrepare(rest, stdout)
	case "init":
		err = runInit(rest, stdout)
	case "spec":
		err = runSpec(rest, stdout)
	case "history":
		err = runHistory(rest, stdout)
	case "pins":
		err = runPins(rest, stdout)
	case "context":
		err = runContext(rest, stdout)
	case "decisions":
		err = runDecisions(rest, stdout)
	case "outcomes":
		err = runOutcomes(rest, stdout)
	case "cleanup":
		err = runCleanup(rest, stdout)
	case "review":
		err = runReview(rest, stdout)
	case "graph":
		return runGraph(rest, stdout, stderr)
	case "skills":
		return runSkills(rest, stdout, stderr)
	case "doctor":
		return runDoctor(rest, stdout, stderr)
	case "guard":
		return runGuard(rest, stdout, stderr)
	case "ui":
		return uiExit(rest, stdout, stderr)
	case "video":
		err = runVideo(rest, stdout)
	case "sync":
		return runSync(rest, stdout, stderr)
	case "outdated":
		err = runOutdated(rest, stdout)
	case "verify":
		return runVerify(rest, stdout, stderr)
	case "upgrade":
		err = runUpgrade(rest, stdout)
	case "version", "--version", "-v":
		err = runVersion(rest, stdout)
	case "help", "-h", "--help":
		printUsage(stdout)
		return 0
	default:
		fmt.Fprintf(stderr, "waypost: unknown command %q\n\n", sub)
		printUsage(stderr)
		return 2
	}

	if errors.Is(err, flag.ErrHelp) {
		return 0
	}
	if err != nil {
		fmt.Fprintf(stderr, "waypost %s: %v\n", sub, err)
		return 1
	}
	return 0
}

func parseCommandFlags(f *flag.FlagSet, args []string, help io.Writer) error {
	f.SetOutput(io.Discard)
	f.Usage = func() {
		fmt.Fprintf(help, "Usage of waypost %s:\n", f.Name())
		f.SetOutput(help)
		f.PrintDefaults()
		f.SetOutput(io.Discard)
	}
	return f.Parse(args)
}

func writeJSON(w io.Writer, v any) error {
	enc := json.NewEncoder(w)
	enc.SetIndent("", "  ")
	return enc.Encode(v)
}

func shortHash(s string) string {
	if len(s) > 12 {
		return s[:12]
	}
	if s == "" {
		return "-"
	}
	return s
}

func nonEmpty(s, fallback string) string {
	if strings.TrimSpace(s) == "" {
		return fallback
	}
	return s
}
