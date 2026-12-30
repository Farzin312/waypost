<p align="center">
  <picture>
    <source media="(prefers-color-scheme: dark)" srcset="docs/assets/waypost-logo-dark.svg">
    <source media="(prefers-color-scheme: light)" srcset="docs/assets/waypost-logo-light.svg">
    <img alt="Waypost" src="docs/assets/waypost-logo-light.svg" width="244">
  </picture>
</p>

<p align="center">
  <b>A single pure-Go binary that gives AI coding agents the exact map, rules, and history of your repository, then verifies their work with a receipt showing what passed, what failed, what warned, and what never ran.</b>
</p>

<p align="center">
  <a href="go.mod"><img alt="Go: pure binary" src="https://img.shields.io/badge/Go-pure%20binary-00ADD8?logo=go&logoColor=white"></a>
  <a href="LICENSE"><img alt="License: MIT" src="https://img.shields.io/badge/license-MIT-blue"></a>
  <a href="https://github.com/Farzin312/waypost/releases"><img alt="GitHub release" src="https://img.shields.io/github/v/release/Farzin312/waypost?label=release"></a>
  <img alt="CGO_ENABLED=0" src="https://img.shields.io/badge/CGO-zero-2ea44f">
</p>

<p align="center">
  <a href="#an-ai-starts-every-session-as-a-stranger-to-your-codebase">Why</a> ·
  <a href="#peek-inside">Peek inside</a> ·
  <a href="#60-second-quickstart">Quickstart</a> ·
  <a href="#how-it-fits-together">How it works</a> ·
  <a href="#what-each-command-handles">Commands</a> ·
  <a href="#documentation">Docs</a>
</p>

---

## An AI starts every session as a stranger to your codebase

Open a new session and the agent knows nothing about your project. It doesn't know
that the mobile app imports types from the backend, that you moved from Jest to
Vitest in the spring, or which of the twelve scripts in `package.json` CI actually
enforces. So it greps, guesses, and sometimes guesses wrong with complete confidence.

The usual cure is a longer `AGENTS.md`, which holds up until the repo moves on. Then it
names the old test runner, lists rules nobody enforces and grows past the point
where any agent reads it closely. Tests help, but a green suite only speaks for the
code it covers. It can't tell the agent who depends on the file it just edited,
which boundary it crossed, or which decision it quietly reopened.

Waypost swaps the wall of prose for things a program can check. The component map
comes from your manifests and imports. Policy lives in `.waypost.yaml`, pinned by
`.waypost.lock`. Decisions live in short Markdown records that appear only when a
change touches their scope. Then `waypost verify` runs your checks and writes a
receipt that says what passed, what failed, what only warned and what never ran.

It runs no daemon, installs no hooks, and reads your repository without executing
its code until you ask it to verify. It wraps your existing test commands and
leaves your stack, linters, and design choices untouched.

## Peek inside

Click through. Each sample uses the real output format, trimmed, on an invented project.

<details>
<summary><b>1. The honest receipt: <code>PASS · FAIL · WARN · SKIP</code></b></summary>

Most CI pages have two colours. Waypost has four, because "it didn't run" and "it
passed" are different facts. Here is a pull request where seven checks pass, one
warns and one times out:

> ## Waypost Verification Receipt — `FAIL`
> - **Authority:** `ci` | **CLI:** `waypost 0.21.0` (schema `1`, resolver `1`)
> - **Escalation:** trust_boundary=`false`, policy_floor=`false`, full_repo=`false`
> - **Totals:** 7 PASS · 1 FAIL · 1 WARN · 0 SKIP
>
> | Check | Status | Required | Exit | Duration | Reason |
> | --- | --- | --- | ---: | ---: | --- |
> | typecheck | **PASS** | true | 0 | 8412ms | |
> | lint | **PASS** | true | 0 | 3120ms | |
> | unit-tests | **PASS** | true | 0 | 21877ms | |
> | contract-compat | **PASS** | true | 0 | 1904ms | |
> | e2e-smoke | **FAIL** | true | -1 | 300000ms | timed out after 5m0s |
> | waypost-boundaries | **PASS** | true | 0 | 41ms | 0 violations (412 files, 1980 imports, 23 edges) |
> | waypost-guard | **PASS** | true | 0 | 96ms | |
> | waypost-staleness | **PASS** | true | 0 | 8ms | |
> | agent-governance | **WARN** | false | 0 | 12ms | reading_budget: 2,310 words load in every session |

