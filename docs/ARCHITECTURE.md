# Waypost Architecture (v1 Contract · CLI v0.21.0)

Waypost is a single-binary, pure-Go (`CGO_ENABLED=0`) control plane for repositories that AI agents work in. It replaces vendored per-repository delivery scripts and long passive Markdown rules with small, deterministic, offline-first primitives:

1. **Inheritable policy and a frozen lockfile** (`.waypost.yaml` + `.waypost.lock`, preset `1.7.0`)
2. **An honest component map, architecture graph and decision inheritance** (`waypost context`, `waypost graph`, `waypost decisions`, `waypost spec`, `waypost history`, `waypost review`)
3. **Skill, agent and guard governance, plus optional UI and video checks** (`waypost skills`, `waypost guard`, `waypost ui`, `waypost video`)
4. **Fail-closed verification with provenance receipts** (`waypost verify` → `receipt.v1.json`)

## Surface and modularity (v0.21.0)

Waypost keeps the v1 schema contract (`schema_version: "1"`, `resolver_version: "1"`) and grows through pure-Go internal packages whose boundaries it checks on itself.

- **Commands:** `init`, `prepare`, `doctor`, `context` (with `--changed`), `review`, `decisions`, `outcomes`, `graph`, `spec`, `history`, `sync`, `outdated`, `cleanup`, `skills` (`--changed`, `new`, `route`, `vet`, `fetch`, `mirror`, `retire`, `baseline`), `guard`, `pins`, `ui`, `video`, `verify`, `upgrade`, `version`
- **Versioned JSON schemas:** `waypost.v1.schema.json`, `lock.v1.schema.json`, `receipt.v1.schema.json`, `spec.v1.schema.json`, `history.v1.schema.json`, `pins.v1.schema.json`
- **Embedded presets (`1.0.0` to `1.7.0`; every released version is byte-immutable):** `builtin:base`, `builtin:app-ts`, `builtin:app-ui`, `builtin:polyglot-native`
- **Bundled optional UI module:** `packages/ui` (`waypost-ui`), provisioned only for UI projects, so a repository without a UI never needs Node
- **Video checks:** `internal/video` holds the media, motion, audio, cut, seam, cadence, narration and sheet checks behind `waypost video check`, and the reference sheets behind `waypost video compare`. They moved out of `internal/cli` in v0.17.0, so the CLI package only parses flags and prints.
- **Composite GitHub Action:** `action/action.yml`

### One list of instruction files

Instruction scanning, trust-path escalation, review and retirements read the same list of files an agent can load: root and nested `AGENTS.md`, `CLAUDE.md` and `GEMINI.md`, `.github/copilot-instructions.md`, `.cursor/rules/*.md` and `*.mdc`, and every skill and agent page under `.agents/`. Before v0.17.0 these four consumers disagreed, so a hidden character in a nested `AGENTS.md` or a Cursor rule could slip past one of them.

### Skills: scaffold and route

`waypost skills new` scaffolds a skill or agent with valid frontmatter. `waypost skills route` previews automatic entries and relevant live outcomes for planned paths. It uses the same scope and selection rules as changed context. Explicit assertions test deterministic entry selection and leave incident text out of the result.

### Honest coverage

`waypost-boundaries` parses imports in TypeScript, JavaScript, Go, Python and Rust. When a repository holds source in a language it cannot parse, the check reports a warning that names the unparsed languages instead of a clean `PASS` with zero violations it never looked for.

### Self-compliance

Waypost runs its own policy with `guard_policy: enforce` and `boundaries: enforce`, with no grandfathered baseline and zero guard findings. Oversized modules were split along responsibility seams instead of being recorded as debt.

### The corpus suite

A zero-token, multi-archetype corpus suite runs Waypost against fixture repositories of deliberately different shapes. It measures the false-positive rate, recall on seeded faults, the words `context` asks an agent to read, latency, and whether locks from older releases still verify. It calls no model and needs no network.

