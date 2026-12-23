# waypost-ui

Deterministic, **LLM-free** UI quality gate for agent-built (and human-built) front ends.
It checks *discipline*, never *taste*: no house palette, no mandated layout or component
library. Bespoke visuals stay 100% free through `art_slots`.

> **Boundary: discipline, never taste.** waypost-ui does not browse, rank or suggest designs. Live web
> inspiration and vetting belong in your agent workflow *before* `init`; record the outcome in `design/shape.md`.

- **`static`** — raw colors outside tokens (CSS and HTML `<style>` via PostCSS + Stylelint, HTML inline
  `style`, TS/TSX via ts-morph AST),
  Tailwind arbitrary values, page routes re-creating shell `<header>`/`<nav>` chrome, `DESIGN.md`
  lint (`@google/design.md`), W3C DTCG → CSS parity (Style Dictionary), per-finding baseline
  ratchet, and a CI base-branch policy floor.
- **`probe`** — real headless Chromium (Playwright) + axe-core: horizontal overflow, clipped
  text, overlapping controls, target size, obscured/invisible focus, WCAG 2.2 AA, and a
  computed-style census (colors / font sizes / radii) against budgets. It also finds pictures, films and
  canvases with fewer pixels than real screens show. Captures screenshots, ARIA snapshots and a contact sheet.
- **`sheet`** — stitches PNGs into one labelled contact sheet (sharp), so a human or a vision
  model reviews every route × viewport in a single image.
- **`proto`** — single-file HTML explorations wired to your live tokens (and a JSON fixture), plus a shooter.
- **`init`** — inspects the repo (incl. monorepo `apps/*`) and writes `ui/contract.v1.yaml`, plus optional UX and
  story briefs to fill in before building.
- **`sync`** — keeps the contract honest as the app grows: discovers Next.js App/Pages Router and
  Expo Router routes, flags unregistered/stale routes, dead token/shell/art-slot entries, expired UI
  crutches and a shrinkable baseline; `--apply` fixes the mechanical drift (comments preserved).

Zero API keys, zero network calls besides the pages you probe. Same input → same output.

## Install

```sh
# With Waypost 0.6 or newer, resolve the pinned tool on demand
waypost ui ensure

# For a standalone install from packages/ui
npm ci --ignore-scripts
npm run build
npm install -g . --ignore-scripts
npx playwright install chromium    # once, for probe / proto shoot
waypost-ui --help
```

Use a supported Node release, such as 22.22.2+, 24.15+ or 26+ (the floor required by the locked stylelint / style-dictionary / axe dependencies).

## Quick start

```sh
waypost-ui init                          # writes ui/contract.v1.yaml (never overwrites without --force)
waypost-ui static --update-baseline      # snapshot existing debt into .waypost-ui.baseline.json
waypost-ui static                        # fails only on NEW findings
waypost-ui probe --url http://localhost:3000 --sheet .waypost-ui/sheet.png
waypost-ui probe --url http://localhost:3000 --only sharpness   # just the pictures, from about 10 s a route
```

## The contract (`ui/contract.v1.yaml`)

