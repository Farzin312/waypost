---
id: "0006"
title: Preview the CI base floor without a receipt, and report video evidence honestly
status: accepted
date: 2026-12-27
lens: systems-backend
scope: [cli, verify, video, waypost-ui]
reopen_when: Several independent repositories repeatedly need to add UI token sources, enough to justify either a pure-token contract field that is linted on every run or an approval from a trusted base or host that the pull request author does not control; or CI statically refuses a change whose preflight was clear for the same head and base.
---

# Preview the CI base floor without a receipt, and report video evidence honestly

## Context

Field use produced five requests:

- **A. Frame counts.** `waypost video check` could report the frames it asked for
  as if it had decoded them all. A sampled contact sheet could come up short in
  the same way.
- **B. Declared edits.** An editor knows where the cuts are, but the check could
  only look for them. There was no way to ask for the frames around a known edit.
- **C. Pre-commission records.** Check that a brief, source or permission record
  exists before a clip is commissioned.
- **D. CI floor surprises.** A branch passed local verification and then failed in
  CI, because only CI holds a change to the base policy and also runs the base
  definition of a check that the change edited.
- **E. Token sources.** Adding a file to `tokens.sources` always fails the UI
  policy floor, even when the file holds nothing but tokens.

Three model families (Claude Opus 5.6, GPT-6.3 Astra and Gemini 4 Neon) weighed
all five over two rounds. Round 2 examined the designs for E, recorded below.

## Decision

- **Adopted, A: honest frame counts.** Report stream `nb_frames`, measured
  timestamps, decoded source frames, and sheet expected vs. decoded counts
  separately (`frame_counts` on `Report` and `requested_frames` on
  `contact_sheet`). A sampled contact sheet whose video stream falls short by
  two or more tiles now fails before publishing; a one-tile or container-tail
  shortfall writes the sheet with an explicit note.
- **Adopted, B: `--edit-at SECONDS`.** The flag repeats (up to 32 distinct
  resolved edits, requiring effective `--check-seams` or `--seam-strip`). Each
  edit resolves onto the measured presentation clock, reserves a row in
  `--seam-strip` before automatic detections fill the remaining slots, and is
  reported in `declared_edits` without altering `hard_cuts_seconds`, lowering
  thresholds, or suppressing faults.
- **Adopted, D: `waypost verify --preflight --base REF`.** It judges the committed
  `HEAD` under CI rules and stops where CI would start running commands.
  - It shares one preparation step with `verify --mode ci`: Git identity, lock,
    policy floor, check selection and built-in checks. A second planner would
    drift, and a wrong preview is worse than none.
  - The result is `clear`, `blocked` or `incomplete`. Uncommitted work or an
    unusable base is `incomplete`, and an incomplete boundary or agent-governance
    inventory is `incomplete`, never `clear`. Only `clear` exits 0.
  - The output is its own type, not a receipt. It has no authority or receipt
    version, always says that 0 project checks ran, and never reports `PASS`.
  - It lists the base and head commands that CI would run, and names the gates it
    does not cover: `waypost sync --check` and the UI contract floor. The latter
    stays `unchecked`, with the exact `waypost-ui static --base-ref` command when the
    merge base is valid and the UI check can be read plainly, and a note otherwise.
  - When the target has commits that `HEAD` lacks, it says so. CI may test a merge
    of the two, and the preflight does not build one.

## Rejected options

- **C. Passive pre-commission record validation.** It fails the universality bar.
  What a record must hold depends on the project, its contracts and its media, and
  a file that exists does not prove that anyone read it. It belongs in a project
  check or a shared media skill.
- **D as a receipt, or as another `--mode`.** A receipt with no checks run could be
  stored or read as proof. Running the commands as well would only repeat
  `verify --mode ci`.

## Deferred: E, scoped approval of UI token sources

The request is fair, but both designs weaken the floor. Listing a file as a token
source exempts it from raw-value rules, and the static checks apply that exemption
by path on every later run.

- **A digest approved in the same pull request** is self-approval. The author who
  adds the file also writes the approval, so the floor would hold nobody to
  anything. A digest proves which bytes were approved, not who approved them.
- **A one-time proof that the file is pure** expires at once while its effect does
  not. The first pull request adds a file that is only a palette and passes. The
  second adds component styles with raw values to the same file. Its path is
  already exempt, so nothing looks at them. In a workspace with several packages,
  one accepted path can extend that authority to styles that other packages use.

Until this reopens, prefer an existing approved token source where practical;
otherwise a new token source fails the floor and a maintainer with repository
authority merges over that reviewed check. Do not commit
`--allow-floor-override` into `.waypost.yaml`, as it disables every floor error
and relaxes the baseline cap across the contract.

## Strongest dissent preserved

- **On E:** A floor that refuses a legitimate palette teaches people to reach for
  the wider override, which hides more than a scoped approval would. Deferring has
  a real cost, and it falls on the projects that follow the rules most closely.
- **On D:** `clear` can be read as "verified" however it is worded, and a preview
  tempts people to skip the real run. The separate type, the exit codes and the
  count of 0 checks reduce that risk but do not remove it.

## Consequences

- `waypost verify` without `--preflight` behaves as before.
- No preset, schema or required check changes.
- A change to CI planning reaches the preflight through the shared step. Paired
  tests run both on the same repositories and compare refusals and commands.
