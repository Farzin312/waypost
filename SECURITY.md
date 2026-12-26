# Security policy

Waypost decides which checks run and whether a change passes, so a weakness in it
can let a bad change through. Please report anything that could do that.

## Reporting a vulnerability

Report it privately through
[GitHub Security Advisories](https://github.com/Farzin312/waypost/security/advisories/new)
("Report a vulnerability" on the repository's Security tab). If that is not
available to you, contact the maintainer through the GitHub profile linked from the
repository and ask for a private channel. Please don't open a public issue first.

Include the Waypost version (`waypost version`), the command you ran, a minimal
repository or patch that reproduces the problem, and what you expected to happen.
Say whether you would like to be credited in the advisory.

Only the latest release is supported. Please confirm the problem there before
reporting.

## What Waypost defends against

Waypost assumes that a pull request can be careless or hostile, and that it can
edit `.waypost.yaml`, `.waypost.lock`, check scripts, instruction files and CI
workflows.

- **Policy floor from the target branch.** In `--mode ci`, the policy of the target
  branch is the floor. Removing a required check, turning `required: true` off,
  loosening a blocking word limit, or weakening a retirement in the same change is
  recorded and either restored from the base or failed. Both sides of renames and
  deletions are inspected, so moving a file out of a trust path doesn't hide it.
- **Fail-closed escalation.** Edits to policy, the lock, workflows or `trust_paths`,
  unmapped paths (when `fail_closed_on_unmapped` is set) and a missing merge base
  escalate to full verification.
- **Locked inputs.** Remote presets and declared policy inputs are pinned by
  SHA-256 in `.waypost.lock`, and `--frozen`, `--offline` and `--mode ci` fail on
  a lock mismatch or an unpinned remote preset. Fetched external skills
  (`skills fetch --register`, or any skill with a `sha256` field) have their
  `SKILL.md` file digest checked by `agent-governance` (blocking in `enforce` and
  `ratchet` modes, advisory in `warn` mode). Editable repository skills created
  with `waypost skills new` live in Git without a per-edit digest and are audited
  on every run by `agent-governance`. Remote presets cannot extend local paths or
  follow a redirect from HTTPS to plain HTTP.
- **No automatic execution.** Fetched presets, skills and providers never run
  scripts, prompts or hooks. Providers default to `authorized: false`, and turning
  authorization on appears as a permission change in `waypost upgrade --dry-run` and
  must be locked before CI accepts it.
- **Confinement.** Repository paths must be relative and stay inside the
  repository. Symbolic links are not followed out of it, and a link where guidance
  should be makes the scan incomplete rather than silently skipped.
- **Bounded reads.** File reads, downloads and captured check output have size
  limits. A file too large to read is reported, and a blocking check that could not
  read a file fails instead of passing.
- **Secret redaction.** Captured output is cut to 64 KiB (head and tail) and
  scrubbed for common credential patterns before it is written to
  `receipt.v1.json`.
- **Hidden text.** Bidirectional overrides and isolates, zero-width spaces, NUL
  bytes and Unicode tag characters are reported in every instruction surface: root
  and nested `AGENTS.md`, `CLAUDE.md` and `GEMINI.md`,
  `.github/copilot-instructions.md`, `.cursor/rules/`, and every skill and agent
  page. The finding cannot be baselined.
- **Local overrides stay local.** `.waypost.local.yaml` is ignored in `--mode ci`,
  and the receipt says so.

## What it does not defend against

- **Your own checks.** `waypost verify` runs the commands your policy declares, so
  those commands, and the project code they invoke, run with your permissions.
  Review check commands like any other code.
- **A compromised base branch.** The floor is only as trustworthy as the branch it
  comes from. Protect it.
- **Judgement.** Static checks cannot prove an app works, that a skill gives good
  advice, or which instructions a live agent actually read.