```yaml
schema_version: "1"
framework: nextjs            # nextjs | expo | vite | react | html | unknown
tokens:
  sources: [src/styles/tokens.css]   # raw values are allowed here
  dtcg_sources: []                    # optional W3C DTCG token files (repo-contained .json only; never executed)
  css_output: ""                      # optional generated CSS checked for parity
art_slots:                   # globs, directories, or component names: raw visuals allowed
  - "src/components/sims/**"
  - HeroArt
  - { pattern: "src/legacy-charts/**", reason: "vendor charts", review_after: 2027-03-31 }   # dated exemption
shells:
  - { id: app-shell, file: src/components/ShellFrame.tsx, routes: ["/**"], owns_heading: false }
budgets:
  max_rendered_colors: 32
  max_font_sizes: 10
  max_radii: 8
  min_touch_target_px: 44
  min_desktop_target_px: 24
  max_dom_nodes: 2500        # runtime scale: total DOM elements per route (probe)
  max_transfer_kb: 600       # runtime scale: HTML document + JS + CSS bytes per route load (probe)
routes:
  - { path: "/", shell: app-shell, viewports: ["1440x900", "390x844"] }
baseline: .waypost-ui.baseline.json
# optional:
# forbid_gradients: true
# rules: { tw_arbitrary_spacing: off, css_strict_value: warning }   # per-code severity / off
# rules: { tw_arbitrary_spacing: { severity: off, review_after: 2027-01-31 } }  # dated override
# crutches:                                                          # temporary, dated UI workarounds
#   - { id: modal-zindex, summary: "z-index hack for vendor modal", review_after: 2027-01-31 }
# ignore: ["src/legacy/**"]
# css: { strict_properties: ["/color$/", "fill", "stroke"] }        # stylelint-declaration-strict-value
# design_md: DESIGN.md
# probe:
#   base_url: "http://localhost:3000"
#   art_selectors: [".hero-canvas"]
#   max_focus_steps: 15
#   sharpness:                                                       # defaults shown; `sharpness: off` disables it
#     screens: ["1728x1117@2", "2560x1440@1", "390x844@3"]           # add "1728x1117@2 zoom 150%" if people zoom in
#     max_stretch: 1.25
#     max_density: 2
#     min_size: 40
#     zoom: []                                                       # e.g. [{ selector: ".map img", factor: 2 }]
#     ignore: []                                                     # pictures that are meant to be soft
```

### Escape hatches (non-constricting by design)

| Need | How |
| --- | --- |
| A whole folder/file is bespoke art | add a glob or directory to `art_slots` |
| A component is bespoke art | add its name (`HeroArt`) to `art_slots`, or put `data-waypost-art` on the JSX/HTML element |
| A region inside a file | `/* waypost-ui-art:start */ … /* waypost-ui-art:end */` (or the same markers in `<!-- … -->`) |
| One line | `// waypost-ui-ignore-next-line [code]` or `waypost-ui-ignore-line` |
| A whole file | `waypost-ui-ignore-file` comment |
| Page-local nav that isn't app chrome | wrap in `<article>`/`<section>`, or add `data-waypost-allow` |
| Runtime art (canvas, sims) | `data-waypost-art` or `probe.art_selectors` — excluded from census and axe |
| A temporary workaround | list it under `crutches` (or give an art slot / rule override a `review_after: YYYY-MM-DD`); `sync --check` fails once the date passes (UTC) |

### Frameworks, monorepos and modern CSS

- **Monorepos:** `init`, `sync`, `static` and `upgrade --deps` look past a workspace root (npm/yarn
  `workspaces`, `pnpm-workspace.yaml`) or a root without UI deps to nested apps (`apps/web`,
  `apps/*`, then `packages/*`). Each file is checked with the framework of its owning package, so a
  Next.js `apps/web` and an Expo `apps/mobile` can share one contract.
- **Expo / React Native** (`framework: expo` or an Expo package): web-only `<header>`/`<nav>` shell
  chrome checks are skipped, while raw colors inside `StyleSheet.create({…})` and inline `style={…}`
  (objects, arrays, `cond && {…}`) are still enforced outside `tokens.sources` and `art_slots`.
- **Tailwind v4 / modern CSS:** declarations inside `@theme` are the token layer and never flagged;
  `@import "tailwindcss"`, `@utility`, `@custom-variant`, `@plugin`, `color-mix(in oklch, var(--accent) 40%, transparent)`,
  relative colors (`oklch(from var(--accent) l c h / 50%)`), `rgba(var(--rgb), 0.5)`, `currentColor`,
  `transparent`, `inherit` and `none` are allowed. Raw `#hex`, `rgb(255, 0, 0)` and `oklch(0.6 0.2 250)`
  (including inside `color-mix` or as a relative-color origin) are still caught.
