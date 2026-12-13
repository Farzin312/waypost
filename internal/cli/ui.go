package cli

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"

	"github.com/Farzin312/waypost/internal/agentgov"
	"github.com/Farzin312/waypost/internal/repowrite"
	"github.com/Farzin312/waypost/internal/uiprovision"
)

func runUI(args []string, w io.Writer) error {
	if len(args) == 0 || args[0] != "ensure" {
		return errors.New("usage: waypost ui ensure [--offline] [--format text|json]")
	}
	f := flag.NewFlagSet("ui ensure", flag.ContinueOnError)
	offline := f.Bool("offline", false, "resolve an existing waypost-ui without installation")
	format := f.String("format", "text", "text or json")
	if err := parseCommandFlags(f, args[1:], w); err != nil {
		return err
	}
	if f.NArg() != 0 || *format != "text" && *format != "json" {
		return errors.New("invalid ui ensure arguments")
	}
	result, err := uiprovision.Ensure(uiprovision.Options{Offline: *offline})
	if err != nil {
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

func scaffoldUI(repo string, offline bool) string {
	uiDir := filepath.Join(repo, "ui")
	if info, err := os.Lstat(uiDir); err == nil && !info.IsDir() || err != nil && !errors.Is(err, os.ErrNotExist) {
		return "UI setup requires a regular ui directory"
	}
	contract, err := repowrite.Read(repo, agentgov.UIContractPath)
	if err != nil {
		return fmt.Sprintf("inspect UI contract: %v", err)
	}
	if offline {
		if contract == nil {
			return "UI contract is missing; run waypost-ui init when available"
		}
		return ""
	}
	result, err := uiprovision.Ensure(uiprovision.Options{})
	if err != nil {
		return fmt.Sprintf("UI setup: %v; use waypost ui ensure and waypost-ui init", err)
	}
	if contract == nil {
		if err := uiprovision.Init(result, repo); err != nil {
			return fmt.Sprintf("UI setup: waypost-ui init failed: %v", err)
		}
		if _, err := os.Stat(filepath.Join(repo, agentgov.UIContractPath)); err != nil {
			return "UI setup: waypost-ui init did not create the contract"
		}
	}
	return ""
}
