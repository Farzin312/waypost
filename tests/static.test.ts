import fs from "node:fs";
import path from "node:path";
import { describe, expect, it } from "vitest";
import { assertWaypostReport, commitAll, git, initGit, makeRepo, readJson, runCli, writeFiles, type ReportJson } from "./helpers.js";

const CONTRACT = `schema_version: "1"
framework: nextjs
tokens:
  sources:
    - src/styles/tokens.css
  dtcg_sources: []
  css_output: ""
art_slots:
  - "src/art/**"
  - HeroArt
shells:
  - id: app-shell
    file: src/components/AppShell.tsx
    routes: ["/**"]
    owns_heading: false
budgets:
  max_rendered_colors: 32
  max_font_sizes: 10
  max_radii: 8
  min_touch_target_px: 44
  min_desktop_target_px: 24
routes: []
baseline: .waypost-ui.baseline.json
`;

const FILES: Record<string, string> = {
  "package.json": JSON.stringify({ name: "fixture", dependencies: { next: "15.0.0", react: "19.0.0" } }),
  "ui/contract.v1.yaml": CONTRACT,
  "src/styles/tokens.css": ":root {\n  --brand: #ff0000;\n  --ok: oklch(0.7 0.1 120);\n}\n",
  "src/components/card.css": [
    ".card {",
    "  color: #333;", // 2
    "  background: oklch(0.9 0.02 250);", // 3
    "  border-color: var(--brand);",
    "  fill: currentColor;",
    "  outline-color: transparent;",
    "  box-shadow: 0 0 2px rgba(0, 0, 0, 0.2);", // 7
    "}",
    ".x { color: red; }", // 9
    "/* waypost-ui-ignore-next-line */",
    ".y { color: #010101; }",
    ".z { background: linear-gradient(red, blue); }",
    "",
  ].join("\n"),
  "src/art/hero.css": ".hero { background: #123456; color: hotpink; }\n",
  "src/components/Button.tsx": [
    "export function Button() {",
    "  return (",
    '    <button style={{ color: "#fff", backgroundColor: "rgb(0 0 0)", padding: 4, borderColor: "var(--brand)" }}', // 3
    '      className="bg-[#ff00aa] p-[13px] text-[13px] text-[var(--x)] hover:border-[oklch(0.5_0.1_20)]">', // 4
    "      Go",
    "    </button>",
    "  );",
    "}",
    "",
  ].join("\n"),
  "src/components/HeroArt.tsx":
    'export function HeroArt() {\n  return <div style={{ color: "#abcdef" }} className="bg-[#000]" />;\n}\n',
  "src/components/Gallery.tsx":
    'export function Gallery() {\n  return <figure data-waypost-art><span style={{ color: "#a1a1a1" }} /></figure>;\n}\n',
  "src/components/Button.test.tsx": 'export const t = <div style={{ color: "#bad" }} className="bg-[#bad]" />;\n',
  "src/native/styles.ts": [
    'import { StyleSheet } from "react-native";',
    "export const styles = StyleSheet.create({",
    "  box: { backgroundColor: '#eee', shadowColor: 'black', padding: 8 },", // 3
    "});",
    "",
  ].join("\n"),
  "src/components/AppShell.tsx": "export function AppShell({ children }) {\n  return <><header><nav>Top</nav></header>{children}</>;\n}\n",
  "src/app/page.tsx": [
    "export default function Home() {",
    "  return (",
    "    <main>",
    "      <nav>Duplicate top nav</nav>", // 4
    "      <article><nav>Table of contents</nav></article>",
    "      <header data-waypost-allow>Hero header</header>",
    "      <header>Masthead inside main is page content (HTML-AAM)</header>",
    "    </main>",
    "  );",
    "}",
    "",
  ].join("\n"),
};

function codes(report: ReportJson, severity?: string): string[] {
  return report.findings.filter((f) => !severity || f.severity === severity).map((f) => f.code);
}

function find(report: ReportJson, code: string, file?: string) {
  return report.findings.filter((f) => f.code === code && (!file || f.path === file));
}