- **HTML** (`*.html`, `*.htm`): `<style>` blocks get the full CSS check with real file line numbers, and inline
  `style="…"` is checked for raw colors in `color`, `background`, `background-color`, `border-color`, `fill` and
  `stroke` (`html_inline_style_color`). All escape hatches apply; `data-waypost-art` covers an element's subtree when
  it has an explicit end tag. `{{ … }}`, `{% … %}` and `<% … %>` are ignored. `design/explore/**` and Playwright
  reports are never scanned; root `docs/**` and `design/**` are scanned only with `framework: html`. Not checked:
  other inline properties, SVG attributes (`fill="#fff"`), scripts and Tailwind classes in HTML.
- **Vue / Svelte** are not parsed. Instead of passing silently, `static` adds one `static_unsupported_files` info
  notice with the file count and sample paths (it never affects the exit code).
- **Upgrading from 0.1:** existing contracts and baselines work unchanged, but app HTML that was never checked may
  surface new findings. Fix them, list the file in `art_slots` / `tokens.sources`, or run
  `static --update-baseline --accept-new` (the CI policy floor needs `--allow-floor-override` for that reviewed change).
- **Resilience:** `node_modules`, `.next`, `.expo`, `dist`, `build`, `out`, `coverage`, `*.min.*`,
  `*.generated.*` and files marked `@generated` / `DO NOT EDIT` or obviously minified are skipped.
  Malformed CSS/TSX becomes a `css_parse_error` / `tsx_parse_error` warning instead of a crash.
  Baseline paths/fingerprints are repo-relative POSIX and byte-order sorted, so macOS and Linux CI match.

## Commands

```text
waypost-ui init   [--dir .] [--force] [--with-design-docs] [--story]
waypost-ui static [--dir .] [--contract ui/contract.v1.yaml] [--base-ref <ref>] [--update-baseline]
                  [--accept-new] [--allow-floor-override] [--strict-sync] [--report <path>] [--format text|json]
waypost-ui sync   [--dir .] [--contract ui/contract.v1.yaml] [--check | --apply] [--format text|json]
waypost-ui probe  [--dir .] [--contract …] [--url <baseUrl>] [--routes /,/app] [--viewports 1440x900,390x844]
                  [--only sharpness|audits] [--screens 1728x1117@2,390x844@3]
                  [--storage-state auth.json] [--color-schemes light,dark]
                  [--sheet <out.png>] [--out-dir <dir>] [--report <path>] [--format text|json]
waypost-ui sheet  --inputs <globOrDir> --out <out.png> [--columns N] [--title <text>]
waypost-ui proto new <name> [--dir .] [--tokens <cssPath>] [--fixture <jsonPath>] [--force]
waypost-ui proto shoot <htmlPath> [--viewports …] [--out <dir>] [--sheet <out.png>] [--report <path>]
waypost-ui upgrade [--dir .] [--contract] [--deps] [--self] [--dry-run | --apply] [--allow-dirty]
                   [--package-dir apps/web] [--all-deps] [--verify-script build,test] [--format text|json]
```

Exit codes: `0` no error findings · `1` error findings · `2` usage/config problem (report still written).

### Design briefs (`init --with-design-docs`, `init --story`)

`--with-design-docs` also scaffolds `design/shape.md`, a compact UX brief to fill in **before** product code: users and
jobs, success, navigation and flows, states, scale and fixtures, the hard screen, references (borrow / avoid), the
riskiest spike, and a verification checklist.

`--story` adds `design/story.md` for narrative, brand or game work: premise, beats, pacing, interaction, motion with a
reduced-motion equivalent, and audio with alternatives. It implies `--with-design-docs`, so one flag gives you both.

- The templates ask questions and contain no style advice. waypost-ui never reads either file as policy.
- Existing files are kept byte for byte, so re-running is safe, and `--story` can be added to a project that already has
  a brief. Only an explicit `--force` replaces them, and it replaces **all** of `init`'s files: commit your brief first.
- `init` never writes outside `--dir`: if a file it needs to write sits behind a dangling symlink, or one that leaves
  the project, it exits `2` and writes nothing. Symlinks within the project work.

### `proto new`

