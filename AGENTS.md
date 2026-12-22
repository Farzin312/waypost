# AGENTS.md

`waypost` is a pure-Go (`CGO_ENABLED=0`) CLI for agent-first repository orientation, inheritable delivery policy, and fail-closed verification.

## Core Design Invariants

- Keep `waypost` **100% pure Go (zero CGO)** so single binaries cross-compile cleanly for `darwin`, `linux`, and `windows`.
- Keep `init`, default `context`, `spec`, and `history` static.
- Reproduce bugs at the nearest behavioral seam, observe the failure where feasible, and retain the regression test. Add seam tests for behavior changes.
- Never report `SKIP` or `WARN` as `PASS`, and never let `.waypost.local.yaml` affect `--mode ci`.
- Preserve the v1 command surface (`init`, `context`, `verify`, `upgrade`, `version`) and versioned schemas under `schemas/`.
- **Release rollout & active-work inheritance:** Whenever cutting a new Waypost CLI, preset, or rule release, follow `fz-waypost-governance/references/rollout.md` — install the updated binary, upgrade every clean owned Waypost repo (`waypost upgrade --apply` / `waypost sync --apply` / `waypost verify`), track pending repos in `~/agent-skills/state/waypost-rollout.json`, and communicate directly with any live T3 working session (`t3_thread_send`) instead of mutating active work cross-thread.

<!-- waypost:begin -->
## Waypost Contract

- In this project only, infer flags from the brief and run `waypost prepare --apply` before a new build, major phase, first UI, tooling change or requested episode. Repeat when the first manifest or test scripts arrive. Use `--ui on` for a planned interface, `--story` for narrative, `--episode slug` for video and `--ci` for new GitHub CI. Run `waypost doctor` before implementation. Skip setup for routine fixes and discussion-only requests.
- Run `waypost context --changed` to orient and resume work.
- Use `waypost spec --component ID` and `waypost history` for contracts, changes and possible reuse. Create an original when it better fits the brief.
- Inspect architecture with `waypost graph` and reconcile policy with `waypost sync --apply`.
- When a mistake recurs, let a type, test or check catch it. If only judgement can, correct the line in the skill or agent that allowed it instead of adding one. Run `waypost skills --changed` before and after.
- On consequential multi-option forks (architecture, UX, story, strategy), weigh independent perspectives before committing and record rejected options.
- Run `waypost review` before reporting completion; skip when tier is none, otherwise follow its project-adaptive review loop (reproduce findings, fix confirmed issues, re-verify, max 2 passes).
- Run `waypost verify` before reporting completion. Policy lives in `.waypost.yaml` and `.waypost.lock`.
<!-- waypost:end -->
