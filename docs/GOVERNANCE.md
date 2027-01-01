# Repository agent governance

Run `waypost skills --changed` before and after changing a repository skill or agent. Waypost reads definitions and manifests statically. Use `waypost skills --ref REF --offline` to audit a committed tree, or `--format json` for automation.

## Escalate recurring problems in five steps

1. On the first occurrence, fix the problem at the source and add a regression test at the nearest behavioral seam.
2. On recurrence, look for a deterministic guard. Use a type, test, required check, enabled boundary rule, or UI contract check.
3. When only judgement can catch it, find the line in the existing skill that allowed the mistake and correct that line. Replace it rather than adding a second one, then run the case that failed again. Consolidate overlapping skills. Create a small skill for a distinct workflow that still needs procedural guidance. Put detail in `references/`.
4. Choose a repository agent when the task needs context isolation or a restricted tool set. An independent critic or a large read-only inventory scan can benefit from isolation. Register a read-only agent with an explicit allowlist drawn from `Read`, `Grep`, and `Glob`.
5. Date every crutch, and say in `drop_when` what would let it go. Try removing it across 3–5 representative tasks. Compare failures and token use, then prune it when results hold or a deterministic guard covers it.

## Register the definition and set its trigger

Put a skill at `.agents/skills/<id>/SKILL.md` and register it in `skills` with `source: repo`. Put an agent at `.agents/agents/<id>.md` and register it in `agents` with `purpose: context-isolation` or `purpose: tool-restriction`. Both need a matching lowercase hyphenated `name` and a description in YAML frontmatter, a Markdown body, and a policy `kind` of `invariant` or `crutch`. Claude can use a relative symlink to the corresponding canonical root or entry.

```yaml
agents_policy:
  mode: enforce
skills:
  - id: contract-review
    source: repo
    kind: crutch
    review_after: "2027-06-01"
    drop_when: The generator writes the contract version itself.
    trigger: auto
    paths: ["contracts/**"]
agents:
  - id: schema-inventory
    kind: invariant
    purpose: tool-restriction
    read_only: true
    trigger: on-demand
```

Start with `on-demand`. An `auto` description needs explicit **Use when** and **Skip when** clauses with at least two distinct significant words each. Give it paths or components to qualify for changed context. Waypost flags identical or highly overlapping positive clauses for entries that can match the same work. `waypost context --changed` surfaces applicable definitions within the shared entry and output limits. It also reports issues that make a definition ineligible.

The defaults allow eight skills, four agents, four automatic entries in total, and 320 description characters. Skills have a 160-line default cap with an advisory above 120 lines. Agents have a 120-line cap.

Leave `model` out of the frontmatter, or set it to `inherit`. Any other value is a blocking `pinned_model` finding, because a named model goes stale when a newer one ships. Describe what the job needs and let routing pick the latest model.

## Start a skill and test where it fires

`waypost skills new ID` previews a canonical skill at `.agents/skills/ID/SKILL.md` with valid frontmatter and a short scaffold, along with its `.waypost.yaml` registration. Add `--apply` to write the file, register it, and refresh `.waypost.lock` in one transaction (`--agent` creates `.agents/agents/ID.md`, `--claude-mirror` adds the relative `.claude/` symlink, and `--kind crutch --review-after YYYY-MM-DD` registers a dated workaround). It starts `on-demand`, so nothing loads it automatically until you add `--trigger auto` with `--paths` or `--components` and explicit `Use when` / `Skip when` bounds.

Before editing, run `waypost skills route --brief src/api/cache.ts`. This works on
a clean tree and on planned paths. Read the selected definitions, up to three
matching live outcomes, any omission count and the first relevant repair. A
closed entry only matters here if a guard needs attention. Warnings about
unreadable history are advisory. History supplies evidence and cannot run
commands or change the route. Omit `--brief` for the full rejection list.
The short view keeps blocked and over-budget entries visible.

With no assertions a lookup returns `PREVIEW` and exits zero, even if no skill
matches. To verify the intended route, use `--expect ID`, `--forbid ID` or
`--from fixture.yaml` with `name`, `paths`, `expect` and `forbid` per case.
Assertions report `PASS` or `FAIL`, exit 1 on a mismatch and leave incident text
out of CI. Include a nearby path that should stay quiet. These cases exercise
Waypost's selection rules. Evaluate the agent's actual work separately.

