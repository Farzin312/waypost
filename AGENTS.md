# AGENTS.md

`waypost` is a pure-Go (`CGO_ENABLED=0`) CLI for agent-first repository orientation, inheritable delivery policy, and fail-closed verification.

## Core Design Invariants

- Keep `waypost` **100% pure Go (zero CGO)** so single binaries cross-compile cleanly for `darwin`, `linux`, and `windows`.
- Keep `init`, default `context`, `spec`, and `history` static.
- Reproduce bugs at the nearest behavioral seam, observe the failure where feasible, and retain the regression test. Add seam tests for behavior changes.
- Never report `SKIP` or `WARN` as `PASS`, and never let `.waypost.local.yaml` affect `--mode ci`.
- Preserve the v1 command surface (`init`, `context`, `verify`, `upgrade`, `version`) and versioned schemas under `schemas/`.

<!-- waypost:begin -->
## Waypost Contract

- In this project only, infer flags from the brief and run `waypost prepare --apply` before a new build, major phase, first UI, tooling change or requested episode. Repeat when the first manifest or test scripts arrive. Use `--ui on` for a planned interface, `--story` for narrative, `--episode slug` for video and `--ci` for new GitHub CI. Run `waypost doctor` before implementation. Skip setup for routine fixes and discussion-only requests.
- Run `waypost context --changed` to orient and resume work.
- Use `waypost spec --component ID` and `waypost history` for contracts, changes and possible reuse. Create an original when it better fits the brief.
- Inspect architecture with `waypost graph` and reconcile policy with `waypost sync --apply`.
- Run `waypost skills` before creating or changing skills or repo agents.
- On consequential multi-option forks (architecture, UX, story, strategy), weigh independent perspectives before committing and record rejected options.
- Run `waypost verify` before reporting completion. Policy lives in `.waypost.yaml` and `.waypost.lock`.
<!-- waypost:end -->