The run fails because a check that timed out did not prove the change works, so it
fails. The warning stays a warning: it doesn't block the merge, and it doesn't
get rounded up to `PASS` either. Had `e2e-smoke` been unable to run because its
browser was missing, it would still read `FAIL`, because `SKIP` never counts as
`PASS` for a required check. Output is capped at 64 KiB (head and tail, so the stack
trace survives) and scrubbed for common secrets. Local receipts record a worktree
fingerprint, so an old green result goes stale the moment you edit a file.

</details>

<details>
<summary><b>2. Blast radius: <code>waypost graph</code></b></summary>

`waypost graph` reads imports in TypeScript and JavaScript (including `tsconfig`
paths and npm, pnpm, yarn and bun workspaces), Go, Python and Rust. It needs no
cache database and runs in milliseconds.

```console
$ waypost graph --changed --check-boundaries
Waypost Architecture Graph (files=412, imports=1980, edges=23, cycles=1, violations=1, boundaries=enforce)
  high_fan_in_hubs: shared, api-client

Live Import Cycles (1):
  - auth, billing (witness: auth -> billing -> auth)
      at src/auth/session.ts:9 ("@app/billing/plan" -> src/billing/plan.ts)
      at src/billing/invoice.ts:14 ("@app/auth/session" -> src/auth/session.ts)

Boundary Violations (1):
  - [error/cycle] no-cycles: circular component import cycle: auth -> billing -> auth (cyclic components: auth, billing)

Blast Radius (--changed):
  changed_files:        2
  direct_importers:     9
  transitive_files:     37
  direct_components:    auth
  transitive_dependents: billing, web, mobile
```

The `at file:line` witnesses are the imports to fix. Boundary rules (`no_cycles`,
`allow_depends_on`, `deny_depends_on`, `public_entrypoints` and friends) run in
`waypost verify` as `waypost-boundaries`, and `ratchet` mode lets a repository with
old debt fail only on new violations. Code in a language the graph can't parse yet
gets a warning, not a clean pass it never earned. `--mermaid` draws the graph.

</details>

<details>
<summary><b>3. What an agent actually sees: <code>waypost context --changed</code></b></summary>

This is the first command an agent runs. It's short on purpose, because every line
costs reading.

```console
$ waypost context --changed
Waypost change context · base 9d03be1a44c2 · dirty true
Touched components auth
Reverse impact billing, web, mobile
Selected checks typecheck, unit-tests, contract-compat, waypost-boundaries
- trust-boundary-escalation Edits to policy, lockfiles, workflows, or trust paths escalate to full repository verification.
- sessions-server-side Session tokens never reach browser storage.
Decision 0007 Keep sessions on the server (accepted) docs/decisions/0007-sessions.md
  reopen when: Sign-in moves to an external provider
Retired Jest (use Vitest)
Learned failure stale-session (high impact): Users stayed signed in after a password reset. [skill_edit]
Untested changes auth
Review tier focused, run waypost review before reporting completion
```

In a dozen lines the agent learns what it touched, who depends on it, which checks
will judge it, which decision not to undo, what the project retired, and which
mistake the team already paid for. A project without decision or outcome files
simply sees fewer lines.

</details>

<details>
<summary><b>4. Learning from mistakes without rule bloat</b></summary>

Most projects learn by adding a sentence to `AGENTS.md`. Waypost wants each lesson
to end in a check, so the guidance can shrink again. The **first time** a stale
cache ships, fix it and keep a regression test. The **second time**, write it down
where the next session will see it:

```bash
waypost outcomes add --kind failure --pattern stale-cache --scope "src/api/**" \
  --summary "Prices stayed old for a day after a deploy." --impact high \
  --remedy-kind check
```

`waypost sync` reports `recurring_outcome` once two failures share that pattern and
nothing mechanical holds the remedy. **Graduate it** when a test owns the lesson,
and the entry stops costing reading time:

```bash
waypost outcomes close stale-cache-2026-12-25 --status mechanized --remedy-ref cache-ttl-test
```

`sync` checks that `cache-ttl-test` really exists (`outcome_remedy_missing`), that the
scope still matches something (`outcome_scope_unmatched`), and whether the same
failure came back after you mechanized it (`outcome_regressed`).

**Retire** what the project replaced, so old guidance can't bring it back:

```yaml
retirements:
  - id: jest
    retired: Jest
    replaced_by: Vitest
    match: { literals: ["jest"], paths: ["**/jest.config.*"] }
    mode: ratchet   # fail when a file gains new mentions
```