When a choice is unfamiliar or disputed, check the local owner and current
primary sources. Use generic public queries, keep private material local and
test one representative failure before adopting a tool. Keep the durable test
or a short decision with its source and a condition for revisiting it.

## Keep the reading short

A line can hold a whole page, so `waypost skills` also counts words. It separates what every session loads (instruction files and descriptions) from what a skill loads when used and what an agent opens on demand. Every Markdown file inside a skill counts, in any folder. In a monorepo, nested `AGENTS.md`, `CLAUDE.md` and `GEMINI.md` files count along the deepest chain a session can load at once, not all added together. These findings are advice and never block:

- `reading_size` names a skill above 2,000 words or a reference above 2,500.
- `unlinked_reference` names a page that no skill, agent or `AGENTS.md` mentions. A path is resolved from the page that holds it and then from its skill, so `references/audit.md` in one skill never stands for the file of another.
- `repeated_text` names a sentence of 18 or more words that is in several pages.
- `reading_budget` names more than 2,000 words that every session loads, more than
  20,000 words of guidance in all, or an agent above 1,200 words.
- `ungrounded_prohibition_cluster` names a page with eight or more prohibitions that
  names no check, test, decision or dated crutch. Say what to do instead, or let a
  check own the rule.
- `net_guidance_growth` names a change that adds more than 250 words and removes none.

Each kind lists 10 findings and counts the rest.

Set `agents_policy.max_skill_words` for a hard limit. It also applies to `skills vet` and `skills fetch`. `waypost skills --changed` shows how many words a change adds against the base, both in all and in what every session loads, so moving a page into AGENTS.md is visible. `waypost review` repeats it. When a page is too large to read on either side, both say that growth is unknown.

Three more limits are optional:

```yaml
agents_policy:
  mode: ratchet
  max_always_words: 1800    # AGENTS.md, CLAUDE.md and every description
  max_guidance_words: 15000 # everything, with descriptions counted once
  max_agent_words: 1000     # each agent file
```

They follow `mode`, and a ratchet records today's size so it can only shrink. The
first entry under a new limit can hold at most the words that the base had, so one
change cannot add text and record it as old debt. A first baseline, also under
`--allow-bootstrap`, fails when it lists a finding or a size that is not there. In CI a change that
raises or removes a limit of a blocking base policy fails. That covers every number
in `agents_policy`, and removing one that has a default counts as going back to it. Cut first, then set the limit just above the result.

A scan that could not read everything reports `scan_incomplete`. That blocks in
`enforce` and `ratchet`, fails CI in every mode, needs no limit and cannot be
recorded as debt. The causes are a link in place of `.agents/skills`,
`.agents/agents`, a definition or anything inside a skill, an `AGENTS.md` or
`CLAUDE.md` that is a link or larger than 512 KiB, and more than 4,096 skill pages.
Only a link between `AGENTS.md` and `CLAUDE.md` is fine. One page outside
`references/` that is too large by itself fails only where a word limit is set.
Pages may end in `.md` or `.markdown`. Another casing, such as `agents.md`, is read
and reported, because many disks open it as `AGENTS.md`.

### Date a workaround where it stands

Put a marker above text that should not stay for good:

```md
<!-- waypost:crutch id=retry-upload review_after=2027-03-01 drop_when="the client retries by itself" -->
```

After that date `skills`, `sync` and `outdated` report `expired_inline_crutch`. A
marker that cannot be read is `invalid_inline_crutch`. A crutch in `.waypost.yaml`
without `drop_when` is `crutch_missing_exit`. Rules, skills and agents take
`why_needed` and `drop_when`, up to 240 characters each. All of this is advice, but
a declared crutch past its date still blocks as before.

## Review a third-party skill

`waypost skills vet PATH` reads a directory or Markdown file. It also accepts
`github:owner/repo/path/SKILL.md@<40-hex-commit>`. Use `--offline` with local
files. The verdict includes a SHA-256 digest, frontmatter and size checks,
trigger collisions, and warnings about scripts, repeated prohibitions, styling
literals and stack mismatches. It writes nothing.

`waypost skills fetch REF` vets a pinned GitHub skill before installing it under
`.agents/skills/<id>/`. Use `--id` to rename the skill and its frontmatter,
`--claude-mirror` for a relative symlink, and `--register` to record the version
and installed `SKILL.md` digest in policy and refresh the lock. Registration defaults
to an on-demand invariant. Give a crutch `--kind crutch --review-after YYYY-MM-DD`.
Use `--trigger auto` only with explicit trigger bounds and add scope in policy.
`--force` accepts blocking vet findings or an existing skill while preserving
the failure verdict. File and network limits always apply. Preview with
`--apply=false`.