Links the first CSS file in `tokens.sources`. A malformed `ui/contract.v1.yaml` is an error (exit `2`, nothing
written); with no contract at all the exploration uses standalone variables. `--fixture <jsonPath>` (relative to
`--dir`) embeds a JSON file as `<script id="waypost-fixture" type="application/json">`, escaped so its content can
never close the tag, and exposes it to the page as `fixture`. It is a copy: re-run with `--force` after changing the
JSON (this replaces the exploration). A missing or invalid fixture exits `2`.

### `sync` (contract & debt drift)

`waypost-ui sync` compares the contract with the repo and the baseline with live debt. It discovers
routes from Next.js App Router (`app/**/page.*`, `src/app`, `apps/*/app`, `apps/*/src/app`; route
groups `(marketing)` and `@slots` stripped, `_private` and `(.)intercepting` folders skipped),
Pages Router (`pages/**`, minus `_app`, `_document`, `_error`, `api/**`) and Expo Router
(`app/**`, minus `_layout`, `+html`, `+not-found`). Dynamic segments (`[id]`, `[...slug]`,
`[[...slug]]`) are tagged and never auto-registered, but they back concrete declared routes
(`/blog/hello` ↔ `blog/[slug]`).

| Drift | Meaning | `--apply` |
| --- | --- | --- |
| `unregistered_route` | static page route missing from `routes[]` (never probed) | registers it (with the most specific matching shell) |
| `stale_route` | declared route with no backing page (only judged when file-system routes exist and `framework` ≠ `html`; routes marked `custom: true` — rewrites, middleware, proxies — are never stale) | removes it **only** if git history shows it was once file-backed; otherwise reports it for a human |
| `stale_token_source` | `tokens.sources` / `dtcg_sources` / `css_output` entry matching no files | removes / clears it |
| `stale_shell_file` | shell whose `file` is gone | removes it (and route references to it) |
| `empty_art_slot` | path-pattern art slot matching no files | removes it |
| `expired_ui_crutch` | `crutches[]`, `art_slots[].review_after` or `rules.<code>.review_after` is before today (UTC) | never — a human re-justifies or removes it |
| `baseline_shrink` / `baseline_graduate` | live findings dropped below the baseline (or to zero) | tightens the baseline / deletes it |

Modes: default **preview** (exit `0`), `--check` (exit `1` on any drift — use in CI), `--apply`
(edits via `yaml.parseDocument`, so comments, ordering and every custom `tokens`, `shells`,
`budgets`, `rules`, `ignore`, `probe`, `crutches` value survive; validated and written atomically;
exits `1` only if non-fixable drift such as expired crutches remains; after writing, drift is re-derived
and any remaining fixable item fails the run). Files that fail to parse (`css_parse_error` / `tsx_parse_error`)
keep their baseline entries — a parse error never retires debt. Set `WAYPOST_UI_TODAY=YYYY-MM-DD`
for reproducible date checks. Removing an entry that matched nothing on the **base** commit is reported by the
CI policy floor as `info`, not an error.

`static` surfaces the same growth signals in every report (so `waypost verify` receipts show them)
without failing valid changes: `ui_unregistered_routes` and `ui_baseline_shrink` are `info`
(`warning` with `--strict-sync`), `ui_crutch_expired` is `warning`. Exit code stays `0` when only
advisories exist.

### `probe` picture sharpness

A picture is blurry when it has fewer pixels than the screen uses to draw it, and that depends on the screen.
For each route the probe opens a large laptop, a monitor and a phone, in every color scheme you ask for. It scrolls
down the page and along every box in it that scrolls and holds a picture, in steps no longer than what shows at once.
At each stop it waits a few seconds for pictures that are still loading, fading in or growing, and it
compares every `<img>`, `<video>`, poster, `<canvas>` and CSS background (also in open shadow roots) with its
largest size on screen × density × zoom. It reports each picture once, at its worst:

```text
WARN  sharpness_image  app/play/page.tsx
      [/play] Image /arcade/runner.webp (img.card) is clearly blurry: stretched 2.54x at 1728x1117@2.
      It has 960×540 pixels and needs 2436×1371. Export it 2437px wide from a sharp original, or show it smaller.
```

