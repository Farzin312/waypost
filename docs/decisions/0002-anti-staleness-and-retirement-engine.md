---
id: 0002
title: Declared retirements and one-way decision checks keep guidance current
status: accepted
date: 2026-12-25
lens: architecture
scope: [config, decisions, agentgov, staleness, verify, cli]
reopen_when: A declared retirement misses a real return that a literal cannot express, or a check reports false positives in two independent repositories.
---

# Declared retirements and one-way decision checks keep guidance current

## Context

An agent follows whatever its guidance says. When a project replaces a tool, a
name or a decision, the old text stays in a skill or in AGENTS.md, and a later
session brings it back. Nothing in Waypost knew that something had been replaced.

We measured the options on a 15-repository evaluation corpus of projects that use Waypost:

| What was searched | Result |
| --- | --- |
| Relative links in guidance files | 0 dead of 780 |
| Relative links in all Markdown | 383 dead, mostly in archives and generated pages |
| Paths named in prose or code spans | 290 reports, mostly examples and generated files |
| Literal search of guidance files | 0 to 13 ms for each repository |
| The same search with Go regular expressions | up to 7.7 s |

Two independent model families reviewed the design and agreed on it.

## Decision

**Retirements are declared in `.waypost.yaml` (1A).** An entry says what was
retired, what replaced it, and which literal words or paths reveal it. Presets
can carry entries, and `disable_retirements` drops an inherited one. The default
scope is the guidance files. The default mode is `warn`. `ratchet` fails only when
a file gains mentions against the merge base, and `enforce` fails on any mention.

**Three narrow checks need no declaration (2A).** All are advice:

- `dead_guidance_link`: a relative link or an `@import` in a guidance file that
  leads nowhere. It cannot enter a baseline.
- `decision_supersession_conflict`, `decision_supersedes_missing` and
  `decision_supersession_cycle`: a record in force says that it supersedes another
  one, which is still plainly accepted, does not exist, or points back.
- `superseded_decision_cited`: guidance relies on a fully superseded decision and
  neither says so nor names its successor.

The link between decisions is read in one direction, from the newer record. A
reference with prose after it, such as `"0004: the layout of the page"`, replaces
part of a decision and is not a conflict.

**The result shows where agents already look (3A).** `verify` adds the check
`waypost-staleness` when there is something to check. `context`, `review`, `doctor`
and `outdated` name the retirements and the findings.

**A deliberate mention is allowed (4).** A paragraph that names the replacement,
or carries `waypost:retired <id>`, is not reported. Decision records, changelogs,
archives and Waypost's own files are never searched. In CI the entries of the base
branch still apply. A change that removes or weakens a blocking entry fails,
unless the same change fully supersedes the decision behind it with one in force.
A blocking entry that cannot search a file fails too, so that a limit never hides
a mention.

## Rejected

- **Executable rules inside decision records (1B, 1C).** A record is evidence for a
  reader. Making it policy would let an edit to a document change what CI enforces,
  outside the lock and the base policy floor.
- **Links only (2B).** Every guidance link already works. The stale text is in the
  words, so this alone would have found nothing.
- **Links in all Markdown (2C).** 383 reports in 15 repositories would teach people
  to ignore the check.
- **Paths in prose and code spans.** 290 reports, most of them wrong.
- **A gate only (3B).** An agent would learn about a retirement after doing the work.
- **Regular expressions in v0.15.** They were several hundred times slower and are
  easy to get wrong. Literals at Unicode word boundaries cover the known cases.
- **Checking `superseded_by` against the newer record.** Projects fill in that
  field without touching the newer record, and that is not a mistake.

## Consequences

- A repository without retirements keeps its policy digest, so its lock stays valid.
  Every new field is omitted when empty, and a test compares the digest with the
  one that v0.14.0 computed.
- A repository with a superseded decision or a conflict between decisions gets the
  new check, and `verify` reports `WARN` if it finds something.
- `doctor` has no base tree, so it reports a ratchet as a warning.
- A retirement is scaffolding. `review_after` puts it on the review list, and it can
  go once nobody uses the old name.
