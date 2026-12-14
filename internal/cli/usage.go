package cli

import (
	"flag"
	"fmt"
	"io"

	"github.com/Farzin312/waypost/internal/version"
)

func printUsage(w io.Writer) {
	fmt.Fprintln(w, `waypost — agent-first repository orientation, inheritable policy, and deterministic verification

Usage:
  waypost prepare [--apply] [--ui auto|on|off] [--story] [--video] [--episode slug] [--ci] [--offline] [--format text|json] [--dir .]
  waypost init    [--preset auto|base|app-ts|app-ui|polyglot-native] [--agents-policy auto|off|warn|ratchet|enforce] [--guard-policy auto|off|warn|ratchet|enforce] [--ui auto|off|on] [--story] [--offline] [--from-bounds] [--claude-md] [--ci [--no-dependabot]] [--dir .] [--force]
  waypost spec    [--component <id>] [--ref <ref>] [--history [--since YYYY-MM-DD] [--limit N]] [--receipt <path>] [--format text|markdown|json] [--dir .]
  waypost history [--ref <ref>] [--component <id>] [--since YYYY-MM-DD] [--trust-only] [--all-parents] [--limit N] [--cursor <token>] [--format text|markdown|json] [--dir .]
  waypost pins    [--repo <dir@ref> ...] [--format text|markdown|json] [--dir .]
  waypost context [--changed] [--base <ref>] [--recent N] [--offline] [--providers] [--format text|json] [--dir .]
  waypost graph   [--changed] [--base <ref>] [--check-boundaries] [--update-baseline] [--mermaid] [--offline] [--format text|json] [--dir .]
  waypost verify  [--mode local|ci] [--base <ref>] [--frozen] [--offline] [--all] [--jobs N] [--allow-bootstrap] [--providers] [--receipt <path>] [--markdown <path>] [--format text|json] [--dir .]
  waypost doctor  [--dir .] [--offline] [--format text|json]
  waypost skills  [--ref REF] [--offline] [--format text|json] [--check] [--dir .]
  waypost skills vet <path|github:owner/repo/path/SKILL.md@SHA> [--dir .] [--offline] [--format text|json]
  waypost skills fetch <github:owner/repo/path/SKILL.md@SHA> [--id ID] [--register] [--kind crutch|invariant] [--review-after YYYY-MM-DD] [--trigger on-demand|auto] [--claude-mirror] [--force] [--dir .] [--format text|json]
  waypost skills baseline --write [--offline] [--dir .]
  waypost guard   [--ref REF] [--base REF] [--offline] [--format text|json] [--check] [--dir .]
  waypost guard baseline --write [--offline] [--dir .]
  waypost video check <file> [--size WIDTHxHEIGHT] [--fps RATE] [--duration SECONDS] [--require-audio] [--format text|json]
  waypost ui ensure [--bundled] [--offline] [--format text|json|path]
  waypost ui [--offline] init|static|sync|proto|probe|sheet|upgrade [arguments...]
  waypost sync    [--apply | --check] [--ref <ref>] [--offline] [--format text|json] [--dir .]
  waypost outdated [--dir .] [--offline] [--format text|json]
  waypost upgrade [--to <ref> | --target <ref>] [--dry-run] [--apply] [--offline] [--format text|json] [--dir .]
  waypost version [--format text|json]

Docs & schemas: https://github.com/Farzin312/waypost`)
}

func runVersion(args []string, stdout io.Writer) error {
	fs := flag.NewFlagSet("version", flag.ContinueOnError)
	format := fs.String("format", "text", "output format: text or json")
	if err := parseCommandFlags(fs, args, stdout); err != nil {
		return err
	}
	info := version.Current()
	if *format == "json" {
		return writeJSON(stdout, info)
	}
	fmt.Fprintf(stdout, "waypost %s (commit %s)\nschema_version: %s\nresolver_version: %s\ngo: %s (%s)\n",
		info.CLIVersion, info.Commit, info.SchemaVersion, info.ResolverVersion, info.GoVersion, info.Platform)
	return nil
}
