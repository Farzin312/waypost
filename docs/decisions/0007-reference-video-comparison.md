---
id: "0007"
title: Show a reference beside a candidate, and never score the match
status: accepted
date: 2026-12-29
lens: systems-backend
scope: [cli, video]
reopen_when: Two independent projects show labelled pairs on which one fixed measure separates accepted from rejected shots across styles, or reviewers of real sheets repeatedly miss a drift that another view of the same frames would have shown.
---

# Show a reference beside a candidate, and never score the match

## Context

Shots are often made from a reference: a storyboard frame, a rough layout, an
animatic or an earlier take. `waypost video check` measures one finished file, so
nothing showed how far a result had drifted. A small zoom or shift is easy to
miss by eye, and it breaks a join with the next shot.

Three model families weighed four options:

- **A. A comparison sheet.** One command pairs frames and draws the reference, the
  candidate and an overlay of their edges. It reports evidence and no verdict.
- **B. A graded comparison.** The same, with a similarity score, or a threshold
  that passes or fails.
- **C. Side by side only.** Two columns and no overlay.
- **D. Nothing in the CLI.** Keep comparison in project scripts or shared skills.

## Decision

Adopt **A, trimmed**, as `waypost video compare <reference> <candidate> --out PATH`.

- **Evidence only.** The status is `compared` or `FAIL`, and every report says
  `alignment NOT judged`. It prints no score, overlap or threshold.
- **Frames are paired by measured time.** Each side shows the frame on screen at the
  target by its own timestamps. The report gives both indices and both times, and
  names any tail that was not compared. `--frame last` is the last decoded frame,
  not a guess from the container.
- **Shape comes first.** Rotation, transparency and pixel shape are settled before
  scaling. Display aspects more than 2% apart fail, or give two padded columns
  without an overlay when the caller accepts the change.
- **It fails closed.** It reads both inputs through the same confined path as the other
  video checks, caps decoded picture area at 64 megapixels and total duration at 4 hours
  (including the final frame), protects both inputs from `--out`, and never touches
  `--out` on an input, comparison or target failure.
- **Trimmed:** no masks, alignment search, difference heat map, clip export, profile
  or link to `verify`.

The stable contract is the inputs, frame selectors, exit codes and JSON fields.
Colours, edge method and layout may change.

## Rejected options

- **B, thresholds and printed scores.** The numbers put pairs in the wrong order. On
  three camera views pairing a white blockout against a painted render of the same
  scene, edge overlap scored 0.55 to 0.61 for aligned restyles against 0.54 for a 3%
  shift, 0.47 for a 4% zoom and 0.53 for a horizontal flip. Synthetic trials showed
  the same inversion between mild zooms and recoloured texture. No single limit
  separates broken framing from a deliberate change of look, and a score printed
  "for information" would soon be treated as a gate.
- **C, side by side alone.** A zoom or shift of a few percent moves an edge by only a
  few pixels in each column, which is easy to miss when looking from one to the other.
  In the overlay the same drift is a visible double line.

## Strongest dissent preserved

- **For D:** Waypost governs repositories, and a picture for a person to look at is not
  a check. A script of a few lines can stack two frames, and each media command
  makes the CLI larger and its promises longer. An overlay also looks precise, so
  people may trust it as a verdict whatever the words say. A shared command won
  because each such script has to solve the same problems again: varying frame
  rates, the real last frame, rotation, pixel shape and overwritten inputs. The
  limits above keep the promise small, but the cost is real.

## Consequences

- `waypost video check`, the schemas, presets and required checks are unchanged.
- A person or a reviewing agent still has to open the sheet. A `compared` status is
  not verification evidence that a shot is right.