- Real pixels are read from the file. `naturalWidth` is not enough, because the browser corrects it for `srcset`.
  `object-fit`, `background-size`, CSS transforms and scenes that grow while scrolling are followed.
- `sharpness_image`, `sharpness_video` and `sharpness_canvas` mean too few pixels. `sharpness_sizes` means a larger
  file exists in `srcset`, but `sizes` told the browser to take a smaller one. A `srcset` of densities (`2x`) has
  the same problem on a normal screen with a large box, and the message then advises widths. `sharpness_unmeasured`
  (info) lists pictures that failed or could not be read, and each page or box the probe did not reach the end of
  (after 80 stops, 60 in a box). A clean report without it means everything the probe came across was measured. The
  others are warnings; set `rules: { sharpness_image: error }` to make them block.
- `max_stretch: 1.25` lets a picture be slightly under, which nobody sees. From 2x the message says "clearly blurry".
- `max_density: 2` means a 3x phone asks for 2x files. More is not visible at reading distance.
- Say what your product needs with `zoom`: a map people enlarge, a drawing the camera moves into, a photo with a
  lightbox. `{ selector: ".map img", factor: 2 }` asks those pictures for twice the pixels. A screen such as
  `"1728x1117@2 zoom 150%"` opens the page the way a person sees it after zooming in the browser.
- `min_size` is in CSS pixels, after `zoom`. Selectors in `zoom` and `ignore` also match what is inside: for a web
  component, name its host (`.map`), because a selector cannot reach from the page into a shadow root (`.map img`).
- Not reported: SVG, pixel art (`image-rendering: pixelated`), repeated tiles, pictures under `min_size`, small
  `data:` images and files that only hold the place for another one, and layers that are blurred or almost
  transparent. With `--only sharpness` the probe counts the pictures that never became visible.
- Not covered: what needs a click, a hover or an arrow button to appear, pages that replace scrolling with their own
  wheel handling, iframes, `::before`/`::after` and `data:` backgrounds, SVG `<image>`, and a large file that was
  enlarged from a small one. Open those by hand.

### `probe` runtime scale, themes and auth

- `budgets.max_dom_nodes` (default 2500) → `dom_node_budget_exceeded`, naming the largest repeated
  sibling groups (e.g. `3000× div.marker in div.map`) so unpaginated lists/maps are obvious.
- `budgets.max_transfer_kb` (default 600) → `transfer_budget_exceeded`: the HTML document + script +
  stylesheet bytes of a fresh (uncached) route load, measured from Playwright `response` events, with
  the largest responses listed. Set either budget to `0` to disable it.
- `--storage-state auth.json` loads a Playwright `storageState` (cookies/localStorage) for
  auth-gated routes. Any navigation that lands on a different path (`/dashboard` → `/login`) emits
  `route_redirected` (warning) and skips audits, so the login page is never reported as `/dashboard`.
- `--color-schemes light,dark` runs every route × viewport under each scheme
  (`colorScheme` + `page.emulateMedia`), labelling findings/captures with the scheme.
  `color_scheme_mismatch` (warning) flags a `data-theme`/`.dark`/`.light` marker contradicting the
  emulated preference; `color_scheme_unresponsive` (info) notes pages that look identical in both.

### `upgrade` (zero-LLM maintenance)

Dry-run by default (prints a reviewable plan, writes nothing); `--apply` executes. With no scope flag it runs `--contract`.

- `--contract` refreshes `ui/contract.v1.yaml` to the current v1 schema with `yaml.parseDocument`:
  adds missing fields/budget defaults, normalises `schema_version: "1"` and legacy key spellings, and
  keeps every comment and user value (`tokens`, `art_slots`, `shells`, `budgets`, `rules`, `ignore`,
  `routes`, `probe`). The result must re-parse cleanly before it is written atomically.