describe("waypost-ui static", () => {
  it("flags raw CSS/TSX/RN colors, Tailwind arbitrary values and page nav chrome; honours art slots, tokens, tests and ignores", () => {
    const dir = makeRepo(FILES);
    const reportPath = path.join(dir, "out/report.json");
    const res = runCli(["static", "--dir", dir], { env: { WAYPOST_REPORT_PATH: reportPath } });
    expect(res.status).toBe(1);
    const report = assertWaypostReport(readJson(reportPath));

    // CSS (postcss + stylelint + stylelint-declaration-strict-value)
    const css = find(report, "css_raw_color", "src/components/card.css");
    expect(css.map((f) => f.line)).toEqual([2, 3, 7]);
    expect(css[0]!.message).toContain("#333");
    expect(css[1]!.message).toContain("oklch(0.9 0.02 250)");
    expect(find(report, "css_strict_value", "src/components/card.css").map((f) => f.line)).toEqual([9]);
    expect(codes(report)).not.toContain("css_gradient"); // forbid_gradients is opt-in

    // TSX inline style + Tailwind arbitrary values (ts-morph AST)
    const inline = find(report, "tsx_inline_style_color", "src/components/Button.tsx");
    expect(inline.map((f) => f.message.match(/color (\S+)/)?.[1])).toEqual(["#fff", "rgb(0"]);
    expect(inline.every((f) => f.line === 3 && f.severity === "error")).toBe(true);
    const twColor = find(report, "tw_arbitrary_color", "src/components/Button.tsx");
    expect(twColor.map((f) => f.message)).toEqual([
      expect.stringContaining("bg-[#ff00aa]"),
      expect.stringContaining("border-[oklch(0.5_0.1_20)]"),
    ]);
    expect(twColor.every((f) => f.line === 4)).toBe(true);
    expect(find(report, "tw_arbitrary_spacing")[0]).toMatchObject({ severity: "warning", line: 4, path: "src/components/Button.tsx" });
    expect(find(report, "tw_arbitrary_font_size")[0]).toMatchObject({ severity: "warning", line: 4 });
    expect(report.findings.some((f) => f.message.includes("text-[var(--x)]"))).toBe(false);

    // React Native StyleSheet.create
    const rn = find(report, "rn_stylesheet_color", "src/native/styles.ts");
    expect(rn.map((f) => f.message)).toEqual([expect.stringContaining("#eee"), expect.stringContaining("black")]);

    // Shell chrome: only the bare <nav> in the page route
    const chrome = find(report, "shell_chrome_outside_shell");
    expect(chrome).toHaveLength(1);
    expect(chrome[0]).toMatchObject({ path: "src/app/page.tsx", line: 4, severity: "error" });

    // Exemptions: token sources, art slot globs, art component names, data-waypost-art, tests, ignore comments
    const paths = new Set(report.findings.map((f) => f.path));
    for (const p of ["src/styles/tokens.css", "src/art/hero.css", "src/components/HeroArt.tsx", "src/components/Gallery.tsx", "src/components/Button.test.tsx", "src/components/AppShell.tsx"]) {
      expect(paths.has(p), p).toBe(false);
    }
    expect(report.findings.some((f) => f.message.includes("#010101"))).toBe(false);

    // Text output + json output agree
    const json = runCli(["static", "--dir", dir, "--format", "json"]);
    expect(json.status).toBe(1);
    expect(JSON.parse(json.stdout)).toEqual(report);
    expect(res.stdout).toContain("waypost-ui static: FAIL");
  });

  it("forbid_gradients, rules overrides and DESIGN.md / DTCG parity checks", () => {
    const dir = makeRepo({
      ...FILES,
      "ui/contract.v1.yaml": CONTRACT.replace(
        "  dtcg_sources: []\n  css_output: \"\"",
        "  dtcg_sources:\n    - tokens/brand.tokens.json\n  css_output: src/styles/generated.css",
      ) + "forbid_gradients: true\nrules:\n  tw_arbitrary_spacing: off\n  css_strict_value: info\n",
      "tokens/brand.tokens.json": JSON.stringify({ color: { $type: "color", brand: { $value: "#ff0000" }, ink: { $value: "{color.brand}" } } }),
      "src/styles/generated.css": ":root {\n  --color-brand: #00ff00;\n}\n",
      "DESIGN.md": '---\nname: Demo\ncolors:\n  primary: "#1A1C1E"\ntypography:\n  body:\n    fontFamily: Inter\n    fontSize: 16px\ncomponents:\n  button:\n    backgroundColor: "{colors.nope}"\n---\n\n## Overview\nHi\n',
    });
    const reportPath = path.join(dir, "r.json");
    const res = runCli(["static", "--dir", dir, "--report", reportPath]);
    expect(res.status).toBe(1);
    const report = assertWaypostReport(readJson(reportPath));
    expect(find(report, "css_gradient")[0]).toMatchObject({ path: "src/components/card.css", line: 12, severity: "error" });
    expect(codes(report)).not.toContain("tw_arbitrary_spacing");
    expect(find(report, "css_strict_value")[0]?.severity).toBe("info");
    const stale = find(report, "dtcg_css_stale")[0];
    expect(stale).toMatchObject({ path: "src/styles/generated.css", severity: "error" });
    expect(stale!.message).toContain("--color-brand is #00ff00, tokens say #ff0000");
    expect(stale!.message).toContain("--color-ink missing");
    const dm = find(report, "design_md_broken_ref")[0];
    expect(dm).toMatchObject({ path: "DESIGN.md", severity: "error" });
    expect(dm!.message).toContain("{colors.nope}");

    // Fix the generated CSS → parity passes
    fs.writeFileSync(path.join(dir, "src/styles/generated.css"), "@theme {\n  --color-brand: #ff0000;\n  --color-ink: #FF0000;\n}\n");
    const fixed = runCli(["static", "--dir", dir, "--report", reportPath]);
    expect(fixed.status).toBe(1);
    expect(codes(readJson(reportPath))).not.toContain("dtcg_css_stale");
  });

  it("per-finding baseline ratchet: initial write, pass, reject new + count increase, warn + shrink on improvement", () => {
    const dir = makeRepo(FILES);
    const baselineFile = path.join(dir, ".waypost-ui.baseline.json");
    const init = runCli(["static", "--dir", dir, "--update-baseline"]);
    expect(init.stderr).toContain("wrote baseline .waypost-ui.baseline.json");
    expect(init.status).toBe(0);
    const baseline = readJson<{ schema_version: string; entries: Array<{ code: string; path: string; fingerprint: string; count: number }> }>(baselineFile);
    expect(baseline.schema_version).toBe("1");
    expect(baseline.entries.length).toBeGreaterThan(8);
    const sorted = [...baseline.entries].sort((a, b) => a.path.localeCompare(b.path) || a.code.localeCompare(b.code) || a.fingerprint.localeCompare(b.fingerprint));
    expect(baseline.entries).toEqual(sorted);
    for (const e of baseline.entries) expect(Object.keys(e).sort()).toEqual(["code", "count", "fingerprint", "path"]);

    const clean = runCli(["static", "--dir", dir, "--format", "json"]);
    expect(clean.status).toBe(0);
    const cleanReport = assertWaypostReport(JSON.parse(clean.stdout));
    expect(codes(cleanReport, "error")).toEqual([]);
    expect(codes(cleanReport)).toContain("baseline_suppressed");

    // Line shifts don't churn fingerprints.
    const cardPath = path.join(dir, "src/components/card.css");
    const card = fs.readFileSync(cardPath, "utf8");
    fs.writeFileSync(cardPath, "/* moved */\n\n" + card);
    expect(runCli(["static", "--dir", dir]).status).toBe(0);

    // New finding → fail.
    fs.writeFileSync(cardPath, card + ".new { color: #abcdef; }\n");
    const newer = runCli(["static", "--dir", dir, "--format", "json"]);
    expect(newer.status).toBe(1);
    const newReport = JSON.parse(newer.stdout) as ReportJson;
    expect(find(newReport, "css_raw_color").map((f) => f.message)).toEqual([expect.stringContaining("#abcdef")]);

    // Count increase of an existing fingerprint → fail with allowance in message.
    fs.writeFileSync(cardPath, card + ".dup { color: #333; }\n");
    const dup = runCli(["static", "--dir", dir, "--format", "json"]);
    expect(dup.status).toBe(1);
    const dupFindings = find(JSON.parse(dup.stdout) as ReportJson, "css_raw_color");
    expect(dupFindings).toHaveLength(2);
    expect(dupFindings[0]!.message).toContain("2 live, baseline allows 1");

    // --update-baseline never silently accepts new debt…
    expect(runCli(["static", "--dir", dir, "--update-baseline"]).status).toBe(1);
    // …unless --accept-new is explicit.
    expect(runCli(["static", "--dir", dir, "--update-baseline", "--accept-new"]).status).toBe(0);

    // Improvement → warning suggests shrinking; --update-baseline shrinks.
    fs.writeFileSync(cardPath, card.replace("  color: #333;\n", "  color: var(--brand);\n"));
    const improved = runCli(["static", "--dir", dir, "--format", "json"]);
    expect(improved.status).toBe(0);
    expect(find(JSON.parse(improved.stdout) as ReportJson, "baseline_shrinkable")[0]?.severity).toBe("warning");
    const before = readJson<{ entries: Array<{ count: number }> }>(baselineFile).entries.reduce((n, e) => n + e.count, 0);
    expect(runCli(["static", "--dir", dir, "--update-baseline"]).stderr).toContain("shrank baseline");
    const after = readJson<{ entries: Array<{ count: number }> }>(baselineFile).entries.reduce((n, e) => n + e.count, 0);
    expect(after).toBe(before - 2);
    const final = runCli(["static", "--dir", dir, "--format", "json"]);
    expect(final.status).toBe(0);
    expect(codes(JSON.parse(final.stdout) as ReportJson)).not.toContain("baseline_shrinkable");
  });

  it("CI --base-ref policy floor rejects silent weakening and baseline expansion", () => {
    const dir = makeRepo(FILES);
    initGit(dir);
    expect(runCli(["static", "--dir", dir, "--update-baseline"]).status).toBe(0);
    commitAll(dir, "base");
    git(dir, "checkout", "-q", "-b", "feature");

    // Weaken: drop the token source + shell, loosen a budget, add an art slot, and baseline new debt.
    const weakened = CONTRACT.replace("    - src/styles/tokens.css\n", "")
      .replace("tokens:\n  sources:\n", "tokens:\n  sources: []\n")
      .replace(/shells:\n(?: {2}.*\n|\s{4}.*\n)+/, "shells: []\n")
      .replace("max_radii: 8", "max_radii: 20")
      .replace('  - HeroArt\n', '  - HeroArt\n  - "src/fx/**"\n');
    writeFiles(dir, {
      "ui/contract.v1.yaml": weakened,
      "src/components/new.css": ".n { color: #424242; }\n",
    });
    expect(runCli(["static", "--dir", dir, "--update-baseline", "--accept-new"]).status).toBe(0);
    commitAll(dir, "weaken");

    const reportPath = path.join(dir, "floor.json");
    const res = runCli(["static", "--dir", dir, "--base-ref", "main", "--report", reportPath]);
    expect(res.status).toBe(1);
    const report = assertWaypostReport(readJson(reportPath));
    expect(find(report, "policy_floor_token_source_removed")[0]).toMatchObject({ severity: "error", path: "ui/contract.v1.yaml" });
    expect(find(report, "policy_floor_shell_removed")[0]?.message).toContain('"app-shell"');
    expect(find(report, "policy_floor_budget_loosened")[0]?.message).toContain("max_radii loosened from 8 to 20");
    expect(find(report, "policy_floor_art_slot_added")[0]?.severity).toBe("info");
    const expanded = find(report, "policy_floor_baseline_expanded");
    expect(expanded.map((f) => f.path)).toContain("src/components/new.css");
    // The base baseline is the ratchet cap: the new raw color still fails even though the candidate baseline allows it.
    expect(find(report, "css_raw_color", "src/components/new.css")[0]?.severity).toBe("error");

    // WAYPOST_BASE_REF env works the same; --allow-floor-override downgrades floor errors to warnings.
    const viaEnv = runCli(["static", "--dir", dir, "--format", "json"], { env: { WAYPOST_BASE_REF: "main" } });
    expect(codes(JSON.parse(viaEnv.stdout) as ReportJson)).toContain("policy_floor_shell_removed");
    const override = runCli(["static", "--dir", dir, "--base-ref", "main", "--allow-floor-override", "--format", "json"]);
    const overrideReport = JSON.parse(override.stdout) as ReportJson;
    expect(codes(overrideReport, "error").filter((c) => c.startsWith("policy_floor"))).toEqual([]);
    expect(codes(overrideReport, "warning")).toContain("policy_floor_shell_removed");

    // Unknown base ref fails closed.
    const missing = runCli(["static", "--dir", dir, "--base-ref", "nope", "--format", "json"]);
    expect(missing.status).toBe(1);
    expect(codes(JSON.parse(missing.stdout) as ReportJson)).toContain("policy_floor_ref_missing");
  });

  it("always writes the WAYPOST_REPORT_PATH report, even for a missing contract", () => {
    const dir = makeRepo({ "src/a.css": ".a { color: #fff; }\n" });
    const reportPath = path.join(dir, ".waypost/ui-static.findings.json");
    const res = runCli(["static", "--dir", dir], { env: { WAYPOST_REPORT_PATH: reportPath } });
    expect(res.status).toBe(2);
    const report = assertWaypostReport(readJson(reportPath));
    expect(report).toEqual({
      schema_version: "1",
      findings: [{ code: "contract_missing", severity: "error", message: expect.stringContaining("waypost-ui init"), path: "ui/contract.v1.yaml" }],
    });

    // A clean project writes an empty findings list and exits 0.
    writeFiles(dir, { "ui/contract.v1.yaml": 'schema_version: "1"\nart_slots: ["src/**"]\n' });
    expect(runCli(["static", "--dir", dir], { env: { WAYPOST_REPORT_PATH: reportPath } }).status).toBe(0);
    expect(readJson(reportPath)).toEqual({ schema_version: "1", findings: [] });
  });
});
