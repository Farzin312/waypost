# Contributing to Waypost

Thanks for taking a look. Waypost is a small pure-Go CLI with one optional
TypeScript module, and it is checked by its own rules, so the bar for a change is
the same one it sets for every other repository. This page covers how to build it,
how to test it, and what has to be true before a release.

Agents working on Waypost should also read [AGENTS.md](AGENTS.md).

## Build

You need the Go version named in [go.mod](go.mod). No C toolchain is involved, and
none may become necessary:

```bash
CGO_ENABLED=0 go build -o waypost ./cmd/waypost
./waypost version
```

Cross-compiling is a good way to catch an accidental CGO dependency:

```bash
CGO_ENABLED=0 GOOS=windows GOARCH=amd64 go build -o /dev/null ./cmd/waypost
CGO_ENABLED=0 GOOS=linux   GOARCH=arm64 go build -o /dev/null ./cmd/waypost
```

## Test

```bash
go vet ./...
go test -race ./...
```

The optional UI module lives in [packages/ui](packages/ui) and needs Node 22.22.2+,
24.15+ or 26+. Its browser tests use Playwright's Chromium:

```bash
cd packages/ui
npm ci --ignore-scripts
npx playwright install chromium
npm run typecheck
npm test
```

When you fix a bug, reproduce it at the nearest behavioral seam first, watch the
test fail, then fix it and keep the test. A behavior change ships with a seam test.

### The corpus suite

Unit tests prove that a function does what it says. They don't prove that Waypost
is right about real repositories. The multi-archetype corpus suite runs Waypost
against fixture repositories of deliberately different shapes and measures:

- the false-positive rate on repositories that should be clean,
- recall on faults seeded on purpose,
- how many words `context` asks an agent to read,
- latency, and
- whether locks written by older releases still verify.

It is zero-token: no model is called and no network is needed, so it runs
everywhere the Go tests run. If your change moves one of these numbers, say so in
the pull request and explain why the new number is the right one.

## Run Waypost on itself

Waypost's own policy is in [.waypost.yaml](.waypost.yaml) and pinned in
[.waypost.lock](.waypost.lock). It runs `guard_policy: enforce` and
`boundaries: enforce` with no grandfathered baseline. Before you open a pull
request:

```bash
./waypost doctor                     # must report PASS
./waypost guard --check              # security, migration and module-size rules
./waypost graph --check-boundaries   # no cycles, no undeclared dependencies
./waypost review                     # how much review the change needs
./waypost verify                     # runs every selected check and writes the receipt
```

If `review` asks for a focused or deep review, do it. Sort what it finds into
`BLOCKER` (a broken contract, check or invariant, with a way to reproduce it),
`INCOMPLETE` (missing evidence) and `DIRECTION_OR_TASTE` (a different idea that
would also work). Only blockers stop a merge.

If a module grows past the size limit, split it along a real responsibility seam.
Raising the limit or adding a baseline entry is not the fix.

## Compatibility rules

- The v1 command surface (`init`, `context`, `verify`, `upgrade`, `version`) and the
  schemas under [schemas/](schemas/) stay compatible. New fields are optional and
  left out when empty, so existing locks keep their digests.
- Released presets are frozen. `1.0.0` to `1.6.0` are byte-immutable, and so is
  every preset after it once released. A change to a preset goes into the next
  version, and `waypost upgrade --dry-run` shows users what moved.
- `SKIP` and `WARN` never become `PASS`, and `.waypost.local.yaml` never affects
  `--mode ci`.
- Shipped code, presets, templates, examples and docs name no private project,
  local path or single vendor. Name a tool only where Waypost can observe it in a
  repository.

## Releasing

1. Start from a clean tree on `main` with CI green.
2. Update the version in `internal/version`, add release notes at the top of
   [docs/EVOLUTION.md](docs/EVOLUTION.md), and run `waypost verify` once more.
3. Tag the release commit (`git tag vX.Y.Z`) and push the tag.
4. The release workflow builds `darwin` (arm64, amd64), `linux` (amd64, arm64) and
   `windows` (amd64) binaries with `CGO_ENABLED=0`, checks that each one reports the
   tagged commit and a clean tree, and publishes them to GitHub Releases with a
   `SHA256SUMS.txt`.
5. Download one binary, check it against `SHA256SUMS.txt`, and run `waypost version`.

## Pull requests

Keep each pull request to one change, describe what it changes and how you checked
it, and attach or paste the verification receipt. Policy changes (to
`.waypost.yaml`, the lock or a workflow) go in their own pull request, because CI
judges every change against the policy of the target branch.
