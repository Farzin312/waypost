package cli

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"time"

	"github.com/Farzin312/waypost/internal/agentgov"
	"github.com/Farzin312/waypost/internal/repowrite"
	"github.com/Farzin312/waypost/internal/uiprovision"
)

func uiExit(args []string, w, stderr io.Writer) int {
	err := runUI(args, w, stderr)
	if err == nil || errors.Is(err, flag.ErrHelp) {
		return 0
	}
	var exit *exec.ExitError
	if errors.As(err, &exit) && exit.ExitCode() >= 0 {
		// Proxied commands already stream their stderr. Setup commands
		// capture it and attach a bounded diagnostic to the error.
		if err != exit {
			fmt.Fprintln(stderr, "waypost ui:", err)
		}
		return exit.ExitCode()
	}
	fmt.Fprintln(stderr, "waypost ui:", err)
	return 1
}

func runUI(args []string, w, stderr io.Writer) error {
	localOnly := len(args) > 0 && args[0] == "--offline"
	if localOnly {
		args = args[1:]
	}
	if len(args) > 0 && slices.Contains([]string{"init", "sync", "static", "proto", "probe", "sheet", "upgrade"}, args[0]) {
		result, err := uiTool(localOnly, args[0] == "init" && slices.Contains(args, "--story"))
		if err != nil {
			return err
		}
		return uiprovision.Execute(context.Background(), result, "", w, stderr, args...)
	}
	if len(args) == 0 || args[0] != "ensure" {
		return errors.New("usage: waypost ui ensure | [--offline] init|static|sync|proto|probe|sheet|upgrade [arguments...]")
	}
	f := flag.NewFlagSet("ui ensure", flag.ContinueOnError)
	offline := f.Bool("offline", localOnly, "resolve an existing waypost-ui without installation")
	bundled := f.Bool("bundled", false, "use only the UI source bundled in this Waypost build")
	format := f.String("format", "text", "text, path or json")
	if err := parseCommandFlags(f, args[1:], w); err != nil {
		return err
	}
	if f.NArg() != 0 || !slices.Contains([]string{"text", "json", "path"}, *format) {
		return errors.New("invalid ui ensure arguments")
	}
	result, err := uiprovision.Ensure(uiprovision.Options{Offline: *offline, Bundled: *bundled})
	if err != nil {
		return err
	}
	if *format == "path" {
		_, err := fmt.Fprintln(w, result.Path)
		return err
	}
	if *format == "json" {
		return writeJSON(w, result)
	}
	fmt.Fprintf(w, "%s (%s) %s\n", result.Path, result.Source, result.Version)
	if result.Outdated {
		fmt.Fprintf(w, "WARN waypost-ui %s is older than the pinned %s\n", result.Version, uiprovision.PinnedVersion)
	}
	return nil
}

const shapePath = "design/shape.md"

func scaffoldUI(repo string, offline, story bool) string {
	if offline {
		if raw, err := repowrite.Read(repo, agentgov.UIContractPath); err != nil || raw == nil {
			return "UI contract is missing or unreadable. Run waypost prepare --apply when available"
		}
		return ""
	}
	if err := initDesign(repo, false, story); err != nil {
		return "UI setup: " + err.Error() + ". Run waypost prepare --apply to retry"
	}
	return ""
}

func initDesign(repo string, offline, story bool) error {
	for _, dir := range []string{"ui", "design"} {
		if info, err := os.Lstat(filepath.Join(repo, dir)); err == nil && !info.IsDir() || err != nil && !errors.Is(err, os.ErrNotExist) {
			return fmt.Errorf("UI setup requires a regular %s directory", dir)
		}
	}
	contract, err := repowrite.Read(repo, agentgov.UIContractPath)
	if err != nil {
		return err
	}
	shape, err := repowrite.Read(repo, shapePath)
	if err != nil {
		return err
	}
	targets := []string{agentgov.UIContractPath, shapePath}
	complete := contract != nil && shape != nil
	if story {
		targets = append(targets, "design/story.md")
		raw, err := repowrite.Read(repo, "design/story.md")
		if err != nil {
			return err
		}
		complete = complete && raw != nil
	}
	if complete {
		return nil
	}
	result, err := uiTool(offline, story)
	if err != nil {
		return err
	}
	args := []string{"init", "--dir", repo, "--with-design-docs"}
	if story {
		args = append(args, "--story")
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	if err := uiprovision.Execute(ctx, result, repo, io.Discard, nil, args...); err != nil {
		return fmt.Errorf("waypost-ui init failed: %w", err)
	}
	for _, rel := range targets {
		if raw, err := repowrite.Read(repo, rel); err != nil || raw == nil {
			return fmt.Errorf("waypost-ui init did not produce a regular %s", rel)
		}
	}
	return nil
}

func uiTool(offline, story bool) (uiprovision.Result, error) {
	result, err := uiprovision.Ensure(uiprovision.Options{Offline: offline})
	if err == nil && story && !result.SupportsStory() && os.Getenv("WAYPOST_UI_SPEC") == "" {
		return uiprovision.Ensure(uiprovision.Options{Offline: offline, Bundled: true})
	}
	return result, err
}
