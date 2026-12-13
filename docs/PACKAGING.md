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

New installations and generated CI use `waypost-ui@0.2.0`. A working
`--version` of at least 0.1.0 remains supported. `waypost doctor` warns
about older supported versions without installing tools.

Waypost's governance scanner, mirror validation, and report parser are part of the pure-Go binary. For repositories that use the `app-ui` preset, the generated policy invokes `waypost:ui` through the project's package manager or invokes the separate `waypost-ui` executable. Provision the declared check executable in the CI environment. The check writes its v1 JSON report to the private `WAYPOST_REPORT_PATH` supplied on each attempt. Verification includes bounded findings in the ordinary v1 receipt.
