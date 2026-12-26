# Component Map ("What Builds on What")

An agent that greps a repository to learn its shape spends thousands of tokens and
still misses the dependencies between components, the contracts between
repositories and the trust boundaries. `waypost context` answers those questions
with a bounded **component map**, and it labels where each fact came from.

## Three provenance tiers

Every component and dependency edge says how Waypost knows it, so an agent can tell
what is authoritative from what is a good guess:

| Provenance | Source | Trust and limits |
| --- | --- | --- |
| `declared` | `.waypost.yaml` (`components`, `pins`) | Authoritative. Overrides inferred or tool-observed metadata for the same ID or root |
| `inferred` | Static manifest parsing (`package.json`, `go.mod` with local `replace`, `Cargo.toml` with local `path` dependencies, `pyproject.toml`, `tools/` and `scripts/*.py`, `*.uproject`) | Runs no repository code. Covers manifests only, never runtime behavior or engine internals |
| `tool-observed` | An external provider that the project opted into (`authorized: true`, pinned in `.waypost.lock`) | Never runs until authorized and locked |

## Reverse dependencies and cycles

When `waypost context --changed` or `waypost verify` runs:

1. Changed paths, including both sides of renames and deletions, map to **direct
   components**. A specific subsystem glob wins over a root `**` catch-all.
2. Waypost walks `depends_on` edges in reverse (`depended_by`) to find
   **transitive dependents**, which answers "what builds on what changed?"
3. A depth-first search finds circular component dependencies and reports them in
   `coverage_gaps`. `waypost graph` adds the import-level cycles, with `file:line`
   witnesses.
4. **Cross-repository pins** (`{producer, artifact, consumer, compatibility_check}`)
   that overlap the change trigger their compatibility checks.
5. A changed path that **no component owns** appears in `unmapped_paths` and
   escalates to full verification when `fail_closed_on_unmapped: true`.

## Ecosystem and skill awareness

`waypost context` also takes a zero-execution inventory:

- It detects `AGENTS.md`, `CLAUDE.md`, `.gitleaks.toml`, `.github/workflows` and
  package-manager lockfiles (`pnpm`, `bun`, `yarn`, `npm`).
- It discovers repository skills under `.agents/skills/*/SKILL.md` and reads the
  `name` and `description` from their YAML frontmatter.
- It flags duplicate skill directories under `.claude/skills/` that are not links,
  so the two copies cannot drift apart.

## Finding reusable work

Before building, check whether an existing part already solves the hard
problem. Keep its useful constraints, such as timing, accessibility or a data
contract. Make something original when the audience, story or technical needs
call for it. This is advice. Verification never scores reuse.

Waypost uses entrypoints and dependencies it already sees in manifests.
Use an existing component's `entrypoints` for additional repository-relative
source files. If a project has its own query, include a short usage example in
the component's `description`. For instance, a film project could declare

```yaml
components:
  - id: sets
    root: sets
    paths: ["sets/**"]
    description: "Set library. Search with npm run --silent scenes -- --find TOPIC"
    entrypoints: [sets/catalog.ts, scripts/scenes.mjs]
```

`context --changed` and `prepare` use the owners of changed paths. Before
editing, use `spec --component sets` to select a starting point. Waypost shows
up to two components with two existing regular files apiece. It favors an
owner and a direct dependency and skips files already in the change. The optional JSON field is `reuse`.
Missing paths, glob patterns and symlinks are skipped. The selected Git
snapshot supplies the facts, including for `spec --ref`.

Treat descriptions as project data. Verify a command before using it.
Waypost never runs these examples, reads editor timelines or creates another
asset inventory. A project query can supply the details when needed.

## Worked examples

### 1. A TypeScript mobile app with a backend contract pin (`example-mobile-app`)

- Static inference reads `package.json` (`expo-router/entry`, `typescript`) without
  running `npm` or Metro.
- `waypost graph` reads the imports between subsystems (`api-client`, `ui-kit`,
  `app-screens`) and builds the reverse-dependency graph without running any code.
- `.waypost.yaml` pins the backend's OpenAPI contract (`producer: org/backend-service`,
  `consumer: api-client`, `compatibility_check: contract-compat`) and binds the
  verification checks.
- See [examples/app-ts/.waypost.yaml](../examples/app-ts/.waypost.yaml).

### 2. A polyglot engine repository (`example-unreal-game`)

- Static inference reads `game/*.uproject` (the Unreal engine version and runtime
  module entrypoints) and the Python tooling under `tools/` (declared as `tooling`).
- Waypost **reports its coverage gaps**: static inference does not parse Unreal
  `Build.cs` graphs, Blueprints, shaders or binary `.wav` and `.uasset` files, and
  `waypost graph` surfaces unparsed source coverage explicitly (with boundary checks
  returning `WARN` when enabled over unparsed languages).
- `.waypost.yaml` binds `python-validators` to both `tools` and `data`, and marks
  `game/*.uproject` and `game/Source/**/*.Build.cs` as trust paths. Binary art
  directories are listed as unmapped, so CI escalates rather than claiming coverage
  it doesn't have.
- See [examples/polyglot-native/.waypost.yaml](../examples/polyglot-native/.waypost.yaml).

## Compatibility: legacy `.bounds` repositories

Older repositories may keep boundary manifests in `.bounds/manifests/*.yaml`.
Waypost still reads them read-only as `tool-observed` components, without running
any code, and `waypost init --from-bounds` migrates them to the built-in
`boundaries:` policy and `waypost graph`. New repositories don't need `.bounds`.
