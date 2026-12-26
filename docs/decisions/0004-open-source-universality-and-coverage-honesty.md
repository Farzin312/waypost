---
id: "0004"
title: Open-source universality, honest coverage, and self-compliance
status: accepted
date: 2026-12-26
lens: systems-backend
scope: [cli, agentgov, archgraph, decisions, syncer, verify, presets, waypost-ui, docs-and-examples]
reopen_when: Deterministic path-routing tests miss real trigger regressions that an offline prompt matcher demonstrably catches across harnesses, or unparsed-language boundary warnings create false-positive noise across representative mixed-language repositories.
---

# Open-source universality, honest coverage, and self-compliance

## Context

Waypost grew rapidly through v0.16.1 and accumulated three forms of drift:

1. **Private-environment leaks in an open-source codebase:** personal rollout paths in `AGENTS.md`, private project names in `docs/COMPONENT_MAP.md`, harness-specific preview mentions and stale repo URLs in `packages/ui`, ephemeral media-vendor skill names in `internal/agentgov/stack.go`, and a multi-vendor model mandate in `builtin:base@1.6.0`.
2. **False-assurance gaps:** instruction-file scanning (`reading.go`), trust escalation (`plan.go`), and retirements (`retirements.go`) disagreed on which instruction files exist (missing `GEMINI.md`, nested `**/AGENTS.md`, `.github/copilot-instructions.md`, and `.cursor/rules/*.md(c)` for hidden Unicode checks); `waypost-boundaries` returned `PASS` with zero violations on unparsed languages; `outcomes.go` allowed an open entry with a planned `remedy_kind: check` to suppress `recurring_outcome`; and `prepare.go`'s hand-maintained starter-workflow table drifted behind releases.
3. **Self-compliance debt:** Waypost itself ran `guard_policy: ratchet` with 5 grandfathered >700-line files and 19 >450-line advisories, plus ~2,800 lines of video checks inside `internal/cli`.

Three frontier model families (Claude Opus 5.6, GPT-6.3 Astra, and Gemini 4 Neon) reviewed the codebase independently.

## Decision

- **Choice:** Strip all private, local-machine, and vendor-specific wording while keeping observable stack detectors (`stack.go` limited to frameworks `scanStack` can detect, isolated from mandatory inventory completeness). Ship `builtin:*@1.7.0` (preserving `1.0.0`–`1.6.0` byte-immutable) with universal wording for `consequential-fork-council`, consolidated UI escalation rules, and broader instruction trust paths. Add `waypost skills new` and deterministic `waypost skills route` (testing Waypost's own selection logic rather than simulating an LLM prompt router). Fix `outcomes` suppression, validate `remedy_ref` and `scope`, and detect failures recurring after mechanization. Unify instruction-file discovery across scanning, trust, review, and retirements; report unparsed-language boundary coverage honestly; protect skill/agent-referenced components in `sync`; derive starter-workflow recognition dynamically; and fix workspace-aware CI generation. Extract `internal/video` from `internal/cli`, decompose all oversized Go and TypeScript files along natural responsibility seams, delete `.waypost.guard-baseline.json`, and enforce `guard_policy: enforce` on Waypost itself. Add a zero-token multi-archetype corpus and metrics test suite verifying false-positive rate, seeded-fault recall, context-word budgets, latency, and lock backwards compatibility across diverse repository shapes.
- **Rejected options:**
  - *Offline prompt-to-skill token scorer:* tests Waypost's tokenizer rather than real harness model selection, risking false assurance.
  - *Removing all technology names from `stack.go`:* discards genuine observable stack-mismatch advice (e.g. Supabase/Postgres, Unreal, Blender).
  - *`outcomes promote`, combined health scores, `doctor --fix`, or auto-mutating policy:* blurs the boundary between read-only evidence and reviewed policy changes (ADR 0003).
  - *Leaving 12 warning files under `ratchet` or raising size limits:* weakens Waypost's own self-compliance bar.
- **Strongest dissent preserved:** Splitting files near 450–530 lines carries review churn and must stay grounded in genuine responsibility seams rather than artificial fragmentation; expanding instruction scanning and unparsed-language coverage warnings may move previously silent repositories from `PASS` to `WARN` (or `FAIL` on hidden Unicode) and must be documented clearly in release notes.
