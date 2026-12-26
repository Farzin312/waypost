# waypost

**Give an AI agent just enough project context to choose a next step and verify its work.**

One repository ships the Go CLI and the [optional UI tools](packages/ui).
A backend can use the CLI without Node. Writers can plan an episode without
installing a renderer. Teams keep their own frameworks, workflows and design decisions.

Waypost keeps repository policy in `.waypost.yaml` and pins inherited inputs in
`.waypost.lock`. Agents use the same component map and check scopes as verification.
Git supplies the history, and local verification state lives in Git metadata.

## Architecture

```mermaid
flowchart LR
    Preset["Shared Preset (builtin:, github:owner/repo/path@ref, https://, or local)"] -->|"single-parent extends"| Config[".waypost.yaml"]
    Config -->|"waypost upgrade --apply"| Lock[".waypost.lock (SHA-256 pinned)"]
    Config --> Context["waypost context --changed"]
    Manifests["Static Manifests (package.json, go.mod, Cargo.toml, pyproject.toml, tools/*.py, *.uproject)"] -->|"inferred (zero code exec)"| Context
    Bounds[".bounds/manifests/*.yaml + .agents/skills/*/SKILL.md"] -->|"tool-observed (read-only)"| Context
    Decisions["Decision records (docs/decisions/*.md, adr/*.md, design/decisions.md)"] -->|"optional, read-only"| Context
    Context -->|"Components, Reverse Deps, Pins, Skills, Decisions, Coverage Gaps"| Agent["Any AI Agent (AGENTS.md)"]
    Agent -.->|"records a choice worth keeping"| Decisions
    Lock --> Verify["waypost verify --mode ci --frozen --offline"]
    Base["git show base:.waypost.yaml + base:.waypost.lock (Policy Floor)"] --> Verify
    Verify --> Receipt["receipt.v1.json + PR Markdown"]
```

---

## 60-Second Quickstart

### Install

```bash
go install github.com/Farzin312/waypost/cmd/waypost@latest
```

Or build from source (pure Go, zero CGO):

```bash
git clone https://github.com/Farzin312/waypost.git
cd waypost
CGO_ENABLED=0 go build -o waypost ./cmd/waypost
```

### Prepare before building

Tell your agent “Create this project with Waypost” and describe what you want
to make. In an adopted project, a plain brief is enough for an agent that loads
the local instructions and can run commands. For example, “Start a silent
stop-motion series and draft the first episode” calls for one episode page.
A request to discuss ideas alone leaves files untouched.

The generated `AGENTS.md` asks the agent to choose flags, run setup before the
first build or a major phase, and repeat it when manifests or test scripts
arrive. Routine fixes start with `waypost context --changed`. Nothing watches
prompts or installs global settings, background processes or hooks. Run
`waypost doctor` to check whether project instructions reach the agent. If a
separate root `CLAUDE.md` or `GEMINI.md` is in use, a line containing
`@AGENTS.md` can import them. [Agent setup](docs/PACKAGING.md) explains the
limits.

```sh
waypost prepare                        # read-only plan, also supports --format json
waypost prepare --apply --ci           # new GitHub project, detect its stack
waypost prepare --apply --ui on        # planned interface before any manifest
waypost prepare --apply --story        # narrative, no browser required
waypost prepare --apply --ui on --story # interactive story
waypost prepare --apply --episode tide # one video script and paper edit
waypost doctor
waypost verify
```

`--apply` creates missing policy and checks the lock before updating an existing
project. It preserves custom instructions and workflows. A matching starter
workflow can gain the setup steps for new checks. Generate GitHub workflows
only at the Git root. Review any commands and the project code they invoke
before running verification.