## Make skills visible to Claude Code

Claude Code reads `.claude/skills` and `.claude/agents`. It never reads
`.agents/`, so a skill that exists only there is invisible to it. In a
repository with a `CLAUDE.md` or `.claude` directory, `missing_mirror` lists
those definitions as an advisory. `waypost skills mirror` previews the missing
relative links and `--apply` creates them. Existing files stay in place.

## Hidden text and shared permissions

`hidden_text` reports bidirectional embeddings, overrides and isolates,
zero-width spaces, NUL bytes and Unicode tag characters in every instruction file
an agent can load: root and nested `AGENTS.md`, `CLAUDE.md` and `GEMINI.md`,
`.github/copilot-instructions.md`, `.github/instructions/*.instructions.md`,
`.cursor/rules/*.md` and `*.mdc`, every agent and
every Markdown page inside a skill. Scanning, trust-path escalation, `review` and
retirements all read this same list. An agent reads these characters and a reviewer
cannot see them. Emoji, joiners and the direction marks of Arabic
and Hebrew text are allowed. The finding cannot enter a baseline.

`waypost doctor` warns when a tracked `.claude/settings.json` lets an agent run
any code without asking, for example with `Bash(npm *)`. Name the scripts instead.

## Settings that an agent ignores

Four findings are advice and never block, in any mode:

- `claude_dead_deny_rule`: Claude Code matches file writes against `Edit(path)`
  and `Read(path)`, never `Write(path)` or `MultiEdit(path)`. Deny
  `Edit(./secrets/**)` instead.
- `codex_dead_agent_setting`: Codex ignores `sandbox_mode` in
  `.codex/agents/*.toml`. Start the parent session with the sandbox you need.
- `agent_tools_format`: write `tools` as a YAML list, such as
  `tools: [Read, Grep, Glob]`. Every harness that reads agent frontmatter as YAML
  then gets a list, while a comma-separated string is read differently from one
  harness to the next.
- `skill_arg_placeholder`: Claude Code replaces `$0` to `$9` in a skill with its
  arguments, so `awk '{print $1}'` can change. Write `\$1`, reword it, or declare
  `argument-hint` when the skill does take arguments.

An ignored `settings.local.json` is checked only where Git can see it, so CI
reports the shared file alone.

## Keep guidance current

An agent follows old guidance as faithfully as new guidance. These findings name
text that no longer holds. Only a retirement in `ratchet` or `enforce` mode can
fail `verify`. The rest is advice.

| Code | Meaning |
| --- | --- |
| `retired_reference` | A file mentions a retired name without its replacement. |
| `retired_path` | A file exists that matches a retired path. |
| `dead_guidance_link` | A relative link or `@import` in guidance leads nowhere. |
| `superseded_decision_cited` | Guidance relies on a decision that was superseded. |
| `decision_supersession_conflict` | A record in force supersedes one that is still plainly accepted. |
| `decision_supersedes_missing` | A record supersedes one that does not exist. |
| `decision_supersession_cycle` | Records supersede each other. |
| `amended_decision_cited` | Guidance cites a decision that a newer one amends, without naming the newer one. |
| `decision_amends_missing` | A record amends one that does not exist. |
| `decision_guard_missing` | A record names a guard that is neither in the policy nor a file. |
| `retirement_review_due` | The `review_after` date of a retirement has passed. |
| `retirement_decision_missing` | A retirement names a decision that does not exist. |
| `retirement_scan_skipped` | A file is over a limit or could not be read. It fails `verify` when a blocking retirement had to search it. |

A retirement has these fields:

- `id`, `retired` (up to 160 characters) and `match` are required. `replaced_by` (up
  to 240) says what to use instead. It cannot contain one of the literals, because
  that text would excuse itself.
- `match.literals` are whole words of at least four characters. Line breaks do not
  matter, and case matters only with `case_sensitive`, which covers `replaced_by`
  too. They are not regular expressions.
- `match.paths` are globs of files that should be gone. They apply to the whole
  repository, including lockfiles, whatever `scopes` says.
