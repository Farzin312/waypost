# waypost-ui

Deterministic, **LLM-free** UI quality gate for agent-built (and human-built) front ends.
It checks *discipline*, never *taste*: no house palette, no mandated layout or component
library. Bespoke visuals stay 100% free through `art_slots`.

- **`static`** — raw colors outside tokens (CSS via PostCSS + Stylelint, TS/TSX via ts-morph AST),
  Tailwind arbitrary values, page routes re-creating shell `<header>`/`<nav>` chrome, `DESIGN.md`
  lint (`@google/design.md`), W3C DTCG → CSS parity (Style Dictionary), per-finding baseline
  ratchet, and a CI base-branch policy floor.
- **`probe`** — real headless Chromium (Playwright) + axe-core: horizontal overflow, clipped
  text, overlapping controls, target size, obscured/invisible focus, WCAG 2.2 AA, and a
  computed-style census (colors / font sizes / radii) against budgets. Captures screenshots,
  ARIA snapshots and a contact sheet.
- **`sheet`** — stitches PNGs into one labelled contact sheet (sharp), so a human or a vision
  model reviews every route × viewport in a single image.
- **`proto`** — single-file HTML explorations wired to your live tokens, plus a shooter.
- **`init`** — inspects the repo and writes `ui/contract.v1.yaml`.

Zero API keys, zero network calls besides the pages you probe. Same input → same output.

## Install

```sh
npm install -g waypost-ui          # or: npm install -g /path/to/waypost-ui
npx playwright install chromium    # once, for probe / proto shoot
waypost-ui --help
```

Node ≥ 20.

## Quick start

```sh
waypost-ui init                          # writes ui/contract.v1.yaml (never overwrites without --force)
waypost-ui static --update-baseline      # snapshot existing debt into .waypost-ui.baseline.json
waypost-ui static                        # fails only on NEW findings
waypost-ui probe --url http://localhost:3000 --sheet .waypost-ui/sheet.png
```

## The contract (`ui/contract.v1.yaml`)

```yaml
schema_version: "1"
framework: nextjs            # nextjs | expo | vite | react | html | unknown
tokens:
  sources: [src/styles/tokens.css]   # raw values are allowed here
  dtcg_sources: []                    # optional W3C DTCG *.tokens.json
  css_output: ""                      # optional generated CSS checked for parity
art_slots:                   # globs, directories, or component names: raw visuals allowed
  - "src/components/sims/**"
  - HeroArt
shells:
  - { id: app-shell, file: src/components/ShellFrame.tsx, routes: ["/**"], owns_heading: false }
budgets:
  max_rendered_colors: 32
  max_font_sizes: 10
  max_radii: 8
  min_touch_target_px: 44
  min_desktop_target_px: 24
routes:
  - { path: "/", shell: app-shell, viewports: ["1440x900", "390x844"] }
baseline: .waypost-ui.baseline.json
# optional:
# forbid_gradients: true
# rules: { tw_arbitrary_spacing: off, css_strict_value: warning }   # per-code severity / off
# ignore: ["src/legacy/**"]
# css: { strict_properties: ["/color$/", "fill", "stroke"] }        # stylelint-declaration-strict-value
# design_md: DESIGN.md
# probe: { base_url: "http://localhost:3000", art_selectors: [".hero-canvas"], max_focus_steps: 15 }
```

### Escape hatches (non-constricting by design)

| Need | How |
| --- | --- |
| A whole folder/file is bespoke art | add a glob or directory to `art_slots` |
| A component is bespoke art | add its name (`HeroArt`) to `art_slots`, or put `data-waypost-art` on the JSX element |
| A region inside a file | `/* waypost-ui-art:start */ … /* waypost-ui-art:end */` |
| One line | `// waypost-ui-ignore-next-line [code]` or `waypost-ui-ignore-line` |
| A whole file | `waypost-ui-ignore-file` comment |
| Page-local nav that isn't app chrome | wrap in `<article>`/`<section>`, or add `data-waypost-allow` |
| Runtime art (canvas, sims) | `data-waypost-art` or `probe.art_selectors` — excluded from census and axe |

## Commands

```text
waypost-ui init   [--dir .] [--force] [--with-design-docs]
waypost-ui static [--dir .] [--contract ui/contract.v1.yaml] [--base-ref <ref>] [--update-baseline]
                  [--accept-new] [--allow-floor-override] [--report <path>] [--format text|json]
waypost-ui probe  [--dir .] [--contract …] [--url <baseUrl>] [--routes /,/app] [--viewports 1440x900,390x844]
                  [--sheet <out.png>] [--out-dir <dir>] [--report <path>] [--format text|json]
waypost-ui sheet  --inputs <globOrDir> --out <out.png> [--columns N] [--title <text>]
waypost-ui proto new <name> [--dir .] [--tokens <cssPath>] [--force]
waypost-ui proto shoot <htmlPath> [--viewports …] [--out <dir>] [--sheet <out.png>] [--report <path>]
```

Exit codes: `0` no error findings · `1` error findings · `2` usage/config problem (report still written).

### Static finding codes

`css_raw_color`, `css_strict_value`, `css_gradient`, `tsx_inline_style_color`, `rn_stylesheet_color`,
`tw_arbitrary_color` (error) · `tw_arbitrary_spacing`, `tw_arbitrary_font_size`, `shell_duplicate_heading`
(warning) · `shell_chrome_outside_shell` (error) · `design_md_<rule>` · `dtcg_invalid`, `dtcg_css_stale`,
`dtcg_css_output_missing` · `policy_floor_*` · `baseline_*`. Override any of them via `rules:`.

### Baseline ratchet

`.waypost-ui.baseline.json` holds sorted `{ code, path, fingerprint, count }` entries. Fingerprints
hash the code, file and semantic key (e.g. `color:#333`), **never line numbers**, so unrelated edits
don't churn it. A normal run fails on any new fingerprint or a count above its allowance, and warns
(`baseline_shrinkable`) when debt went down. `--update-baseline` writes the first baseline or shrinks
entries; it never adds new debt unless you also pass `--accept-new` (an explicit, reviewable diff).

### CI policy floor

With `--base-ref origin/main` (or `WAYPOST_BASE_REF`), the contract and baseline are compared with
`git show <ref>:…`. Removing `tokens.sources` or `shells`, loosening budgets/rules, turning off
`forbid_gradients`, or growing any baseline allowance is an `error`; the **base** baseline is the
ratchet cap. New `art_slots` are legitimate and surface as `info` for reviewers.
`--allow-floor-override` downgrades floor errors to warnings for an intentional, reviewed change.

## Waypost integration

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
    paths: ["src/**", "app/**", "apps/**", "ui/**", ".waypost-ui.baseline.json"]
    required: true
    requires_bin: "waypost-ui"
    timeout_seconds: 300
```

## Agent workflow (with `agent-browser` / T3 preview)

waypost-ui is the deterministic half of a visual loop; an interactive browser agent is the exploratory half.

1. **Explore** — `waypost-ui proto new checkout` → edit `design/explore/checkout.html` (tokens linked live).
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
