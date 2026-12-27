---
id: "0005"
title: Keep frame evidence separate from animation judgement
status: accepted
date: 2026-12-27
lens: systems-backend
scope: [cli, video]
reopen_when: Two independent workflows need unbounded frame exports, unmeasurable presentation timestamps or full-resolution overlays to answer the same timing question.
---

A contact sheet can miss a one-frame event when it samples at a fixed rate.
For a short interval, let the caller request every decoded frame by index and see
its measured presentation time. Refuse an incomplete interval. Keep sampling as
the default for an overview.

A separate script could select frames, but would duplicate timing, path and
decoder checks across film, gameplay and capture review. The cost of a shared
option is a lasting promise about exactness. Limit it to the frames in the file.
A recording can omit a simulation tick or contain repeated images.

Source discovery, permission, pose estimates and judgements about contact stay
with the person and project. No preset or required check changes.
