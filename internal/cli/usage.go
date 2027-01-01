package cli

import (
	"flag"
	"fmt"
	"io"

	"github.com/Farzin312/waypost/internal/version"
)

func printUsage(w io.Writer) {
	fmt.Fprintln(w, `waypost — agent-first repository orientation, inheritable policy, and deterministic verification

In a project that uses Waypost, run waypost prepare --apply before a new build
or major phase and again when the first manifest or test scripts arrive.
Use --ui on for a planned interface, --story for narrative, --episode slug for
video and --ci for new GitHub CI. Use context --changed for routine edits.
Run doctor to inspect the setup and verify to run the checks. Run review before
reporting completion to see whether the change deserves an independent review.

Usage:
  waypost prepare [--apply] [--ui auto|on|off] [--story] [--video] [--episode slug] [--ci] [--offline] [--format text|json] [--dir .]
  waypost init    [--preset auto|base|app-ts|app-ui|polyglot-native] [--agents-policy auto|off|warn|ratchet|enforce] [--guard-policy auto|off|warn|ratchet|enforce] [--ui auto|off|on] [--story] [--offline] [--from-bounds] [--claude-md] [--ci [--no-dependabot]] [--dir .] [--force]
  waypost spec    [--component <id>] [--ref <ref>] [--history [--since YYYY-MM-DD] [--limit N]] [--receipt <path>] [--format text|markdown|json] [--dir .]
  waypost history [--ref <ref>] [--component <id>] [--since YYYY-MM-DD] [--trust-only] [--all-parents] [--limit N] [--cursor <token>] [--format text|markdown|json] [--dir .]
  waypost pins    [--repo <dir@ref> ...] [--format text|markdown|json] [--dir .]
  waypost context [--changed] [--base <ref>] [--recent N] [--offline] [--providers] [--format text|json] [--dir .]
  waypost decisions [--ref <ref>] [--lens <name>] [--all] [--format text|markdown|json] [--dir .]
  waypost outcomes [list [--open] | add --kind win|failure --pattern SLUG --scope PATH... --summary TEXT [--impact low|medium|high] [--portability repo|shared] [--status open|active] [--remedy-kind KIND] [--remedy-ref REF] [--review-after YYYY-MM-DD] | close <id> --status mechanized|graduated|retired [--remedy-kind KIND] [--remedy-ref REF] | across <dir> <dir>...] [--format text|json] [--dir .]
    For a human check, use --kind failure --remedy-kind review with a scoped question in --summary.
  waypost cleanup [--id <component>] [--path <file or folder>] [--local-dir <folder>] [--offline] [--format text|json] [--dir .]
  waypost review  [--base <ref>] [--format text|json] [--dir .]
  waypost graph   [--changed] [--base <ref>] [--check-boundaries] [--update-baseline] [--mermaid] [--offline] [--format text|json] [--dir .]
  waypost verify  [--mode local|ci] [--base <ref>] [--frozen] [--offline] [--all] [--jobs N] [--allow-bootstrap] [--providers] [--receipt <path>] [--markdown <path>] [--format text|json] [--dir .]
  waypost verify  --preflight --base <ref> [--frozen] [--offline] [--all] [--format text|json] [--dir .]
  waypost doctor  [--dir .] [--offline] [--format text|json]
  waypost skills  [--ref REF | --changed [--base REF]] [--offline] [--format text|json] [--check] [--dir .]
  waypost skills vet <path|github:owner/repo/path/SKILL.md@SHA> [--dir .] [--offline] [--format text|json]
  waypost skills fetch <github:owner/repo/path/SKILL.md@SHA> [--id ID] [--register] [--kind crutch|invariant] [--review-after YYYY-MM-DD] [--drop-when TEXT] [--trigger on-demand|auto] [--claude-mirror] [--force] [--dir .] [--format text|json]
  waypost skills new <id> [--agent [--purpose context-isolation|tool-restriction] [--read-only]] [--kind invariant|crutch] [--review-after YYYY-MM-DD] [--drop-when TEXT] [--trigger on-demand|auto] [--paths GLOB]... [--components ID]... [--description TEXT] [--claude-mirror] [--apply] [--offline] [--dir .] [--format text|json]
  waypost skills route [path ...] [--brief] [--expect ID]... [--forbid ID]... [--from <cases.yaml>] [--offline] [--dir .] [--format text|json]
  waypost skills mirror  [--apply] [--dir .]
  waypost skills retire <id> [--agent] [--apply] [--dir .] [--offline] [--format text|json]
  waypost skills baseline --write [--offline] [--dir .]
  waypost guard   [--ref REF] [--base REF] [--offline] [--format text|json] [--check] [--dir .]
  waypost guard baseline --write [--offline] [--dir .]
  waypost video check <file> [--size WIDTHxHEIGHT] [--fps RATE] [--duration SECONDS] [--require-audio] [--require-motion] [--motion-mode any|animated|documentary|still-ok] [--min-animated-ratio 0-1] [--max-still-sec SECONDS] [--allow-hold START-END:REASON]... [--check-audio-transitions] [--audio-file PATH] [--allow-silence-hit START-END:REASON]... [--check-cuts] [--max-polarity-flips N] [--allow-cut-jump SECONDS:REASON]... [--voice-manifest PATH] [--max-wpm N] [--min-gap-sec SECONDS] [--max-pitch-jump-hz HZ] [--contact-sheet PATH] [--sheet-fps N] [--sheet-range START-END] [--sheet-frames FIRST-LAST] [--format text|json] [--json]
  waypost video compare <reference> <candidate> --out PATH [--at SECONDS]... [--frame first|last|INDEX] [--allow-aspect-change] [--max-duration-diff-sec N] [--format text|json] [--json]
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