**Check the routing.** When only judgement can catch a mistake, fix the line in the
skill that allowed it, then confirm the right skill still fires for the right files:

```bash
waypost skills route --brief src/api/cache.ts   # preview relevant skills and live lessons before editing
waypost skills --changed                # how many words this change added
```

</details>

<details>
<summary><b>5. The CI policy floor</b></summary>

A pull request can edit `.waypost.yaml`, the lock, the check scripts and the CI
workflow. So in CI, Waypost reads the policy from the target branch and treats it
as the floor. Suppose a pull request deletes a required check, raises a blocking
budget, and sneaks invisible characters into instruction files:

```console
$ waypost verify --mode ci --frozen --base "$BASE_SHA"   # abridged
- required base check "e2e-smoke" was removed or disabled
- PR raises agents_policy.max_always_words from 1800 to 4000
- FAIL [hidden_text] packages/web/AGENTS.md:12 hides U+202E, which an agent reads and a reviewer cannot see
- FAIL [hidden_text] .cursor/rules/review.mdc:3 hides U+200B, which an agent reads and a reviewer cannot see
```

Deleting a required check or loosening a blocking budget fails preflight before
external commands run (when a pull request instead modifies a required check's
command, Waypost runs both the base and candidate commands). You can preview all
static floor checks and the exact CI command union before pushing with
`waypost verify --preflight --base origin/main` — it runs zero project tests and
never emits a verification receipt. The invisible characters fail because an agent reads them and a reviewer can't, and they can
never be baselined. Waypost looks for them in root and nested `AGENTS.md`,
`CLAUDE.md` and `GEMINI.md`, `.github/copilot-instructions.md`,
`.github/instructions/*.instructions.md`, `.cursor/rules/`, and every skill and
agent page. `.waypost.local.yaml` helps on your laptop and is ignored in CI.

</details>

## 60-Second Quickstart

### Install

