# Waypost Architecture (v1 Contract · CLI v0.16.1)

Waypost is a single-binary, pure-Go (`CGO_ENABLED=0`) control plane for **agent-first repositories**. It replaces vendored per-repo delivery scripts and bloated passive markdown rules with small, deterministic, offline-first primitives:

1. **Inheritable Policy & Frozen Lockfile** (`.waypost.yaml` + `.waypost.lock`, Preset `1.6.0`)
2. **Honest Component Map, Architecture Graph & Decision Inheritance** (`waypost context`, `waypost graph`, `waypost decisions`, `waypost spec`, `waypost history`, `waypost review`)
3. **Agent Skill/Guard Governance & Optional UI/Video Gates** (`waypost skills`, `waypost guard`, `waypost ui`, `waypost video`)
4. **Fail-Closed Verification & Provenance Receipts** (`waypost verify` → `receipt.v1.json`)

## Surface & Modularity (v0.16.1)

Waypost preserves the v1 schema contract (`schema_version: "1"`, `resolver_version: "1"`) while growing cleanly through pure-Go, boundary-checked internal packages (`waypost-boundaries` enforced on itself with zero cycles):

- **Core commands:** `init`, `prepare`, `doctor`, `context` (with `--changed`), `review`, `decisions`, `outcomes`, `graph`, `spec`, `history`, `sync`, `outdated`, `cleanup`, `skills` (`--changed` / `vet` / `fetch` / `mirror` / `retire` / `baseline`), `guard`, `pins`, `ui`, `video`, `verify`, `upgrade`, `version`
- **Versioned JSON schemas:** `waypost.v1.schema.json`, `lock.v1.schema.json`, `receipt.v1.schema.json`, `spec.v1.schema.json`, `history.v1.schema.json`, `pins.v1.schema.json`
- **Embedded presets (`1.0.0`–`1.6.0`, older versions byte-immutable):** `builtin:base`, `builtin:app-ts`, `builtin:app-ui`, `builtin:polyglot-native`
- **Bundled optional UI module:** `packages/ui` (`waypost-ui`, auto-provisioned only for UI projects; zero Node dependency for non-UI repos)
- **Composite GitHub Action:** `action/action.yml`

### Explicitly Kept Out of Waypost Core

To keep Waypost fast, deterministic, vendor-neutral, and offline-verifiable in CI, core intentionally does **not** include:

- Multi-parent / diamond preset inheritance (v1 enforces single-parent `extends` only)
- Online skill discovery, automatic upstream package installation, or LLM inference / cross-family council orchestration (those belong in user-level harness tooling, while Waypost owns deterministic offline policy, decision surfacing, and verification)
- Client-specific hook compilers or background daemons/watchers
- Verdicts on taste, media suppliers, or automatic deletion
- Hardcoded house visual styles or regex prose/copy-slop linters

## Policy Authority & Threat Model

Passive markdown rules fail reliably under long context and agent drift, and **a pull request can modify `.waypost.yaml`, `.waypost.lock`, check scripts, or CI workflows**. Waypost defends against accidental and adversarial weakening via five rules:

1. **Base-Branch Policy Floor (`--mode ci`):** Waypost reads `git show <base>:.waypost.yaml` and compares required checks and `trust_paths` against the PR head. If a PR removes a required check or downgrades `required: true` to `false`, Waypost records a `tampering_finding`, restores the check from the base floor, and escalates to full repository verification. The same holds for boundaries: a new `depends_on` between existing components counts only once the base branch declares it, so land that policy change first.
2. **Both Sides of Renames & Deletions:** Diff evaluation uses `git diff -M --name-status` and inspects both `old_path` and `new_path` on renames/copies as well as deletions, preventing a PR from moving a file out of a trust boundary to evade checks.
3. **Fail-Closed Escalation:** Unmapped changed paths (when `fail_closed_on_unmapped: true`), missing merge-bases, or edits to `.waypost.yaml`, `.waypost.lock`, `.github/workflows/**`, or `trust_paths` escalate automatically to full repository verification.
4. **Zero Local-Override Leakage in CI:** `.waypost.local.yaml` is gitignored and strictly ignored in `--mode ci` (`local_override_ignored: true` in the receipt).
5. **Honest 4-State Receipts, Bounded Reads & Redaction:** Every check reports strictly `PASS`, `FAIL`, `WARN`, or `SKIP`. Unavailable required binaries (`requires_bin`) fail closed as `FAIL`, never `PASS` or `SKIP`. Decision records (`internal/decisions`) are strictly bounded read-only evidence (never executable authority) and omitted completely when absent. Fully superseding a record permits one thing: removing, in the same change, the blocking retirement (`internal/staleness`) that names it. `outcomes.yaml` is evidence in the same way, and `waypost cleanup` (`internal/cleanup`) only reads: it has no way to delete, tag or write. Captured excerpts are bounded and scrubbed for common credential patterns before writing `receipt.v1.json`.

## Why Pure Go for Waypost (While Target Apps Stay Polyglot)

Waypost is written in **Pure Go (`CGO_ENABLED=0`)** because the harness itself must run identically on macOS, Linux CI runners, and Windows developer machines with zero Node/Python/Ruby runtime version friction, sub-50ms startup, deterministic cross-compilation, and strong AI-assisted maintainability. Pure leaf packages (`internal/version`, `internal/presets`, `internal/shellcmd`, `internal/remote`) stay zero-dependency by enforced boundary rule.

Target applications remain in whatever language best fits their domain (TypeScript/React Native/Expo, Unreal C++, Rust, Python, Go, video/media pipelines). Waypost never forces an application's stack—it adapts to each repository through static manifest inference, presets, and optional companion tools.

## Independent Versioning for Clean Rollback

`cli_version`, `schema_version`, and `resolver_version` are tracked independently in `internal/version`, `.waypost.lock`, and `receipt.v1.json`. Because CLI releases like `v0.16.1` preserve `schema_version: "1"` and `resolver_version: "1"` while keeping older embedded presets byte-immutable (`1.0.0`–`1.6.0`), existing locks remain valid and `git revert` always restores the previous verified state cleanly.
