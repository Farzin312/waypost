---
id: ADR-0001
title: Inherited harness-conformance checks start as advice
status: accepted
date: 2026-12-25
lens: architecture
scope: [agentgov]
reopen_when: Every repository in the 15-repository evaluation corpus is clean on v0.14, or a harness changes one of the four behaviours.
---

# Inherited harness-conformance checks start as advice

## Context

Claude Code, Codex and Antigravity accept some settings without an error and then
ignore them. A repository can look protected when it is not: a `Write(path)` deny
rule matches nothing, and `sandbox_mode` in a Codex agent file has no effect.
Every repository repeats these mistakes, so the check belongs in Waypost.

## Decision

Add four static checks to `internal/agentgov`: `claude_dead_deny_rule`,
`codex_dead_agent_setting`, `agent_tools_format` and `skill_arg_placeholder`. All
are advisory in v0.14.0, in every mode, and cannot enter a baseline. They use the
standard library and the packages that `agentgov` already depends on.

Each check follows what the harness does, and stays silent when that is unclear:

- `Write(*)` is not reported, because Claude Code treats it as `Write`.
- `$1.50`, `$1,000`, `$10`, `US$5` and `\$1` are not reported, because Claude Code
  2.1.358 leaves them alone.
- A Codex agent file that is not well-formed TOML is not reported.
- A file too large to read is named as unchecked. It does not make the scan
  incomplete, because that fails CI.

## Rejected

- **Block at once.** Installing the binary would stop live sessions and gated
  repositories before anyone could fix them.
- **A script or skill in each repository.** Copies drift, and a new repository
  starts without them.
- **A TOML dependency.** The check needs only the top-level keys.

## Consequences

`verify` reports `WARN` for a repository with one of these findings. Making a
check blocking later needs its code in `baselineCode`, so that a ratchet can
record existing debt.