**Prebuilt binary.** Each [GitHub Release](https://github.com/Farzin312/waypost/releases)
ships `darwin` (arm64, amd64), `linux` (amd64, arm64) and `windows` (amd64) binaries
with a `SHA256SUMS.txt`:

```bash
# Pick your platform: waypost-darwin-arm64, waypost-linux-amd64, waypost-windows-amd64.exe, ...
BIN=waypost-darwin-arm64
curl -fsSLO "https://github.com/Farzin312/waypost/releases/latest/download/$BIN"
curl -fsSLO "https://github.com/Farzin312/waypost/releases/latest/download/SHA256SUMS.txt"
grep " $BIN\$" SHA256SUMS.txt | shasum -a 256 -c -   # or sha256sum -c - on Linux
chmod +x "$BIN" && sudo mv "$BIN" /usr/local/bin/waypost
```

**With Go:** `go install github.com/Farzin312/waypost/cmd/waypost@latest`

**From source** (pure Go, no C toolchain):

```bash
git clone https://github.com/Farzin312/waypost.git && cd waypost
CGO_ENABLED=0 go build -o waypost ./cmd/waypost
```

### Day one

```bash
waypost prepare --apply    # detect the stack, write .waypost.yaml, .waypost.lock and an AGENTS.md block
waypost doctor             # check that the setup reaches your agent, without running project code
waypost context --changed  # see what the next change touches
waypost verify             # run the checks and write the receipt
```

Without `--apply`, `prepare` prints the plan and changes nothing. Add `--ci` for a
GitHub workflow, `--ui on` for a planned interface, `--story` for narrative work or
`--episode slug` for a video script. Custom lines in `AGENTS.md` and existing CI
jobs stay untouched.
Or tell your agent "set this project up with Waypost" and describe what you're
building: the managed `AGENTS.md` block tells it which flags to pick and when.

## How it fits together

```mermaid
flowchart LR
    subgraph Read["What the agent reads"]
        Context["context"]
        Graph["graph"]
        Decisions["decisions"]
        Outcomes["outcomes"]
        Skills["skills"]
    end
    Preset["Shared preset (builtin, GitHub or HTTPS)"] -->|single-parent extends| Config[".waypost.yaml"]
    Config -->|SHA-256 pinned| Lock[".waypost.lock"]
    Repo["Your repository: manifests, imports, decision records, skills"] --> Read
    Config --> Read
    Read --> Agent["Any AI coding agent"]
    Agent --> Verify["Fail-closed verify"]
    Lock --> Verify
    Floor["Target-branch policy floor"] --> Verify
    Verify --> Receipt["receipt.v1.json + PR Markdown"]
```

## What each command handles

| Command | What it does |
| --- | --- |
| **Orientation and architecture** | |
| `prepare`, `init` | Detect the stack, choose a preset, write policy and the lock |
| `context` | The component map, and with `--changed`, what a change touches |
| `graph` | Live import graph, cycles, blast radius and boundary rules |
| `spec`, `history` | A component's contract and its changes over time, from Git |
| `pins` | Cross-repository artifact pins and lock integrity |
| `doctor` | Is the setup complete, and does it reach the agent? |
| **Memory, learning and keeping guidance small** | |
| `decisions` | Lists decision records and surfaces them by scope |
| `outcomes` | A short list of wins and failures, until a check owns each lesson |
| `retirements` (in `.waypost.yaml`) | Names what the project replaced and flags text that brings it back |
| `skills new / route / vet / fetch / mirror / retire` | Scaffold, test routing, review, install, link and remove skills and agents |
| `cleanup` | Says what could go and what to keep. It never deletes anything |
| `outdated` | Stale presets, expired workarounds and updates due for review |
| **Fail-closed verification and review** | |
| `verify` | Runs the checks and writes the four-state receipt |
| `guard` | Secrets, unsafe SQL and sinks, migration safety, module size |
| `review` | How much independent review a change deserves: `none`, `focused` or `deep` |
| `sync` | Finds drift between the code and the policy, and repairs what is safe |
| `upgrade` | Moves to a newer preset, showing every permission change first |

**Optional companions.** They cost nothing until a project uses them.

- `waypost ui` builds the [bundled UI module](packages/ui) on demand for static UI
  checks, prototypes, browser probes and an image sharpness audit. Non-UI projects
  never need Node.
- `waypost video check` measures a finished film with `ffprobe` and `ffmpeg`:
  metadata, real motion versus slideshow pans, audio transitions, day and night cuts,
  narration pace and contact sheets. `waypost video compare` puts a reference
  beside a candidate with an overlay of their edges, and leaves the judgement to
  you. See [the video guide](docs/VIDEO.md).

## Works with any agent

Waypost speaks in plain files and a CLI, so any agent that reads files and runs
shell commands can use it: Claude Code, OpenAI Codex, Gemini and Antigravity,
GitHub Copilot, Cursor, OpenCode, and whatever ships next year. Every read command
also takes `--format json`. `waypost doctor` checks that a separate `CLAUDE.md` or
`GEMINI.md` actually imports `AGENTS.md`, because a Markdown link alone loads nothing.

## GitHub Action

Pin `Farzin312/waypost/action` to a full release commit SHA and check out with full
history. The Action builds Waypost from its own source, runs offline sync, derives
the base from the event and publishes the receipt. `waypost init --ci` can write the
workflow for you, with Dependabot settings for the manifests it finds.

## Documentation

- [Architecture and threat model](docs/ARCHITECTURE.md)
- [Component map and reusable work](docs/COMPONENT_MAP.md)
- [Agent governance: skills, guidance budgets, outcomes, retirements, cleanup](docs/GOVERNANCE.md)
- [Release notes and the `invariant` versus `crutch` model](docs/EVOLUTION.md)
- [Composing external tools, starter checks and the UI bundle](docs/PACKAGING.md)
- [Making a video with Waypost](docs/VIDEO.md)
- [Decision records](docs/decisions/)
- JSON schemas: [waypost.v1](schemas/waypost.v1.schema.json) · [lock.v1](schemas/lock.v1.schema.json) · [receipt.v1](schemas/receipt.v1.schema.json) · [spec.v1](schemas/spec.v1.schema.json) · [history.v1](schemas/history.v1.schema.json) · [pins.v1](schemas/pins.v1.schema.json)
- Examples: [TypeScript app](examples/app-ts/.waypost.yaml) · [Unreal C++ and Python](examples/polyglot-native/.waypost.yaml) · [a 52-second stop-motion paper edit](examples/one-lump.md)

## Contributing, security and license

Read [CONTRIBUTING.md](CONTRIBUTING.md) before opening a pull request: Waypost holds
itself to its own checks. Report vulnerabilities privately as described in
[SECURITY.md](SECURITY.md). Waypost is MIT licensed; see [LICENSE](LICENSE).