- `--deps` runs `npm outdated --json` in the web package (auto-detects e.g. `apps/web`) and groups
  updates into `patch` / `minor` / `major` (caret semantics: `0.x` minors count as major). `--apply`
  installs only safe patch/minor targets for UI/verification packages (`--all-deps` widens this),
  then re-runs `waypost-ui static`; any new error, install failure or failing `--verify-script`
  restores `package.json` and the lockfile byte-for-byte and exits `1`. Majors are never applied.
  Uncommitted manifest/lockfile changes block `--apply` unless `--allow-dirty`.
- `--self` does the same for waypost-ui's own dependencies; on a source checkout `--apply` runs
  `npm run build` + `npm test` (and `playwright install chromium` if Playwright moved) and rolls back on failure.

This repo also ships `.github/dependabot.yml` (weekly grouped minor/patch PRs for npm and GitHub Actions).

### Static finding codes

`css_raw_color`, `css_strict_value`, `css_gradient`, `html_inline_style_color`, `tsx_inline_style_color`, `rn_stylesheet_color`,
`tw_arbitrary_color` (error) · `tw_arbitrary_spacing`, `tw_arbitrary_font_size`, `shell_duplicate_heading`
(warning) · `shell_chrome_outside_shell` (error) · `design_md_<rule>` · `dtcg_invalid`, `dtcg_css_stale`,
`dtcg_css_output_missing`, `dtcg_source_rejected` · `css_parse_error`, `tsx_parse_error` (warning) · `policy_floor_*` · `baseline_*` ·
`static_unsupported_files` (info) ·
sync advisories `ui_unregistered_routes`, `ui_baseline_shrink` (info) and `ui_crutch_expired` (warning).
Override any of them via `rules:`.

Probe codes include `layout_*`, `target_size_small`, `focus_*`, `a11y_*`, `census_*_over_budget`, `sharpness_*`,
`dom_node_budget_exceeded`, `transfer_budget_exceeded`, `route_redirected`, `color_scheme_*`,
`probe_http_error`, `probe_navigation_failed`, `probe_zero_coverage` (every requested route redirected/failed:
nothing was audited), `probe_failed` (browser launch, context, capture or contact-sheet failure),
`probe_invalid_option`. Reports are bounded to 1000 findings / 256 KiB (`report_truncated` summarises the
rest and is an `error` whenever an error was omitted); finding paths are always repo-relative POSIX.

### Baseline ratchet

`.waypost-ui.baseline.json` holds sorted `{ code, path, fingerprint, count }` entries. Fingerprints
hash the code, file and semantic key (e.g. `color:#333`), **never line numbers**, so unrelated edits
don't churn it. A normal run fails on any new fingerprint or a count above its allowance, and adds
an `info` advisory (`ui_baseline_shrink`, formerly the `baseline_shrinkable` warning) when debt went
down — `waypost-ui sync --apply` tightens it, or deletes the file once it reaches zero. `--update-baseline` writes the first baseline or shrinks
entries; it never adds new debt unless you also pass `--accept-new` (an explicit, reviewable diff).

### CI policy floor

With `--base-ref origin/main` (or `WAYPOST_BASE_SHA`, which Waypost CI exports, or the legacy
`WAYPOST_BASE_REF`), the contract and baseline are compared with the base commit. Each of these is an
`error`: removing a token source, shell, or probed route/viewport that was live **on the base tree**;
narrowing a shell (`file`, `routes`, `owns_heading`); loosening budgets (`0` on `max_dom_nodes` /
`max_transfer_kb` means *disabled*, so setting it is loosening) or `probe.max_focus_steps`; asking less of pictures (`probe.sharpness`); lowering any
rule's **effective** severity (default + override — deleting a stricter override counts); turning off
`forbid_gradients` or a strict property; scope expansion (new `ignore` globs, `art_slots`,
`probe.art_selectors`, token-exempt files, `framework` / `design_md` changes); growing any baseline
allowance (the **base** baseline is the ratchet cap); and an unreadable or malformed base contract
(fail closed). `--allow-floor-override` downgrades floor errors to warnings for an intentional, reviewed change.

## Waypost integration

### Getting started with Waypost 0.6

