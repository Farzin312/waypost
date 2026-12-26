---
id: 0003
title: Lessons, reading budgets and clean-up are evidence for a person, not new gates
status: accepted
date: 2026-12-25
lens: architecture
scope: [config, decisions, agentgov, archgraph, staleness, cleanup, syncer, outdated, verify, cli]
reopen_when: A check blocks work wrongly or a clean-up recommendation is wrong in two independent repositories, a costly failure returns although its remedy was declared, or guidance trimmed on this advice finds fewer defects in a controlled trial.
---

# Lessons, reading budgets and clean-up are evidence for a person, not new gates

## Context

Agents learn by adding text. Each mistake leaves another rule, few rules leave
again, and nobody can say which of them still earns its place. Old parts of a
project stay for the same reason: nothing says whether they are evidence or waste.

We measured a 15-repository evaluation corpus of projects that use Waypost. Always-loaded words are
AGENTS.md, CLAUDE.md and every description. All guidance adds skills, their pages
and agents, and counts descriptions once.

| What was measured | Result |
| --- | --- |
| Largest game: all guidance, always loaded | 43,899 and 2,267 words |
| The same game: guidance findings in v0.15 | 0 |
| Application backend: all guidance as v0.15 counted it | 33,629 words |
| The same backend with every page of its skills counted | 84,583 words |
| Marketing site: always loaded | 2,698 words |
| Repositories above 2,000 always-loaded words | 3 of 15 |
| Repositories above 20,000 words in all | 2 of 15 |
| Agent files above 1,200 words | 1 |
| Fixes without a test in the game's native code, before and after the path fix | 379 and 128 of about 380 |

Two of these are faults in v0.15. It read only `references/` inside a skill, so
pages in `reference/` or any other folder were never counted or scanned. It also
did not know C++, Python and shell checks by their names, so it reported fixes as
untested that came with a test.

Three independent model families reviewed the options without seeing each other's
answers. All three chose the same option on each of the five questions.

## Decision

**Outcomes are bounded evidence (1A).** `docs/decisions/outcomes.yaml` is an
optional list of wins and failures, each with a pattern, a scope and a remedy. No
command needs it, nothing in it is executed, and a damaged file is one advisory.
`context --changed` and `review` show at most three open entries that match the
change. An entry leaves that list as soon as a check owns the lesson. `sync` asks
for a check when a failure returns, and names guidance that is edited again and
again without one. Decision records gain `amends` and `guard`.

**Reading has tiers and optional ceilings (2A).** What every session loads is
counted apart from the total. Above 2,000, 20,000 and, for one agent, 1,200 words
Waypost gives advice. A project can set `max_always_words`, `max_guidance_words`
and `max_agent_words`, which follow `agents_policy.mode`, ratchet like other debt
and cannot be raised or removed in the pull request they would block. A
workaround can carry its own end date in the page: `<!-- waypost:crutch … -->`. A
page with eight or more prohibitions that names no check, test, decision or
crutch gets one advisory.

**A review separates the floor from direction and taste (3A).** `review` states
three kinds of finding. `BLOCKER` is a broken contract with a place and a way to
reproduce it. `INCOMPLETE` is missing evidence. `DIRECTION_OR_TASTE` never blocks.
It names only the reviewers whose subject the change touches, with the evidence
each one needs, and says nothing about reviewers when no review is needed.

**Media rules have three owners (4A).** Waypost measures files and names no
supplier. User-level or shared skills own tools, prices and prompting. A project owns its
story and its pipeline. This release adds no new detector, and the video guide
shrinks by more than a third.

**Clean-up is a read-only opinion (5A).** A component can say with `lifecycle`
that it is `migration_evidence`, `archive` or `deprecated`. `waypost cleanup`
answers `keep_as_evidence`, `safe_to_prune`, `archive_to_tag` or `ask_owner`.
One piece of evidence for keeping something outweighs any number of reasons to
delete it. `safe_to_prune` needs a tag that holds every file unchanged, or a rule
that has expired. There is no `--apply`. Doubt becomes a question, five at most.

## Rejected

- **No outcome record (1B).** Lessons stay in chat or become permanent rules.
- **Outcomes that write rules or run commands (1C).** A note about one bad day would
  become policy outside the lock and the base policy floor.
- **Advice only, without ceilings (2B).** A project that has cut its guidance could
  not keep it that way.
- **Fixed ceilings for everybody (2C).** Three repositories would fail on upgrade for
  text that may be worth its cost.
- **Leaving review findings unsorted (3B).** A matter of taste reads like a defect.
- **Judging taste or tone from the wording (3C).** A pattern cannot tell an original
  choice from a mistake, and a gate would make work alike.
- **More picture and sound detectors now (4B).** None had been measured on enough
  finished films.
- **Suppliers and prompting in the core guide (4C).** They change every few weeks and
  mean nothing in a repository without video.
- **A clean-up score (5B).** Points let ten weak reasons outvote the one that matters.
- **Deleting in `sync --apply` or behind a flag (5C).** Imports are not all the uses a
  project has, and a wrong deletion costs more than a stale folder.

## Strongest objections

- *The outcomes file is one more thing to maintain.* It can be. That is why no
  repository gets one, more than 30 open entries is itself a finding, and the entry
  that costs nothing is the one a check has replaced.
- *Counting words does not measure value.* True. A long page can be the best one in
  the project. The default is advice, and only the owner can turn it into a limit.
- *A page can name any test to quiet the prohibition advice.* It can. The advice
  asks for a second look and is not worth defending against its own reader.
- *A sorted review still depends on an honest reviewer.* Yes. The contract makes a
  wrong label visible. It cannot prevent one.
- *The import graph does not see C++, engine assets or dynamic loading.* So a part
  it cannot see is never `safe_to_prune` on that evidence, and the report says what
  was not checked.

## Consequences

- Presets, schema version 1 and resolver version 1 are unchanged. Every new field is
  left out when unset, and a test compares the digest with the ones that v0.14 and
  v0.15 computed. Existing locks stay valid.
- All new findings are advice unless a project sets a ceiling and a blocking mode.
  `doctor` and the `agent-governance` check can turn from `PASS` to `WARN`
  after the upgrade. Neither fails.
- Counting every page shows debt that was always there. Pages that v0.15 never read
  and the two instruction files are now scanned for hidden characters too, and
  `hidden_text` can block. None of
  the 15 repositories has one.
- `cleanup` asks the remote once whether it has the archive tags. It waits eight seconds
  at most, never prompts or uses a stored password, and reports `unknown` when it gets
  no answer or runs with `--offline`.
- In a trial on the 15 repositories the prohibition advice named 23 pages in six
  of them. Twelve are in one repository, mostly in a skill copied from elsewhere.