On a generated starter, `prepare --apply` can add standard checks as the project
grows. Until then, `doctor` and `verify` warn about missing runners. The receipt
separates the number of configured project checks from built-ins. A clean
repository scan alone cannot establish that the app works. See
[starter ownership and opt-outs](docs/PACKAGING.md#starter-checks).

Use `--ui off` to skip UI setup. Initialization records that choice. Adding a
first UI with no check and no opt-out fails verification with a repair command.
Existing unwired interfaces get advice through preparation and sync.

The plan inventories check tools, skill and agent findings, sync drift and GitHub workflow signals.
Use the brief to prove the riskiest requirement, check the fit of existing packages, and review the
hardest user journey before wiring services. Skills and agents stay scoped to the work. CI detection is
a static hint, so review custom jobs and the actual verification receipt.

For [YouTube and film](docs/VIDEO.md), use `--video` or `--episode slug`. The
[stop-motion example](examples/one-lump.md) shows a timed script and a practical
first test. `waypost video check cut.mp4` is an optional local metadata check. Add
`--require-motion` to fail frozen frames and Ken Burns slideshows,
`--check-audio-transitions` for music that cuts in or out, `--check-cuts` for
unexplained day and night flips, `--contact-sheet` for timed frames in one picture, and `--voice-manifest` for rushed or uneven narration.

For UI, Waypost builds [the bundled module](packages/ui) on demand and creates
`ui/contract.v1.yaml` and `design/shape.md`. With `--story` it adds `design/story.md`. Existing briefs
are preserved. Use `waypost ui proto new`, `waypost ui proto shoot`, `waypost ui sync` and
`waypost ui probe --url <running-app> --sheet <file.png>` through the same CLI. Browser checks need
Chromium. Review the results with a human or an agent. Verification runs static checks and does not
launch an app, choose a visual style or grade a story. See [packaging](docs/PACKAGING.md).

### Initialize a repository

```bash
waypost init
# Optional GitHub Actions, Dependabot, and CLAUDE.md pointer
waypost init --ci --claude-md
```

`waypost init` inspects your manifests, lockfiles (`pnpm`/`bun`/`yarn`/`npm`), `package.json` scripts, `.bounds/manifests/`, and `.agents/skills/` statically. It selects an exact 1.6.0 preset (`base`, `app-ts`, `app-ui`, or `polyglot-native`), writes `.waypost.yaml` and `.waypost.lock`, and inserts a compact pointer block into `AGENTS.md` (preserving your existing instructions).
Starter checks use declared package scripts, Go and Cargo manifests, and Python
test and Ruff configuration. A complete source scan seeds `enforce` when clean
or `ratchet` with a tracked baseline when it finds existing violations.
`--ci` generates a read-only workflow with detected branch filters and runtime
setup. It installs Waypost once (SHA-256 verified before `doctor --offline` and
frozen verification), runs `sync --check --offline --ref HEAD` before dependency
installation, and provisions the UI bundled with that release when UI checks are wired.
Existing workflows are preserved unless you supply `--force`.
It also configures weekly Dependabot updates for detected manifests and GitHub
Actions. Dependabot groups minor and patch updates and opens separate PRs for
major updates. Existing Dependabot or Renovate configuration is respected unless
`--force` is supplied. Use `--no-dependabot` to skip generation.

### Check readiness

Run `waypost doctor --offline` before coding. It checks the canonical config,
lock, required tools, UI contracts, governance and guards without installing
anything or running repository checks. Use `--format json` for automation.
`PASS` and `WARN` exit 0. A blocking `FAIL` exits 1.

### Orient any AI agent ("what builds on what") & enforce architecture boundaries

```bash
waypost context --changed
waypost graph --changed --check-boundaries
waypost graph --mermaid
waypost spec --component api --history
waypost history --trust-only --format markdown
```

`waypost graph` replaces legacy external boundary tools (like `.bounds` + SQLite cache DBs + generated symbol manifests) with a **built-in, pure-Go polyglot static import engine** (TypeScript/JS with `tsconfig.json` `paths` & `baseUrl` and npm, pnpm, yarn & bun workspace packages, Go `go/parser` AST, Python, and Rust):

- Computes **live observed component edges**, **high-fan-in hubs**, **file-level + component-level blast radius**, and **circular import cycles with exact `file:line` witnesses** — in milliseconds, with zero cache DBs and zero manifest churn.
- Enforces declarative `boundaries:` rules (`no_cycles`, `enforce_declared_deps`, `allow_depends_on`, `deny_depends_on`, `public_entrypoints`, `ignore_paths`) inside `waypost verify` as a built-in `waypost-boundaries` check protected by the CI base-branch policy floor.
- Migrates legacy `.bounds/` repositories cleanly in one command: `waypost init --from-bounds`.

For an existing repository with boundary debt, enable `boundaries.enabled: true` and set
`boundaries.mode: ratchet`. Run `waypost graph --update-baseline` to seed and review
`.waypost.baseline.json`, or set `boundaries.baseline` to a custom repository-relative path.
CI fails on new violations and uses the base branch's baseline to reject PRs that expand it.
Fingerprints survive line-number changes. Use `waypost sync --apply` after fixing old
violations to shrink the baseline or switch to `enforce` after a complete clean
scan. A smaller cycle can retain the allowance of a single old cycle if every
member and directed edge is already covered.

For active work, `context --changed`, `prepare` and `spec --component ID` can
[point to existing project sources](docs/COMPONENT_MAP.md#finding-reusable-work)
before you build something similar. Reuse is a choice.

Changed context shows touched components, reverse impact, applicable invariants,
selected checks, and recent commit subjects. Use `--recent 0` to omit history.
Local verification records its outcome and exact worktree fingerprint in
`$(git rev-parse --git-dir)/waypost/last-receipt-<prefixhash>.json`.
Freshness includes the worktree, Git index, comparison base, selected checks, Waypost
build and crutch review dates.
Changed context also reports which production components lack touched tests.

`spec` distinguishes executable entrypoints, public imports, declared dependencies,
observed imports, and discovered tests. Add `reason` and `verified_by` to connect an
invariant to checks and tracked test files. Use `--ref` to read a committed snapshot.
`history` follows first parents by default. Use `--all-parents` for side branches,
`--limit 0` for the full stream, or `--cursor` to continue a page. Both commands
read static inputs and can emit text, Markdown, or JSON. History comparisons
include bounded samples and omitted counts. `--component` scopes the comparison
to that component. `spec --history` requires a positive limit.

### Record & inherit project decisions (`waypost decisions`)

A new project needs no decision files, and Waypost never creates them. When a
choice is worth keeping, add one Markdown file. Later sessions inherit it
through the commands they already run.

```mermaid
flowchart LR
    Day1["Day 1: no files, no extra output"] --> Choice["A choice worth keeping"]
    Choice --> File["docs/decisions/0001-sessions.md"]
    File --> Changed["context --changed: matching scope, then project-wide"]
    File --> Full["context: all active records"]
    Changed --> Next["The next session starts with the reason"]
    Full --> Next
```

```markdown
---
id: D-0001
title: Keep sessions on the server
status: accepted
date: 2026-12-20
lens: security
scope: [api, internal/auth/**]
reopen_when: Sign-in moves to an external provider
learned: Tokens in browser storage leaked into logs
---
# Keep sessions on the server
```

```bash
waypost decisions                  # active records
waypost decisions --lens security  # one point of view
waypost decisions --all --ref HEAD # committed records, including superseded
```

Every field is optional. `scope` takes component IDs, paths or globs, and a
record without one applies to the whole project. Waypost reads
`docs/decisions/*.md`, `adr/*.md` and `design/decisions.md`, skipping `README.md`,
`template.md` and `_template.md`.
In `design/decisions.md`, each `##` or `###` section can be a record with
`key: value` lines directly below its heading.

A file without metadata appears as a pointer with no recorded status. Waypost
never assumes it was accepted. Superseded records stay in the files and appear
only with `--all`. Malformed or oversized files become coverage gaps and do not
fail the command. Changed context shows up to eight records and counts the rest.

`supersedes` takes one record or a list. Waypost warns when a record in force
supersedes one that is still plainly accepted or does not exist. Add a few words,
as in `"0004: the page layout"`, when only part of the older decision is replaced.
Use `amends` when the older decision still holds, and `guard` for the check or test
that enforces it.

### Remember what worked and what failed

`waypost outcomes add` keeps a short list of wins and failures in
`docs/decisions/outcomes.yaml`. `context` and `review` show up to three that match a
change, until a check owns the lesson. The file is optional.
[Keep a short list of outcomes](docs/GOVERNANCE.md#keep-a-short-list-of-outcomes)
has the fields.

### Retire what the project replaced

When a project replaces a tool, a name or a file, old guidance can bring it back.
Say so once in `.waypost.yaml`:

```yaml
retirements:
  - id: jest
    retired: Jest
    replaced_by: Vitest
    decision: "0007"               # optional
    match:
      literals: ["jest"]           # whole words, any case, across line breaks
      paths: ["**/jest.config.*"]  # files that should be gone
    mode: ratchet                  # warn (default), ratchet or enforce
    review_after: "2027-06-01"     # optional
```

`context` and `review` then tell each session what not to use. `verify` searches
AGENTS.md, CLAUDE.md, GEMINI.md and `.agents/**/*.md`, or the globs in `scopes`.
`ratchet` fails when a file gains mentions against the base branch, and `enforce`
fails on any. A paragraph that also names the replacement is fine. Mark any other
deliberate mention with `<!-- waypost:retired jest -->`. If the names differ only
in capitals, set `case_sensitive: true` under `match`. Decision records, changelogs
and archives are never searched.

See [Keep guidance current](docs/GOVERNANCE.md#keep-guidance-current) for the rules.

### Keep the repository contract current

```bash
waypost sync               # Preview drift
waypost sync --check       # Fail on actionable drift
waypost sync --check --offline --ref HEAD  # Inspect committed inputs in CI
waypost sync --apply       # Apply safe updates and refresh the frozen lock
```

Sync discovers unowned source directories, stale components, changed package pins,
and missing check scripts. Apply preserves YAML comments and updates the contract
and baseline in one recoverable publication. Broken proof links and unsafe
baseline files block sync. Unwired scripts and expired `crutch` rules are
advisory. Sync resolves workspace-qualified npm commands without running them. Review
authorization changes with `waypost upgrade` and publish them explicitly with
`waypost upgrade --apply`.

`waypost pins` checks typed npm manifest sources and relevant lock or vendored
artifact integrity offline. Compare explicitly supplied snapshots with
`waypost pins --repo ../producer@main --repo .@HEAD`. A consumer that matches its
declared release can report `behind` when a newer producer is available.

### Verify deterministically (local or CI)

```bash
# Developer / agent pre-claim check
waypost verify

# Authoritative CI gate with base-branch policy floor & SHA-256-verified frozen lockfile
waypost verify --mode ci --frozen --base "$EVENT_BASE_SHA" \
  --receipt .waypost/receipt.v1.json \
  --markdown .waypost/receipt.md

# Air-gapped / pre-warmed cache CI (after restoring ~/.cache/waypost/presets)
waypost verify --mode ci --frozen --offline --base "$EVENT_BASE_SHA"
```

CI requires a verified event base even with `--all`. Set it from the pull
request base SHA or the push's previous SHA. The target tip supplies the policy
floor and the merge base supplies change attribution. Verification runs both
definitions when a required command changes. CI and escalated runs use
`command`. Scoped local verification can use `local_command` with a private
NUL-delimited `WAYPOST_CHANGED_FILES_FILE`. For production edits, explicit
`node --test <files>` and `npm run <jest-script> -- --runTestsByPath <files>`
commands with existing test paths are eligible for the local lane. Other
selectors use the full command for production edits. A local selector can
exit with `WAYPOST_NO_TESTS_EXIT_CODE` (5) to request full verification. The
receipt records the final command and lane. Set `serial: false` on independent
checks to allow concurrency and use `--jobs 1` to run serially.

### Inherit & upgrade shared presets across all repositories

Builtins have exact versions. Frozen floating references keep the versions
recorded in their locks. CI and historical reads resolve file parents inside
the selected repository snapshot.

```bash
waypost upgrade --to builtin:app-ts@1.6.0 --dry-run
waypost upgrade --to builtin:app-ts@1.6.0 --apply
```

Remote presets are cached content-addressed under `$WAYPOST_CACHE_DIR` (or `~/.cache/waypost/presets/<sha256>.yaml`), strictly verified against `.waypost.lock` in `--mode ci`, `--frozen`, or `--offline`, and prohibited from extending local filesystem paths.

`waypost sync` reports an advisory when an exact built-in preset has a newer
release. Use `waypost upgrade --dry-run` to review policy and permission changes
before applying a target.

### Inspect dependency and policy freshness

```bash
waypost outdated
waypost outdated --offline --format json
```

`outdated` reports stale built-in presets, rule, skill, and agent crutches that
have expired or are due within 14 days, retirements due for review, text that relies
on something retired or superseded, outcomes and archived components due for
review, superseded skills and agents, and locally observable pin alignment. Its online mode asks Go, npm,
and pip about available updates for ecosystems detected at the repository root.
Pip reports from the Python environment currently in use. `--offline` skips
package tools. Findings exit successfully and operational errors exit with code 1.

### See what could go

```bash
waypost cleanup                     # archived parts and rules past their review date
waypost cleanup --id web-game       # one component
waypost cleanup --local-dir .next   # a cache outside Git
waypost cleanup --offline           # do not ask the remote about archive tags
```

`cleanup` never deletes anything. It says what to keep, what is safe to remove, what
to tag first and what only you can answer.
[Clean up without guessing](docs/GOVERNANCE.md#clean-up-without-guessing) has the
rules.

---

## Govern skills and agents

`waypost skills --check` statically audits registered definitions, Claude mirrors, word counts, automatic trigger overlap, and crutch review dates. `waypost skills --changed` reports how much guidance grew against the base branch, and `waypost review` assesses whether a diff needs a focused or deep independent review (surfacing impacted invariants, matching repo skills/agents, and guidance growth, or skipping cleanly when `tier` is `none`). `waypost context --changed` surfaces eligible automatic entries for changed paths and components. `init --agents-policy auto` selects enforce for an empty inventory and warn when definitions already exist. For CI ratcheting, commit the generated baseline and tighten it with `waypost skills baseline --write`.

Review a local skill with `waypost skills vet ./candidate --offline`. For GitHub intake, use a full 40-hex commit SHA.

```bash
waypost skills vet "github:owner/repo/tool/SKILL.md@$SHA"
waypost skills fetch "github:owner/repo/tool/SKILL.md@$SHA" --register
waypost skills mirror --apply            # link skills and agents for Claude Code
waypost skills retire old-skill          # preview
waypost skills retire old-skill --apply  # files, mirror, registration and lock
```

`waypost init` detects UI projects, including workspace apps and standalone HTML. Use `--ui on` before adding a manifest or `--ui off` to opt out. For an unwired project, run `waypost prepare --apply`.

`waypost guard --check` applies deterministic security, migration, game asset and module-size rules from `guard_policy`. Init enables enforce mode for clean projects and seeds a ratchet for existing findings. Commit the baseline and use `waypost guard baseline --write` as debt decreases.

`agents_policy` can also limit how many words agents load, with `max_always_words`, `max_guidance_words` and `max_agent_words`.

See [Repository agent governance](docs/GOVERNANCE.md) for the escalation ladder, policy modes, and report format.

## Key Guarantees

- **Fail-Closed Policy Authority (`--mode ci`):** Enforces policy from the verified target commit so a PR cannot silently delete or weaken required checks or spoof remote preset pins. Evaluates **both sides of renames and deletions**, ignores `.waypost.local.yaml` in CI, and escalates unmapped paths or trust-boundary edits to the full repo gate.
- **Honest 4-State Verification:** Strict `PASS | FAIL | WARN | SKIP`. Unavailable required binaries (`requires_bin`) fail closed as `FAIL`, never `PASS` or `SKIP`. Check output is memory-bounded (64 KiB head+tail capture), preserves trailing failure traces, and scrubs common secrets before writing `receipt.v1.json`.
- **Inheritable & Composable Without Vendoring:** Single-parent `extends` rejects cycles, duplicate IDs, and remote-to-local escapes. Native read-only ingestion for `.bounds/manifests/*.yaml` and `.agents/skills/*/SKILL.md` works out of the box, while active external providers remain behind an explicit `authorized: true` gate pinned in `.waypost.lock`.
- **Built to Grow With Newer AI:** Rules and skills distinguish `kind: invariant` from `kind: crutch` so model-era scaffolding can be pruned cleanly across repositories as frontier models improve.
- **Pure Go Harness, Polyglot Target Apps:** `waypost` itself is 100% pure Go (`CGO_ENABLED=0`) for zero-runtime-friction distribution across macOS, Linux, and Windows (`cmd /C` on Windows, `sh -c` on Unix), while supporting TypeScript, Go, Rust, Python, and Unreal C++/native repositories.

---

## Optional companion local tools by project stack

`waypost` is one pure-Go binary with no runtime dependencies. Nothing in this
table is needed to install it or to run `context`, `decisions`, `graph`, `spec`
or `guard`. History and change comparison use Git. Add a tool when the project
itself needs it.

| Project stack | Optional local tools | Used for |
| --- | --- | --- |
| Any repository | None | Orientation, policy, decisions and static checks |
| UI apps | `waypost-ui` (bundled source, built with Node and npm), Chromium | Static UI checks, plus prototypes and browser probes |
| Video and motion | `ffmpeg` (with `ffprobe`), `hyperframes` | Media metadata checks, editing and code-driven rendering |
| 3D | `blender` | Modeling and rendering |
| TypeScript, Go, Rust, Python, native | That language's own toolchain | Running the checks declared in `.waypost.yaml` |

Waypost does not install `ffmpeg`, `blender`, `hyperframes` or a language
toolchain. A required check whose `requires_bin` is missing reports `FAIL`.

---

## GitHub Action

Pin `Farzin312/waypost/action` to the full release commit SHA. Use a full
checkout with persisted credentials disabled. The composite Action builds
its own source using the Go version pinned in `go.mod` and runs offline sync
before verification. It derives the base from the GitHub event and publishes
the receipt path and failing stage under the runner's temporary directory.
Use `allow-bootstrap: "true"` for an explicitly authorized first adoption
whose target has no Waypost policy. An explicit base alias on a PR or push
must resolve to the event SHA. The verifier toolchain is selected for the
Action build without changing the caller's PATH.

When changing required checks on adoption or upgrade, provision dependencies
and services for both the old and new commands in the same workflow change.
Run committed preflight before installs that execute lifecycle scripts.
Provision any database services and subproject dependencies used by new
required checks. Run installs such as `npm ci` after committed preflight so
lifecycle scripts such as `prepare` run after policy validation.

---

## Documentation & Schemas

- [Architecture & Threat Model](docs/ARCHITECTURE.md)
- [Component Map & Real-World Examples](docs/COMPONENT_MAP.md)
- [Growing With Newer AI (`invariant` vs `crutch`)](docs/EVOLUTION.md)
- [Packaging External Tools & Skills](docs/PACKAGING.md)
- JSON Schemas: [waypost.v1](schemas/waypost.v1.schema.json) · [lock.v1](schemas/lock.v1.schema.json) · [receipt.v1](schemas/receipt.v1.schema.json) · [spec.v1](schemas/spec.v1.schema.json) · [history.v1](schemas/history.v1.schema.json) · [pins.v1](schemas/pins.v1.schema.json)
- Worked Examples: [TypeScript Mobile App](examples/app-ts/.waypost.yaml) · [Unreal C++ / Python Polyglot](examples/polyglot-native/.waypost.yaml)

## License

MIT — see [LICENSE](LICENSE).