### Explicitly kept out of Waypost core

To stay fast, deterministic, vendor-neutral and verifiable offline in CI, core does **not** include:

- Multi-parent or diamond preset inheritance (v1 allows a single-parent `extends` only)
- Online skill discovery, automatic upstream package installation, LLM inference or council orchestration across model families. Those belong in user-level harness tooling. Waypost owns deterministic offline policy, decision surfacing and verification.
- Client-specific hook compilers, background daemons or watchers
- Verdicts on taste, media suppliers, or automatic deletion
- Hardcoded house visual styles or regex linters for prose

## Policy authority and threat model

Passive Markdown rules fail under long context and agent drift, and **a pull request can modify `.waypost.yaml`, `.waypost.lock`, check scripts or CI workflows**. Waypost defends against accidental and adversarial weakening with five rules:

1. **Base-branch policy floor (`--mode ci` and `--preflight`):** Waypost reads `git show <base>:.waypost.yaml` and compares required checks and `trust_paths` with the pull request head. If a pull request removes a required check or downgrades `required: true` to `false`, Waypost records a `tampering_finding`, restores the check from the base floor and escalates to full verification. Boundaries work the same way: a new `depends_on` between existing components counts only once the base branch declares it, so land that policy change first. Run `waypost verify --preflight --base REF` before pushing to inspect all static base-floor blockers and the exact base/head command union without running project tests or issuing a receipt.
2. **Both sides of renames and deletions:** Diff evaluation uses `git diff -M --name-status` and inspects both `old_path` and `new_path` on renames and copies, as well as deletions, so a pull request cannot move a file out of a trust boundary to avoid its checks.
3. **Fail-closed escalation:** Unmapped changed paths (when `fail_closed_on_unmapped: true`), a missing merge base, and edits to `.waypost.yaml`, `.waypost.lock`, `.github/workflows/**`, `trust_paths` or any instruction file escalate to full verification.
4. **No local overrides in CI:** `.waypost.local.yaml` is gitignored and ignored in `--mode ci` (`local_override_ignored: true` in the receipt).
5. **Honest four-state receipts, bounded reads and redaction:** Every check reports `PASS`, `FAIL`, `WARN` or `SKIP`. A required check whose binary (`requires_bin`) is missing fails as `FAIL`, never `PASS` or `SKIP`. Decision records (`internal/decisions`) are bounded, read-only evidence, never executable authority, and are left out entirely when absent. Fully superseding a record permits one thing: removing, in the same change, the blocking retirement (`internal/staleness`) that names it. `outcomes.yaml` is evidence in the same way, and `waypost cleanup` (`internal/cleanup`) only reads: it has no way to delete, tag or write. Captured excerpts are bounded and scrubbed for common credential patterns before they reach `receipt.v1.json`.

[SECURITY.md](../SECURITY.md) lists the full set of defenses and how to report a vulnerability.

## Why pure Go for Waypost (while target apps stay polyglot)

Waypost is written in **pure Go (`CGO_ENABLED=0`)** because the harness has to behave the same on macOS, Linux CI runners and Windows machines, with no Node, Python or Ruby version friction, fast startup and deterministic cross-compilation. Pure leaf packages (`internal/version`, `internal/presets`, `internal/shellcmd`, `internal/remote`) stay dependency-free by an enforced boundary rule.

Target applications stay in whatever language fits their domain: TypeScript and React Native, Unreal C++, Rust, Python, Go, or a media pipeline. Waypost never forces a stack on an application. It adapts to each repository through static manifest inference, presets and optional companion tools.

## Independent versioning for clean rollback

`cli_version`, `schema_version` and `resolver_version` are tracked independently in `internal/version`, `.waypost.lock` and `receipt.v1.json`. CLI releases such as `v0.21.0` keep `schema_version: "1"` and `resolver_version: "1"`, and every released embedded preset stays byte-immutable (`1.0.0` to `1.7.0`), so existing locks remain valid and `git revert` restores the previous verified state.