Run `waypost prepare` to see the plan without writing files. Add `--ui on` before a project has a manifest.
On a new project, applying the plan also initializes Waypost. Existing projects keep their own policy.

| Unified command | UI setup it requests | Use it for |
| --- | --- | --- |
| `waypost prepare --apply` | `waypost-ui init --with-design-docs` when UI is detected | Apps, tools, dashboards |
| `waypost prepare --apply --ui on --story` | `waypost-ui init --story` | Narrative sites, brand pages, games |

Waypost preserves existing briefs. Run `waypost ui proto new <name>` or `waypost ui probe --url <url>`
through the same entry point. You can also use `waypost-ui` independently.

### Reports and checks

Every command that produces findings writes the strict Waypost report when `--report <path>` is
given **or** `WAYPOST_REPORT_PATH` is set (Waypost ≥ 0.4 sets it), including on failure:

```json
{
  "schema_version": "1",
  "findings": [
    { "code": "css_raw_color", "severity": "error", "message": "Raw color #333 in `color`. Use a token …", "path": "src/components/card.css", "line": 2 }
  ]
}
```

`severity` is `error | warning | info`, `path` is repo-relative with forward slashes, `line` is a
positive integer or omitted. Suggested `.waypost.yaml` check (printed by `init`):

```yaml
checks:
  - id: ui-static
    command: "waypost-ui static"
    report: ".waypost/ui-static.findings.json"
    paths: ["src/**", "app/**", "apps/**", "**/*.html", "ui/**", ".waypost-ui.baseline.json"]
    required: true
    requires_bin: "waypost-ui"
    timeout_seconds: 300
```

`sync` prints its own drift summary (`--format json` → `{ mode, discovered, drift, applied, ok }`)
rather than a findings report; its growth signals reach Waypost receipts through the `static`
advisories above. Gate drift in CI with an extra step: `waypost-ui sync --check`.

## Agent workflow (with `agent-browser` / T3 preview)

waypost-ui is the deterministic half of a visual loop; an interactive browser agent is the exploratory half.

1. **Explore** — `waypost-ui proto new checkout --fixture fixtures/checkout.json` → edit `design/explore/checkout.html` (tokens linked live).
   Preview it in T3 `html_render`, or open it with `agent-browser open file://$PWD/design/explore/checkout.html`.
2. **Shoot** — `waypost-ui proto shoot design/explore/checkout.html` → desktop + mobile PNGs, overflow and
   contrast findings, and one contact sheet to hand a reviewer or vision model.
3. **Build** — implement in product code; `waypost-ui static` keeps tokens, shells and Tailwind honest.
4. **Probe** — with the dev server running: `waypost-ui probe --url http://localhost:3000 --sheet .waypost-ui/sheet.png`.
   Read the report first, then look at the single sheet image instead of N screenshots.
5. **Drill in** — use `agent-browser` (or Playwright MCP) only for what the report can't settle: reproduce an
   interaction (`agent-browser open <url>`, `agent-browser snapshot -i`, `agent-browser click @e3`), then re-run
   `probe` to confirm the fix deterministically. `.waypost-ui/probe/*.aria.yml` gives the agent an ARIA map
   without spending tokens on a fresh snapshot.

## Built on

[Playwright](https://playwright.dev) · [@axe-core/playwright](https://github.com/dequelabs/axe-core-npm) ·
[PostCSS](https://postcss.org) · [postcss-value-parser](https://github.com/TrySound/postcss-value-parser) ·
[Stylelint](https://stylelint.io) · [stylelint-declaration-strict-value](https://github.com/AndyOGo/stylelint-declaration-strict-value) ·
[ts-morph](https://ts-morph.com) · [Style Dictionary](https://styledictionary.com) ·
[@google/design.md](https://github.com/google-labs-code/design.md) · [sharp](https://sharp.pixelplumbing.com) ·
[yaml](https://eemeli.org/yaml) · [fast-glob](https://github.com/mrmlnc/fast-glob) · [commander](https://github.com/tj/commander.js)

## Development

```sh
npm install
npm run typecheck && npm test && npm run build
```

MIT © waypost-ui contributors
