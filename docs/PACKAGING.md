# Composing External Agent Tools & Standards

Waypost does **not** reinvent linters, secret scanners, architecture boundary checkers, or skill registries—and it **never vendors thousands of lines of third-party scripts** into your target repositories.

Instead, Waypost composes actively maintained OSS standards and tools through `.waypost.yaml`, SHA-256-pinned remote presets, and `.waypost.lock`:

## Ecosystem Integration Map

| Capability | Standard / OSS Tool | How Waypost Composes It |
| --- | --- | --- |
| Agent Entrypoint | [AGENTS.md](https://agents.md) (AAIF) | `waypost init` manages a compact `<!-- waypost:begin -->` pointer block while preserving user instructions (optional `--claude-md` creates `@AGENTS.md` pointer) |
| Reusable Skills | [agentskills.io](https://agentskills.io) | Discovered read-only under `.agents/skills/*/SKILL.md` (with `.claude/skills/` duplicate warnings) and declared under `skills:` with `authorized: false` default |
| Architecture & Module Boundaries | **Built-in `waypost graph` & `boundaries:`** (replaces legacy `.bounds`) | Native pure-Go polyglot static import scanner (TS/JS, Go, Python, Rust) enforced inside `waypost verify`; use `waypost init --from-bounds` to retire legacy `.bounds/` cleanly |
| Shared Org Presets | `github:<owner>/<repo>/<path>@<ref>` or `https://...` | Inherited via single-parent `extends`, SHA-256-pinned in `.waypost.lock`, cached content-addressed under `~/.cache/waypost/presets/`, and verifiable `--offline` |
| Secret Scanning | `gitleaks` | Declared as a required `check` with `requires_bin: gitleaks` (fails closed if missing in CI) |
| Dependency vulnerabilities | `osv-scanner` | Declared as a check with `requires_bin: osv-scanner`, scheduled apart from pull requests when new advisories should not block unrelated work |
| GitHub Actions security | `zizmor`, `actionlint` | Declared as checks scoped to `.github/workflows/**` |
| Game builds and playtests | The engine's own headless runner | Declared as checks with `requires_bin` and `workdir`. A relative `requires_bin` is resolved from the check's `workdir` |
| Spend / Budget Guards | `costlock` or repo wrapper scripts | Invoked as standard checks or CI steps alongside `waypost verify` |

## Explicit Execution Authorization Gate

Fetching or referencing an external preset, skill, or provider **never auto-executes scripts, prompts, or hooks**:

1. Every `skill` and `provider` defaults to `authorized: false`.
2. `waypost context` reports unauthorized providers transparently without running them.
3. Remote presets cannot extend local filesystem paths, reject HTTPS-to-HTTP redirect downgrades, and fail closed on SHA-256 mismatch or unpinned refs in `--mode ci`, `--frozen`, or `--offline`.
4. Enabling `authorized: true` (or changing a provider's command) is explicitly surfaced as a **WARNING — permission/authorization change** in `waypost upgrade --dry-run`, pinned in `.waypost.lock`, and rejected in `--mode ci --frozen` if unreviewed/unlocked.

## Repository governance and UI checks

Skill intake downloads only the pinned `SKILL.md` and directly linked
`references/*.md` over HTTPS. The total limit is eight files and 512 KiB.
It never runs scripts or hooks. The optional `sha256` pins the installed
`SKILL.md`, and `version` records the source repository and short commit ID.

Waypost 0.6.2 through 0.10.0 carry the UI 0.3.1 source and npm lockfile from
[`packages/ui`](../packages/ui) in the Go binary. It excludes npm dependencies,
tests, browsers and built assets. A fresh UI setup needs npm and a compatible
Node release (22.22.2+, 24.15+ or 26+). The installer builds in isolation with
locked dependencies and lifecycle scripts disabled, then checks the executable
before publishing the cache under a digest of the bundled files. Version and
help are lightweight. Run `waypost ui static` in an initialized project to
exercise the actual checker.

Use this bundled install for the locked dependency set. UI 0.3.1 uses
`@google/design.md` 0.5.0 and pins a patched `glob` through an npm override on
`@bundled-es-modules/glob`. Installing a tarball as another project's dependency
does not apply its npm overrides. Audit that dependency tree separately.

`waypost ui ensure` reuses a supported installation. To pin UI to the same
Waypost build as the rest of a GitHub Actions job, run this after setting up Node
and before the step that calls frozen verification.

```sh
UI="$(waypost ui ensure --bundled --format path)"
dirname "$UI" >> "$GITHUB_PATH"
```

`--bundled` ignores PATH tools, legacy caches and custom package overrides.
Ordinary resolution supports existing executables from 0.1.0 for compatible
commands. With the pinned Waypost GitHub Action, set `bundled-ui: "true"` after setting up Node to reuse its verifier in the same step. Use the current bundle for the full UX and interactive story briefs.
`waypost ui --offline static` can reuse the cache. Offline verification and CI
require the tool on PATH. `WAYPOST_NO_AUTO_DOWNLOAD=1` disables automatic
installation. An explicit browser probe can still reach the specified app.

`waypost prepare` reads local inputs without executing project code. `--apply`
can install the bundled UI and add reviewed kinds of checks to starter policy.
It never installs skills, changes personal settings or baselines UI findings.
An agent must read the project's instructions to follow them. `doctor` and
`prepare` check for the setup instruction and common Claude and Gemini imports
within the project. They flag missing links without changing those files.
Use `@../AGENTS.md` in `.claude/CLAUDE.md`, or include `AGENTS.md` in Gemini's
project `context.fileName` list. A Markdown link alone does not load a file.
The bounded static check cannot prove which instructions a live agent read.


Use `waypost skills vet` and compare a representative task with and without
a candidate before pinning it. Review expiring workarounds with `waypost sync`.

Waypost's governance scanner, mirror validation, and report parser are part of the pure-Go binary. For repositories that use the `app-ui` preset, the generated policy invokes `waypost:ui` through the project's package manager or invokes the separate `waypost-ui` executable. Provision the declared check executable in the CI environment. The check writes its v1 JSON report to the private `WAYPOST_REPORT_PATH` supplied on each attempt. Verification includes bounded findings in the ordinary v1 receipt.

## Starter checks

`init` marks its generated policy with `# waypost:starter-checks`. Rerun
`prepare --apply` when the first manifest, test, typecheck or lint script
arrives, and after adding a workspace. It adds known runner commands for Go,
Cargo, Node and Python and refreshes the lock. Existing runners keep their IDs
when a new package sorts ahead of them. If a workspace moves, a script
disappears or the package manager changes, review the warning and update
the affected checks yourself. Setup never runs the discovered scripts.
Review the diff before verification. A command like `npm test` runs project code.

Setup stops if it cannot read or parse a discovered manifest. This includes
nested packages that the starter workflow would try to install. Keep malformed
test inputs under a distinct filename such as `package.json.txt` and copy them
into a temporary project during the test. For Python's `unittest` runner,
include `__init__.py` in subdirectories of `tests/` so discovery can enter them.

A missing TypeScript script can temporarily disable a preset check. Only a
single generated entry marked `# waypost:until-script` can be reactivated.
Delete that comment to keep the check disabled. Remove the starter header
line to manage all project commands yourself. If an explicit opt-out names
a check without its workspace, Waypost leaves that runner alone and warns
when new workspaces make the choice ambiguous. Set the intended command
and working directory in `.waypost.yaml`. After a manual policy edit,
review `waypost sync`, then run `waypost sync --apply` to refresh the lock.
For rollback, restore the policy, lock and generated workflow together.

An untouched empty base or UI starter from 0.6.0 or 0.6.1 can gain checks
on its next preparation. This includes a base starter that later gained
the default UI check. Edited legacy policies and custom check suites stay
under the project's control. A check declared and disabled in the same v1
file stays disabled and produces a warning. The receipt's
`summary.project_checks` counts configured project commands. Consult the
individual statuses to see which actually ran.
