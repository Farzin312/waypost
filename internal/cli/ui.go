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
	"strings"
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
		if err == nil && (args[0] == "probe" || args[0] == "static" && contractUsesSharpness(args)) {
			result, err = pictureTool(result, localOnly, args, stderr)
		}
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
	if err := initDesign(repo, false, story, true); err != nil {
		return "UI setup: " + err.Error() + ". Run waypost prepare --apply to retry"
	}
	return ""
}

func initDesign(repo string, offline, story, withShape bool) error {
	for _, dir := range []string{"ui", "design"} {
		if info, err := os.Lstat(filepath.Join(repo, dir)); err == nil && !info.IsDir() || err != nil && !errors.Is(err, os.ErrNotExist) {
			return fmt.Errorf("UI setup requires a regular %s directory", dir)
		}
	}
	contract, err := repowrite.Read(repo, agentgov.UIContractPath)
	if err != nil {
		return err
	}
	targets := []string{agentgov.UIContractPath}
	complete := contract != nil
	if withShape {
		shape, err := repowrite.Read(repo, shapePath)
		if err != nil {
			return err
		}
		targets = append(targets, shapePath)
		complete = complete && shape != nil
	}
	if story {
		targets = append(targets, storyPath)
		raw, err := repowrite.Read(repo, storyPath)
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
	args := []string{"init", "--dir", repo}
	if withShape {
		args = append(args, "--with-design-docs")
	}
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

// contractUsesSharpness reads the contract that a static run is about to check.
func contractUsesSharpness(args []string) bool {
	dir, contract := ".", agentgov.UIContractPath
	for i, arg := range args {
		name, value, joined := strings.Cut(arg, "=")
		if !joined && i+1 < len(args) {
			value = args[i+1]
		}
		switch name {
		case "--dir":
			dir = value
		case "--contract":
			contract = value
		}
	}
	if !filepath.IsAbs(contract) {
		contract = filepath.Join(dir, contract)
	}
	raw, err := os.ReadFile(contract)
	return err == nil && uiprovision.UsesSharpness(raw)
}

// pictureTool replaces an installed waypost-ui that does not know the picture
// check with the bundled one. Silently leaving it out would look like a pass.
func pictureTool(installed uiprovision.Result, offline bool, args []string, stderr io.Writer) (uiprovision.Result, error) {
	if installed.SupportsSharpness() || os.Getenv("WAYPOST_UI_SPEC") != "" {
		return installed, nil
	}
	bundled, err := uiprovision.Ensure(uiprovision.Options{Offline: offline, Bundled: true})
	if err == nil {
		return bundled, nil
	}
	asked := func(arg string) bool {
		name, _, _ := strings.Cut(arg, "=")
		return name == "--only" || name == "--screens"
	}
	if args[0] == "static" || slices.ContainsFunc(args, asked) {
		return installed, fmt.Errorf("measuring pictures needs waypost-ui 0.4.0 and %s is %s: %w", installed.Path, installed.Version, err)
	}
	fmt.Fprintf(stderr, "waypost ui: pictures were not measured, because %s is %s and that needs 0.4.0 (%v)\n", installed.Path, installed.Version, err)
	return installed, nil
}
