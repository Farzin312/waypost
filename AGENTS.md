# AGENTS.md

`waypost` is a pure-Go (`CGO_ENABLED=0`) CLI that gives AI coding agents a map of a repository, inheritable delivery policy, and fail-closed verification. These notes are for anyone, human or agent, changing Waypost itself. [CONTRIBUTING.md](CONTRIBUTING.md) has the build and release steps.

## Core design invariants

- Keep `waypost` **100% pure Go (zero CGO)** so single binaries cross-compile cleanly for `darwin`, `linux` and `windows`.
- Keep `init`, default `context`, `spec` and `history` static: they read files and Git, and never run project code.
- Reproduce bugs at the nearest behavioral seam, observe the failure where feasible, and keep the regression test. Add seam tests for behavior changes.
- Never report `SKIP` or `WARN` as `PASS`, and never let `.waypost.local.yaml` affect `--mode ci`.
- Preserve the v1 command surface (`init`, `context`, `verify`, `upgrade`, `version`), the versioned schemas under `schemas/`, and every released preset. Presets `1.0.0` to `1.6.0` are byte-immutable, so a change goes into the next preset version.

## Waypost follows its own rules

Changes to Waypost are not exempt from the checks it ships. The repository runs `guard_policy: enforce` and `boundaries: enforce` with no grandfathered baseline, so a new oversized module, cycle or undeclared dependency fails like it would anywhere else.

- `waypost doctor` must report `PASS` before implementation starts.
- Run `waypost review` and `waypost verify` before reporting completion. Verification includes the zero-token multi-archetype corpus suite, which measures false positives, seeded-fault recall, context word budgets, latency and lock compatibility across differently shaped fixture repositories.
- Sort review findings into `BLOCKER`, `INCOMPLETE` and `DIRECTION_OR_TASTE`. Only a broken contract, check or invariant blocks. A different idea about naming, wording or shape is direction, so rigor never turns into a reason to reject a new approach.

## Keep it universal

Waypost is open source and runs on any machine with any agent harness. Keep shipped code, presets, templates, examples and docs free of private project names, local-machine paths, user-level skill names and assumptions about a single client or vendor. Name a tool only where Waypost can observe it in a repository.

<!-- waypost:begin -->
## Waypost Contract

- In this project only, infer flags from the brief and run `waypost prepare --apply` before a new build, major phase, first UI, tooling change or requested episode. Repeat when the first manifest or test scripts arrive. Use `--ui on` for a planned interface, `--story` for narrative, `--episode slug` for video and `--ci` for new GitHub CI. Run `waypost doctor` before implementation. Skip setup for routine fixes and discussion-only requests.
- Resume with `waypost context --changed`. Before edits, run `waypost skills route --brief PATH...` for relevant skills and past failures. When uncertain, consult current primary sources using public terms, then test the claim locally.
- Use `waypost spec --component ID` and `waypost history` for contracts, changes and possible reuse. Create an original when it better fits the brief.
- Inspect architecture with `waypost graph` and reconcile policy with `waypost sync --apply`.
- After a confirmed review finding, look for the pattern in `waypost outcomes`. Fix the cause and test it. For judgement calls, refine the existing skill or keep a scoped `--remedy-kind review` question. Run `waypost skills --changed` before and after.
- On consequential multi-option forks (architecture, UX, story, strategy), weigh independent perspectives before committing and record rejected options.
- Run `waypost review` before reporting completion; skip when tier is none, otherwise follow its project-adaptive review loop (reproduce findings, fix confirmed issues, re-verify, max 2 passes).
- Run `waypost verify` before reporting completion. Policy lives in `.waypost.yaml` and `.waypost.lock`.
<!-- waypost:end -->