- `scopes` are globs of files to search for literals. The default is the guidance
  files: every instruction file listed under [hidden text](#hidden-text-and-shared-permissions),
  plus skills and agents. `allow` exempts files from both.
- `decision` is the ID or path of the record behind the change.

Some text is never searched for literals: decision records, changelogs, `archive/`
directories, Waypost's own files, lockfiles, migrations, generated and vendored
code, and binary or media files.

Blocking entries are searched first, in files up to 16 MiB and 64 MiB of text in
all. Entries in `warn` mode then have 64 MiB of their own, in files up to 1 MiB. A
ratchet accepts a file that it cannot search if the change leaves it alone. A
blocking entry also searches Markdown with a generated-file header, and fails on
Markdown that holds a NUL byte.

A paragraph is a block between blank lines. In Markdown each list item, table row
and heading counts on its own, so a replacement named in one item does not excuse
the next. A `<!-- waypost:retired id -->` comment on its own line covers the
paragraph or item below it, never the text above.

In CI the retirements of the base branch apply too. A change that removes a
blocking entry, lowers its mode, drops a literal or path, narrows its scopes,
widens `allow`, or adds or widens `replaced_by` fails.

To end a retirement, supersede the decision it names in the same change. The
record must have been in force before, its status must say `superseded` or
`superseded by ID` without limits such as "for layout only", and a record in force
must replace it. An entry without a `decision`, or with one that was superseded
earlier, needs a first change that names a decision in force. `disable_retirements: [id]` drops an entry inherited from a preset, and
the same rule applies to it.

A decision record can say what it changes and what enforces it:

```yaml
amends: ["0001"]
guard: [api-contract, tests/contract_test.go]
```

`amends` leaves the older decision in force. `context`, `review` and `history` show
it as `0001 (amended by 0023)`. `guard` takes the ID of a check, rule or retirement,
or the path of a test, from the root or as a link from the record. An ID counts only
while the policy has that check turned on. The first 32 guards of a record are
looked up.

## Let the repository teach the policy

`waypost sync` names a component when at least 8 fixes in 30 days changed no
test (`untested_fixes`). Find the shared cause, then prevent it with a type, a
test or a check. Add a skill only when the decision takes judgement. The advice
goes away once fixes arrive with tests. Waypost never writes the rule itself.
`guidance_churn` names a guidance file that changed in at least 5 commits in 30
days while none of them touched a test, a check or the policy.

### Keep a short list of outcomes

`docs/decisions/outcomes.yaml` (or `design/outcomes.yaml`) records what worked and
what failed. It is optional. Review never writes to it. After reproducing a
defect, search `waypost outcomes list` for the same cause. Count a new escape
once under the same pattern, even if several reviewers found it. Exclude guesses,
matters of taste, personal data and credentials.

Fix the cause first. Keep the smallest test that rejects the failure and accepts
a close valid case. If that solves it, skip the reminder. When an existing entry
has a proven guard, use its ID and name the guard.

```sh
waypost outcomes close stale-cache-2 --status mechanized --remedy-ref tests/cache.test.ts
```

When a necessary tradeoff still needs judgement, replace the relevant line in
the existing skill or agent. Run `waypost skills --changed` before and after.
To bring a question back at review time, record it on the narrowest relevant
paths, globs or component IDs. Link the skill if it exists.

```sh
waypost outcomes add --kind failure --pattern empty-reply --scope "src/search/**" \
  --status active --remedy-kind review --remedy-ref skill:search-copy \
  --summary "Can readers tell zero results from a delayed reply?" --review-after 2027-06-01
waypost skills route --brief src/search/results.ts
waypost skills route --brief src/account/profile.ts
waypost context --changed
waypost review
```

The first preview should show the question and the second should leave it out.
On a matching diff, an open or active `review` remedy requests at least a focused
review (`review_outcome`), even for tested code. It never selects a verification
check or runs the text. All three briefs show up to three matching live entries,
review questions first, and the first relevant repair. If entries were omitted,
use `waypost outcomes list --open`. A review date asks you to revisit the question.
The question itself counts as no new incident. If the same defect escapes
again, log the new failure under the same pattern with its own ID.
Close it as `retired` when it no longer applies, or as `mechanized` with the new
guard reference once you have proved it. A file's presence alone proves nothing.

- Other remedies are `check`, `boundary`, `retirement`, `skill_edit`, `crutch`,
  `trial` and `none`. Closed statuses are `mechanized`, `graduated` and `retired`.
- Entries default to `--portability repo`. Only choose `--portability shared` for
  evidence another project can use. `waypost outcomes across ../shop ../admin`
  compares those entries without changing either repository. Two repositories
  invite a comparison. Three with a named mechanical remedy somewhere invite
  a test of that guard. Check that the causes and exceptions agree before
  sharing anything. Nothing automatically promotes a lesson.
- Closing as `mechanized` with a `--remedy-ref` also sets `remedy_kind: check`,
  unless it already names a machine or you give `--remedy-kind`. `add` and `close`
  refuse a file with YAML aliases or merge keys.

`sync` gives advice:

| Code | Meaning |
| --- | --- |
| `recurring_outcome` | Two failures share a pattern and no machine holds the remedy yet. An open entry that only plans `remedy_kind: check` does not silence it. |
| `outcome_remedy_missing` | A `mechanized` or `active` entry's `remedy_ref` names a check, rule, boundary, retirement, skill, agent or file that is missing or disabled (prose, URLs, issue numbers and commit hashes are left alone). |
| `outcome_regressed` | A failure came back after its pattern was closed as `mechanized`. |
| `outcome_scope_unmatched` | An entry's `scope` matches no component and no file. |
| `outcome_review_due` | The entry's `review_after` date has passed. |
| `outcome_bloat` | More than 30 entries are open. |
| `outcomes_unreadable` | The file could not be read. |

`outdated` lists entries that are due and those
marked `portability: shared`. The file is evidence. Waypost never runs or enforces
what it says, and a damaged one blocks nothing.

`waypost doctor` names Vercel projects that build after every push
(`deploy_builds`). An `ignoreCommand` that exits 0 when no file of the app
changed avoids the cost.

## Prune and ratchet

`warn` provides diagnostics during adoption. `enforce` treats violations as blocking. `ratchet` permits recorded findings while rejecting new or larger violations. Start a ratchet with `waypost init --agents-policy ratchet` or set the mode and run `waypost skills baseline --write`. Commit `.waypost.agents-baseline.json` with policy. CI checks allowances against the target branch baseline. As debt decreases, rerun the write command to tighten or remove entries. `waypost sync` highlights opportunities to shrink the baseline or promote to enforce.

A crutch expires on the UTC day after `review_after` and blocks both `ratchet` and `enforce`, including when legacy debt is grandfathered. A `superseded_by` entry identifies a replacement as `check:<id>` or `boundary:<id>`. Remove redundant definitions and their registrations together with `waypost skills retire ID`.

Retirement previews by default. `--apply` removes every file under `.agents/skills/ID/`, the Claude mirror and the policy entry, then refreshes the lock. Use `--agent` for `.agents/agents/ID.md`. It stops without changes on an invalid lock, an anchored or inherited entry, a symlink in the canonical path or a mirror that leaves the repository. A mirror that is a real directory stays in place with a warning.

## Sort what a review finds

`waypost review` prints the same three groups whenever a review is needed, in text
and in JSON:

| Group | Use it for | Effect |
| --- | --- | --- |
| `BLOCKER` | A broken contract, check or invariant, with a place or time and a way to reproduce it | Fix it or record an exception |
| `INCOMPLETE` | Missing evidence, playback or a device | Name it and do not approve |
| `DIRECTION_OR_TASTE` | The creator's direction, or another look that would also be good | Advice only |

To change a direction, reopen its decision. `review` names a repository agent only
when the changed paths, components or subject match it, and says what to give it.
With tier `none` it names no reviewer.

## Clean up without guessing

Say that a component is no longer developed:

```yaml
components:
  - id: web-game
    root: apps/web-game
    lifecycle:
      stage: archive            # active, migration_evidence, archive or deprecated
      archive_tag: archive/web-game
      review_after: "2027-06-01"
      keep_reason: Shows how the first save format worked.
      delete_when: The last old save has been imported.
      decision: "0015"
```

`context` marks it `[LEGACY: archive]`. `graph` gives the advice
`legacy_inbound_creep` when an active component depends on an archived or deprecated
one. After the date `sync` and `outdated` give `legacy_review_due`.

`waypost cleanup` then says what could go. Narrow it with `--id COMPONENT`,
`--path FILE_OR_FOLDER` or `--local-dir FOLDER` for a cache outside Git. It has no
`--apply`, and it never deletes, tags or writes. The first row that fits decides:

| Answer | When |
| --- | --- |
| `keep_as_evidence` | It holds decision records or policy, active code imports it, a rule has no other `verified_by` test left, its review date is still ahead, or it is migration evidence with a reason. |
| `ask_owner` | Anything speaks against another: only tests or old components use it, a component, check, pin or boundary names it, a script or workflow runs on it, even one that is not committed yet, removing it with the other candidates would drop the last test of a rule, `delete_when` or `keep_reason` is set, work is not committed, the import graph cannot see its language, or it is a local folder. |
| `safe_to_prune` | It is archived or deprecated, nothing uses it, the date has passed and `archive_tag` holds every tracked file unchanged. Also a retirement or crutch past its date that nothing needs. A blocking retirement has to end its decision first, as above. |
| `archive_to_tag` | The same, but the tag is missing or older than the files. The `git tag` command comes first. |

The report prints commands for a person to run and at most five questions. A name
with an invisible character gets a sentence instead of a command. Work that is not
committed, staged or not, holds back every command. For a skill that covers each file
`skills retire` would delete, and the command shown is its preview. The report says whether the
tags are on the remote. It asks once for all of them, waits eight seconds at most
and uses no stored password or program from the Git configuration. `--offline` leaves that out and reports `unknown`.
Paths must be relative and stay inside the repository, links are
never followed, and a folder that was not read whole is reported as "at least" its counted size and
never as something to delete.
Imports are read for TypeScript, JavaScript, Go, Python and Rust. C++, engine
assets, dynamic loading and users outside the repository are listed as gaps.

## UI checks and structured reports

`waypost init --ui auto` recognizes UI contracts, root `index.html`, Next.js, Expo,
React Native, React with React DOM, Vite with a UI framework, Three.js, Phaser,
PixiJS and Babylon.js. Native projects keep their native policy alongside UI
checks. Use `--ui on` before adding a manifest. `--ui off` persists
`disable_checks: [ui-static]`.

`sync --apply` can wire an existing contract or `waypost:ui` package script.
Without either, `ui_unwired` advises running `waypost prepare --apply`.
Run `waypost ui sync` as routes and tokens change.

`waypost ui ensure --offline` checks PATH, standard locations and the versioned
cache. Local verification can install the pinned package under
`WAYPOST_CACHE_DIR` (default `~/.cache/waypost`). Set `WAYPOST_UI_SPEC` for
a custom package. Offline verification and CI need a working executable on PATH.

A check with `report` receives a fresh private file path through `WAYPOST_REPORT_PATH`. The report must be a JSON object with `schema_version: "1"` and an array of `findings`. Each finding includes `code`, `severity` (`error`, `warning`, or `info`), and `message`, with optional repository-relative `path` and integer `line`. Use the supplied path to write the report. The receipt contains severity totals and bounded, redacted findings.

## Security, migrations, and module size

`guard_policy` enables the built-in `waypost-guard` check. It detects high-confidence secrets, unsafe sinks, interpolated SQL, private client environment references and secrets in variables that a bundler copies into the browser, such as `NEXT_PUBLIC_*_SECRET`. The advisory `auth_fails_open` names a check that lets everyone in when its expected token is not set. Database checks protect existing migrations, flag destructive SQL and report public tables that the Supabase migrations leave without row level security. `FORCE` alone does not enable it, and a loop that enables it covers only the tables created before it. SQL that is put together at run time counts only for the tables it names. For the others the advisory `unclear_rls` says what to check, and a guess never blocks. `unindexed_foreign_key` lists foreign keys without an index, except in MySQL, which creates one. SQL files under any `migrations` directory count as migrations unless `database.migration_paths` names others. Module size defaults to an advisory above 450 lines and a limit above 700. A module that imports a JSON file above 2 MiB as code gives an advisory, and above 10 MiB a relative import blocks, because every test and type check that reaches the module loads the file. Each group can be disabled or configured independently.

Asset checks are always advisory. They report binaries above 10 MiB stored outside Git LFS, tracked Unreal, Unity and Godot output, and Unity assets or folders without a `.meta` file. Turn off the group with `assets: false`, or the table check with `database.require_rls: false`.

Use `waypost guard --check --base REF` to include migration changes, or use `--ref REF` to inspect a commit. Review intentional exceptions in source with `waypost-security:allow` on the affected line or on a comment line directly above it, `-- waypost-db:allow-destructive` in a migration header or at the affected statement, and `waypost-scale:allow-large` in the first ten lines.

`warn` reports findings. `enforce` blocks them. `ratchet` allows recorded debt in `.waypost.guard-baseline.json` while blocking new findings and growth. CI evaluates the candidate against the target's policy and baseline. Run `waypost guard baseline --write` to tighten allowances. `waypost sync` surfaces opportunities to shrink or graduate the baseline.
