# Growing With Newer AI Models & Agents

## v0.22.0

A review can catch a problem that tests alone miss. Record a concrete question
with `waypost outcomes add --kind failure --remedy-kind review` and scope it to
the affected paths or components. A matching change now gets at least a focused
review, even with tests. Closing the entry stops the reminder. This advice
changes neither the checks nor the receipt.

`context --changed` now shows the same next repair as the route preview and
review. All three put live review questions first within the three-entry limit.
The managed instructions replace only the previous generated wording.
`outcomes across` now compares only entries explicitly marked
`--portability shared`. Existing entries default to this repository alone.
Upgrade every pinned CLI before recording a `review` remedy. Older readers
skip that entry with a warning and refuse edits to the file.
[The examples](GOVERNANCE.md#keep-a-short-list-of-outcomes) cover both kinds of remedy.

## v0.21.0

To see how a finished shot drifted from its storyboard, animatic or earlier
take, run `waypost video compare reference.png shot.mp4 --frame first --out check.png`.
Each row shows the reference, the candidate and an overlay of their edges: cyan
for the reference, magenta for the candidate, near white where they agree.

It takes two stills, a still and a video, or two videos. Frames are paired by
their own timestamps, so different and varying frame rates line up. Rotation,
transparency and non-square pixels are handled before anything is compared.
Display aspects more than 2% apart fail unless `--allow-aspect-change` asks for
two padded columns with no overlay.

The result is evidence. The status is `compared` or `FAIL`, never `PASS`, and
every report says `alignment NOT judged`. There is no similarity score or
threshold; [Decision 0007](decisions/0007-reference-video-comparison.md) says why.
The colours, edge method and layout may change. Inputs, frame selectors, exit
codes and JSON fields are the stable contract. `waypost video check`, the
schemas and every preset are unchanged.

## v0.20.0

Use `waypost skills route --brief PATH...` before touching a file. Even on a
clean tree the preview shows relevant automatic entries, up to three live
outcomes, omissions and the next repair if a matching guard has gone missing.
Routine exclusions stay out of the short view.

A lookup without assertions now reports `PREVIEW` in text and JSON, still
exiting zero. Scripts that need proof of selection should supply `--expect`,
`--forbid` or `--from`. Those checks keep `PASS` and `FAIL` and do not copy
incident details into CI logs. No new policy field, preset or ledger is needed.
Upgrades refresh the original generated context line inside the managed block
and preserve project wording.

When a retirement names the default story or design brief by its full path
or a matching path glob, `prepare` points to its replacement. It leaves
historical copies alone and avoids recreating a missing retired brief.

## v0.19.0

Three field-tested additions and two deliberate exclusions, weighed in
[Decision 0006](decisions/0006-base-floor-preflight-and-video-evidence.md):

- **`waypost verify --preflight --base REF`** previews the CI base floor
  locally against committed `HEAD` without running project commands, writing
  work state, or issuing a verification receipt. It shares the same preparation
  pipeline as `--mode ci`, reports `clear`, `blocked` or `incomplete`, groups
  the exact base/head command union (flagging modified checks that CI runs
  twice), warns when the base branch is ahead, and names the unrun companion
  gates (`waypost sync --check` and `waypost-ui static --base-ref`).
- **Honest frame counts in `waypost video check`.** Reports separate
  `frame_counts` (`reported`, `timestamps`, `decoded`, `sheet_expected`,
  `sheet_decoded`) and `contact_sheet.requested_frames`. A sampled contact
  sheet whose video stream comes up two or more frames short fails before
  publishing instead of writing a truncated sheet.
- **Declared edit points (`--edit-at SECONDS`).** Repeatable flag with
  `--check-seams` or `--seam-strip` that resolves known splices onto the
  presentation clock, reserves `--seam-strip` rows for every declared edit
  first, and records whether automatic cut detection matched them without
  altering thresholds or suppressing faults.
- **Not built:** passive pre-commission records (kept in project checks or
  shared media skills) and scoped UI token-source approvals (deferred because
  neither an in-PR digest nor a one-time purity check holds across later PRs).

## v0.18.0

To inspect the instant a foot lands or a cut changes, run
`waypost video check clip.mp4 --contact-sheet landing.png --sheet-frames 42-49`.
Each tile shows its zero-based index and time from the first displayed frame.
The [video guide](VIDEO.md) explains how to read the JSON times, including on
variable-rate recordings. An exact range must fit on one sheet of 96 frames.
Existing sampled sheets, presets and locks stay the same.

[Decision 0005](decisions/0005-source-frame-sheets.md) explains what a recording
can establish about timing.

## v0.17.1

[`waypost video check`](VIDEO.md#choose-a-profile) adds five profiles, frame-level
seam and cadence checks, a timestamped strip of cut boundaries, and audio peak
and duration checks. With no flags it still reads metadata only.

## v0.17.0

Waypost now reads the same instruction files everywhere, reports what it could not
check, and holds itself to its own rules.
[Decision 0004](decisions/0004-open-source-universality-and-coverage-honesty.md)
has the reasoning and the options we rejected.

- **Preset 1.7.0.** `consequential-fork-council` is worded for any team and names no
  model or vendor. The `app-ui` escalation rules are consolidated into one, and trust
  paths cover every instruction file. Presets 1.0.0 to 1.6.0 stay byte-immutable.
- **One list of instruction files.** Hidden-text scanning, trust-path escalation,
  `review` and retirements all read root and nested `AGENTS.md`, `CLAUDE.md` and
  `GEMINI.md`, `.github/copilot-instructions.md`,
  `.github/instructions/*.instructions.md` and `.cursor/rules/*.md(c)`, plus
  skills and agents. In a monorepo, always-loaded words count along the deepest
  chain of nested files.
- **`waypost skills new`** previews a canonical skill or agent with valid
  frontmatter (`--apply` writes, registers in `.waypost.yaml`, and refreshes the
  lock).
- **`waypost skills route`** shows which skills and agents Waypost would surface for
  given paths and supports `--expect`, `--forbid`, and `--from` fixtures for CI. It
  tests Waypost's own selection logic, not a simulated prompt router.
- **Outcomes.** An open entry that only plans `remedy_kind: check` no longer silences
  `recurring_outcome`. `sync` adds `outcome_remedy_missing`, `outcome_regressed` and
  `outcome_scope_unmatched`.
- **Honest boundaries.** `waypost-boundaries` warns about source in languages it
  cannot parse instead of passing it with zero violations.
- **Starter workflows.** `prepare` derives which generated CI workflows it
  recognizes instead of keeping a hand-written table, and CI generation handles
  workspaces correctly.
- **`internal/video`.** The video checks moved out of `internal/cli` into their own
  package. `waypost video check` behaves as before.
- **Self-compliance.** Waypost runs `guard_policy: enforce` with no baseline and zero
  guard findings. Oversized Go and TypeScript files were split along responsibility
  seams, and `.waypost.guard-baseline.json` is gone.
- **Corpus suite.** A zero-token multi-archetype corpus measures false positives,
  seeded-fault recall, context word budgets, latency and lock compatibility across
  differently shaped repositories.

After the upgrade, a repository that was silent can see new findings:
- A hidden character in a nested `AGENTS.md`, `GEMINI.md`, Copilot file or Cursor rule now fails.
- Repositories with unowned Java, Kotlin, C++ or other non-parsed source directories will fail `sync --check` until they run `sync --apply`.
- Mixed-language repositories whose boundary rules cover unparsed languages move from `PASS` to `WARN` (`verify` still exits 0).
- Guidance word counts now include nested, Gemini, Copilot and Cursor instruction files, so repositories with configured word ceilings may see higher totals.

Schemas and resolver version 1 are unchanged, so existing locks stay valid.

## v0.16.1

- `review` gives `media_surface` when an `.mp4`, `.mov`, `.webm` or `.m4v` is added
  or changed anywhere it can ship. Films in test, fixture, evidence, design, docs and
  scratch folders do not count, also inside `episodes/`, and neither does removing one. A film under a UI contract still gives
  `picture_surface` too.
- `video check --check-cuts` finds cuts between two dark shots and cuts half a second
  apart. It compares what is in the picture at 24 samples a second, so cut times are
  exact to a frame at 24 fps. Fades of a card are no longer counted as cuts.
- `likely_dissolves_seconds` lists gradual transitions. They never fail a film.
- `--contact-sheet PATH` writes timed frames to one JPEG or PNG. `--sheet-fps` and
  `--sheet-range` look closer.

Which films pass is unchanged, and so are the time of each flip and the declaration
that explains it: brightness is still judged twice a second. Presets,
schemas and resolver version 1 are unchanged, and waypost-ui stays at 0.4.0.

## v0.16.0

Waypost now helps a project remember results, keep its guidance small and decide
what can go. All of it is advice until a project sets a limit. A repository that
declares nothing keeps its lock and its policy digest.
[Decision 0003](decisions/0003-adaptive-learning-anti-bloat-and-cleanup-judgment.md)
has the measurements and the options we rejected.

- `waypost outcomes` keeps an optional list of wins and failures. `context` and
  `review` show up to three that match a change, until a check owns the lesson.
  `outcomes across` compares repositories without changing them.
- `sync` adds `recurring_outcome`, `outcome_review_due`, `outcome_bloat` and
  `guidance_churn`.
- Decision records take `amends` and `guard`. `amended_decision_cited`,
  `decision_amends_missing` and `decision_guard_missing` check them.
- `skills` counts what every session loads apart from the total. `max_always_words`,
  `max_guidance_words` and `max_agent_words` set limits that CI protects.
- `<!-- waypost:crutch … -->` dates a workaround in the page. Policy entries take
  `why_needed` and `drop_when`, and `skills fetch` takes `--drop-when`.
- `ungrounded_prohibition_cluster` counts prohibitions in prose as well as in lists,
  in skills, their pages and agents. `scar_tissue` still covers repeated styling
  literals and short lists, and no longer fires on a page that names its check.
- `review` sorts findings into `BLOCKER`, `INCOMPLETE` and `DIRECTION_OR_TASTE`. It
  names only the agents whose subject the change touches and what to give them.
- Components take a `lifecycle`. `waypost cleanup` reads and answers. It cannot
  delete, tag or write, and `--offline` keeps it off the network.
- The video guide is shorter and names no supplier.

Fixed:

- `skills` reads every Markdown file inside a skill. It missed all folders except
  `references/`. Totals can rise, and hidden text in a page that was never read can
  now block. The same goes for `AGENTS.md` and `CLAUDE.md`, and for `.markdown` pages.
- A link in place of guidance, or guidance past the scan limits, could hide text. It
  now gives `scan_incomplete`, which blocks in `enforce` and `ratchet` and fails CI.
  Replace such a link with the file before upgrading.
- `skills`, `sync` and `outdated` name the preview of `waypost skills retire`, no
  longer the command that deletes.
- In CI a change could raise `max_skill_words`, `max_skills` and the other numbers of a
  blocking `agents_policy`. It fails now, as it does for the new word limits.
- `untested_fixes` recognizes C++, Python and shell checks by their names.

After the upgrade `doctor` and the `agent-governance` check can report `WARN` where
they said `PASS`. waypost-ui stays at 0.4.0. Presets and resolver version 1 are
unchanged.

## v0.15.0

Waypost can now tell agents what a project has replaced, and report text that
brings it back. A repository that declares nothing keeps its lock and its policy
digest. [Decision 0002](decisions/0002-anti-staleness-and-retirement-engine.md)
has the measurements and the options we rejected.

- `retirements` in `.waypost.yaml` lists retired names or paths and what replaced
  them. `context`, `context --changed` and `review` show them to agents, at most
  eight in 2 KiB. Modes are `warn` (the default), `ratchet` and `enforce`.
- `verify` adds the check `waypost-staleness` when a project has a retirement, a
  superseded decision or a conflict between decisions. In CI, a change that
  removes or weakens a blocking retirement fails unless it also fully supersedes
  the decision behind it.
- `dead_guidance_link` names a relative link or `@import` in AGENTS.md, CLAUDE.md,
  GEMINI.md, a skill or an agent that leads nowhere. It is advice in every mode.
- `superseded_decision_cited` names guidance that relies on a superseded decision.
- `decision_supersession_conflict`, `decision_supersedes_missing` and
  `decision_supersession_cycle` compare decision records. They are advice.
- `supersedes` in a decision record takes a list. Before, a list made the record
  unreadable.
- `doctor` and `outdated` report the same findings, and `outdated` lists
  retirements that are due for review.
- `waypost-staleness` is a reserved check ID.
- `prepare` recognizes the CI workflow that 0.14.0 wrote.
- waypost-ui stays at 0.4.0. Presets and resolver version 1 are unchanged. The
  config schema gains two optional fields, and the history and spec schemas a
  `retirement` policy change.

`waypost video check` gains three opt-in checks for the assembled cut.

- `--check-audio-transitions` fails music that jumps, drops or starts at full
  volume. `--audio-file` checks a separate stem or mix.
- `--check-cuts` fails unexplained flips between bright and dark shots.
- `--voice-manifest` measures each narration recording and fails rushed lines,
  crushed pauses and pitch jumps. Pitch is measured in Go, with no Python.
- `--json` is a short form of `--format json`.
- [The video guide](VIDEO.md) covers openings, music transitions, narration and a
  review loop.

## v0.14.0

Four new findings name settings that an agent harness accepts and then ignores,
or text that it rewrites. They are advice in every mode, so no repository that
passed before is blocked. `verify` reports them as `WARN`.

- `claude_dead_deny_rule` names a `Write(path)` or `MultiEdit(path)` deny rule in
  `.claude/settings.json` or `.claude/settings.local.json`. Claude Code checks
  writes against `Edit(path)` and `Read(path)` only. It says whether another rule
  already covers the path or nothing protects it. `Write(*)` does work and is
  left alone.
- `codex_dead_agent_setting` names a `.codex/agents/*.toml` file that sets
  `sandbox_mode`. Codex ignores it there, and the subagent gets the sandbox of
  its parent session.
- `agent_tools_format` asks for `tools: [Read, Grep, Glob]` in place of
  `tools: Read, Grep, Glob`, so one file works in Antigravity and Claude Code.
  Both forms are still read and enforced.
- `skill_arg_placeholder` names `$0` to `$9` in the code of a skill without an
  `argument-hint`. Claude Code replaces them with the arguments of the skill.
- `init` starts in `warn` mode when it finds one of these in a repository without
  skills or agents, as it does for any other finding.
- `prepare` recognizes the CI workflow that 0.13.0 wrote.
- waypost-ui stays at 0.4.0. Presets, schemas and resolver version 1 are unchanged.

## v0.13.0

- `waypost ui probe` finds blurry pictures. It opens each route on a large laptop,
  a monitor and a phone, scrolls it, and reports each image, film, canvas and CSS
  background with fewer pixels than the screen needs, once, at its worst screen.
  It says whether the file is too small or `sizes` made the browser pick a small
  one, and lists what it could not measure or reach. Pictures that need a click or
  a hover, iframes, `::before` and `::after` backgrounds and pictures inside an SVG
  are not covered. `--only sharpness` runs just this. A route with few pictures
  takes about ten seconds, a long page with moving scenes up to a minute.
- `probe.sharpness` in the UI contract says what the product needs: screens, page
  zoom, pictures people enlarge, limits and exceptions. A contract without it gets
  the defaults. The findings are warnings unless `rules` makes them errors, and
  the CI policy floor reports a change that asks for less.
- `review` adds the reason `picture_surface` when a change touches a picture, a
  film or the code that decides which file is shown, and names that command. It
  says nothing for documents, design files, or a page whose pictures stayed the
  same. In a monorepo each app answers to its own UI contract. A project without
  one is unaffected.
- `waypost ui probe` uses the bundled waypost-ui when the installed one is older
  than 0.4.0. If the bundle cannot be installed, it says that pictures were not
  measured, and `--only` and `--screens` fail. `WAYPOST_UI_SPEC` still decides.
- Older releases of waypost-ui read past `probe.sharpness`. When a contract, or
  the one on the base branch, mentions it, `verify` no longer accepts them: a local
  run takes the bundled tool, and CI fails until it installs 0.4.0. `waypost ui
  static` does the same.
- waypost-ui is 0.4.0. Presets, schemas and resolver version 1 are unchanged.

## v0.12.0

- `pinned_model` blocks a repository skill or agent whose frontmatter sets
  `model` to anything except `inherit`. A pin goes stale with the next model
  release, so describe the job and let routing choose. `skills vet` and
  `skills fetch` apply it too. A ratchet baseline can record an existing pin,
  but not a move to another model.
- Skills may now say `model: inherit`. Before, any `model` field in a skill was
  reported as `unknown_frontmatter`.
- Preset 1.6.0 rewords `consequential-fork-council`: use the latest frontier
  models across families and never lock a skill, subagent or council seat to an
  older version. Presets 1.0.0 to 1.5.0, schemas and resolver version 1 are
  unchanged.
- Without `--base`, `review`, `context`, `graph` and local `verify` compare a
  work branch with the shared branch it left most recently: `main`, `master`,
  `dev`, `develop` or a remote's default branch, on any remote. Before, a pushed
  branch was compared with its own remote copy, so finished work looked
  unchanged and `review` said that none was needed. An upstream still counts on
  a shared branch, or when it is a shared or a local branch.
- `review` says when nothing changed since the base, and no longer calls that
  "no review needed". CI is unaffected, because it names its base.

## v0.11.0

- `waypost review [--base REF]` says how much independent review a change
  deserves. It runs offline, ignores local overrides and writes nothing.
  - `none` prints one line. A tested change in one component stays there.
  - `focused` covers untested components, impact on other components, UI, video
    and story work, and a diff that could not be fully attributed.
  - `deep` covers trust paths, policy and contract changes, new guard findings
    and unmapped files that already escalate verification.
- Above `none` it lists the matching invariants, scoped decisions, skills and
  agents of the project, and a loop of at most 2 passes. It leaves out skills
  and agents with hidden text, a digest mismatch or an expired review date.
- Rules from the project come before preset rules. A rule whose proof tests
  belong to other components is left out.
- `context --changed` adds `review_tier`. Under size pressure it now shortens
  review reasons and keeps each trigger. Before, it dropped them all.
- A passing local `verify` in text form ends with one line when a review is
  advised. Exit codes, JSON, receipts and Markdown files are unchanged.
- `waypost skills` counts the words an agent reads and advises on long skills
  and references, pages nothing links to and repeated sentences.
  `--changed [--base REF]` compares guidance with the base, and `review` says
  when it grew. `agents_policy.max_skill_words` sets an optional hard limit.
- The `smallest-durable-remedy` rule and the managed `AGENTS.md` line now give
  the order for a repeated mistake: a check first, then the line that allowed it.
- Preset 1.5.0 adds the `adaptive-review-loop` invariant. `prepare --apply` and
  `upgrade --apply` add one line to a managed `AGENTS.md` block and keep custom
  lines. Presets 1.0.0 to 1.4.0, schemas and resolver version 1 are unchanged.

## v0.10.0

Verification fixes:

- A second edit to a file that was already modified now makes a recorded result
  stale when the policy lives in a subdirectory. The same holds for edits inside
  a submodule or a submodule inside it. Both could stay `fresh` before.
- A recorded result also turns stale after a Waypost update, when a crutch
  expires and while an interrupted policy write waits for recovery.
- `verify` fails after an interrupted policy write, as `doctor` already did.
- An expired rule or external skill now blocks `verify` in `enforce` and
  `ratchet`, as documented.
- `doctor` finds a relative `requires_bin` from the check's `workdir` and fails
  when that directory is missing.
- `outdated` judges a floating preset by its locked version. It reports a lock
  that is malformed or does not pin the preset.
- The graph follows imports between npm, pnpm, yarn and bun workspace packages.
  It respects `exports` and declared npm aliases. Boundary rules now apply to
  these imports, so a monorepo can see violations that were there before. Record them with `waypost graph --update-baseline` if needed.

New checks:

- The guard reports missing row level security in Supabase migrations and
  secrets in public environment variables. Both follow the policy mode and can
  enter a ratchet baseline. The first replays migrations in order, so it notices
  a table that a later migration creates, renames or leaves unprotected. It
  leaves out what a transaction rolls back, and reads a condition in a `DO` block
  as true. Dynamic SQL that it cannot follow gives the advisory `unclear_rls`
  instead of a block.
- Security rules now read the expressions inside template literals and recover
  after an apostrophe in markup or a comment. An existing unsafe sink or
  interpolated query can appear for the first time. Record it with
  `waypost guard baseline --write`, or mark the line `waypost-security:allow`.
  That comment covers its own line, or the next line when it stands alone.
- The advisory `auth_fails_open` names an access check that returns early when
  its expected token is not set. `data_import_limit` blocks a relative import
  of a JSON file above 10 MiB as code and can enter a ratchet baseline. Above
  2 MiB, and through an alias, it is an advisory.
- Advisories name foreign keys without an index, components whose fixes keep
  landing without a test, and Vercel projects that build when nothing changed.
- Advisory asset findings cover large binaries outside Git LFS, tracked engine
  output and missing Unity `.meta` files. Binary game, 3D, audio bank and font
  files no longer produce scan warnings.
- `missing_mirror` lists skills and agents that Claude Code cannot load because
  `.claude` has no link to them. `waypost skills mirror --apply` creates the links.
- `hidden_text` covers skills, references and agents. `doctor` warns about shared
  permissions that allow any code.
- Starter checks and CI use `uv` when a project has `uv.lock`.

Presets stay at 1.4.0. Existing locks, schemas and resolver version 1 are
unchanged. Unmodified 0.9.0 starter workflows remain recognized, except in uv
projects, where the old workflow is kept as a custom file.

## v0.9.0

- `waypost decisions` lists optional project decision records from
  `docs/decisions/*.md`, `adr/*.md` and `design/decisions.md`. `context` includes
  active records. `context --changed` selects those that match the changed paths
  or components, then project-wide ones.
- A record without a status is never treated as accepted. Malformed files are
  reported as coverage gaps. Waypost does not create or edit records.
- Repositories without records see the same context output as in 0.8.0, apart
  from the reported CLI version.
- Presets stay at 1.4.0. Existing locks, schemas and resolver version 1 are
  unchanged. Unmodified 0.8.0 starter workflows remain recognized.

## v0.8.0

- `waypost skills retire ID` previews the removal of a skill's files, Claude
  mirror and registration. `--apply` publishes it with a refreshed lock in one
  recoverable transaction. Use `--agent` for an agent. Links are never followed.
- Stack checks recognize HyperFrames packages and video projects, including
  editor timelines and pages in `episodes/`. Video, audio and generation skills
  get a compatibility note elsewhere. A HyperFrames film needs no UI checks,
  while an app, player or UI contract still does.
- `waypost outdated` lists crutches due for review within 14 days and skills or
  agents whose `superseded_by` replacement is active.
- Policy edits keep comments at the top and bottom of `.waypost.yaml`.
- Presets stay at 1.4.0. Existing locks, schemas and resolver version 1 are
  unchanged. Unmodified 0.7.0 starter workflows remain recognized.

## v0.7.0

- Preset 1.4.0 adds the `consequential-fork-council` invariant. Before a
  hard-to-reverse choice that no single test settles, weigh independent
  perspectives, then record the choice, the rejected options and what would
  reopen it. The rule names no model or vendor and adds no command.
- `waypost prepare --apply` and `waypost upgrade --apply` add one matching line
  to an existing Waypost block in `AGENTS.md`. Custom lines stay in place and
  repeated runs change nothing. The upgrade preview reports the pending
  refresh. Files that are absent, linked or have no Waypost markers are left alone.
- Presets 1.0.0 to 1.3.0, existing locks, and schema and resolver version 1
  are unchanged. Unmodified 0.6.3 starter workflows remain recognized.

## v0.6.3

Release builds stage all five binaries outside the checkout. Each binary
must report the tagged commit and a clean source tree before publication.
In 0.6.2 the first output made Go mark later builds as modified. The source
and the checksums were correct. This patch keeps UI 0.3.1 and recognizes
unchanged 0.6.2 starter workflows when a project later needs new checks.

## v0.6.2

- Preparing before the first manifest now works across later changes. A
  generated starter can add missing project checks and refresh matching CI.
  The v1 receipt gains an optional `summary.project_checks` count. Existing
  v1 locks and builtin presets keep their digests.
- Project guidance covers new episodes, first scripts and agents that load
  separate instruction files. A renderer gets advice without an empty script.
  A film package cannot exempt an adjacent web package from UI checks.
- Bundled UI 0.3.1 works through linked cache directories. Help and version
  load only the command parser. The design linter now understands top-level
  `motion`. A locked dependency update fixes the bundled install's audit.
- The repository guard skips common binary footage, sound and camera originals.
  See [the video guide](VIDEO.md) for scan limits.

## v0.6.1

Changed context, preparation and scoped specs suggest existing project sources
from the existing component map. These hints never run commands or
affect verification. The UI bundle, policy, presets and lock format are unchanged.

## v0.6.0

`prepare` brings phase planning, tool and governance inventory, UX and optional storytelling
to one command. `waypost ui` runs the optional UI tools. Verification catches new unwired UI.
The binary embeds locked UI sources from this repository. Story and video planning can run independently of UI. Existing v1 locks and 1.3.0 presets remain supported.

## v0.5.0

Preset 1.3.0 adds preflight guidance. New commands include `doctor`, `skills vet`
and `skills fetch`. UI discovery now covers greenfield, HTML and mixed native
projects. Schema and resolver versions stay at 1. The optional skill `sha256`
is omitted when unset, preserving older locks and all prior preset bytes.

## v0.4.0

Preset 1.2.0 adds the `app-ui` preset and guidance for durable checks, skill consolidation, and crutch pruning. Agents and skills can be governed by an opt-in v1 policy. Warn mode helps with adoption, ratchet mode permits a committed and shrinking inventory of findings, and enforce mode requires live compliance. CI uses the target branch policy and allowances. Structured check reports add bounded diagnostics to v1 receipts.

Existing v1 configurations and frozen locks keep their digests when the new fields are absent. Builtin presets at 1.0.0 and 1.1.0 remain embedded at their original hashes. See [Repository agent governance](GOVERNANCE.md).


Agent harnesses rot when temporary model workarounds accumulate forever as permanent ceremony. Waypost is built to **shrink and evolve** as models improve.

## `invariant` vs `crutch` Rules

Every rule and skill in `.waypost.yaml` is tagged with `kind`:

- **`invariant`**: Permanent engineering truth that stays valuable regardless of model capability (e.g., *"never claim completion without a fresh receipt matching the current tree"*, *"edits to trust paths escalate to full verification"*).
- **`crutch`**: Guidance compensating for a current model limitation (e.g., *"run `waypost context --changed` before broad greps"*), paired with an optional `review_after` date.

## Evidence-Based Crutch Pruning

Waypost avoids brittle automated "benchmark probe farms." Instead, crutches are pruned through normal reviewed preset releases:

1. Pick 3–5 real representative tasks from the repository's history.
2. Run a small before/after trial with the crutch removed on current frontier agents.
3. If failure rate and token waste stay flat or improve, remove the crutch in the next preset release (`v1.x`) and roll it out cleanly via `waypost upgrade --dry-run` / `--apply`.

## Universal Agent Compatibility Matrix

Waypost targets open, durable discovery conventions rather than locking into a single IDE or model vendor:

| Agent / Client | Entrypoint | How It Uses Waypost |
| --- | --- | --- |
| Claude Code | `AGENTS.md` / `CLAUDE.md` pointer | Runs `waypost context --changed` & `waypost verify` via shell |
| OpenAI Codex | `AGENTS.md`, `.agents/skills/` | Reads bounded context & attaches `receipt.v1.json` |
| Gemini / Antigravity | `AGENTS.md`, `GEMINI.md`, skills | Consumes `--format json` context & receipt outputs |
| GitHub Copilot | `AGENTS.md`, `.github/copilot-instructions.md` | Runs the CLI from its agent mode; instructions are scanned for hidden text |
| Cursor | `AGENTS.md`, `.cursor/rules/` | Runs the CLI from its terminal; rules are scanned for hidden text |
| OpenCode / Pi / Future Agents | `AGENTS.md` + standard CLI | Zero vendor plugins required; standard CLI + JSON schemas |

Because the contract is plain YAML, JSON Schema, and a static CLI binary, **future agents that do not exist yet** can immediately read `AGENTS.md`, run `waypost context --format json`, and verify via `waypost verify --format json`.
