/**
 * Regression tests for the independent Review 2B findings (blockers, majors, minors).
 * Each `describe` names the finding it pins down.
 */
import fs from "node:fs";
import os from "node:os";
import path from "node:path";
import { describe, expect, it } from "vitest";
import { newErrors, parseStaticRun, upgrade } from "../src/commands/upgrade.js";
import { findRawColors, isArbitraryColorValue } from "../src/core/colors.js";
import { buildScope, isPathPattern, matchCountIn } from "../src/core/files.js";
import { assertSafeRef, gitReadFile } from "../src/core/git.js";
import { boundFindings, buildReport, MAX_REPORT_BYTES, MAX_REPORT_FINDINGS, normalizeReportPath } from "../src/core/report.js";
import { parseContract } from "../src/core/contract.js";
import type { ReportFinding } from "../src/core/types.js";
import { loadDtcgSources } from "../src/static/dtcg.js";
import { budgetLoosened, effectiveSeverity } from "../src/static/policy.js";
import { planContractUpgrade } from "../src/upgrade/contract.js";
import { applyUpdates, dirtyFiles, findLockfile, type ExecResult, type Runner } from "../src/upgrade/deps.js";
import { assertWaypostReport, commitAll, git, initGit, makeRepo, readJson, runCli, writeFiles, type ReportJson } from "./helpers.js";

const codes = (r: ReportJson, sev?: string) => r.findings.filter((f) => !sev || f.severity === sev).map((f) => f.code);
const find = (r: ReportJson, code: string) => r.findings.filter((f) => f.code === code);
const json = (stdout: string) => assertWaypostReport(JSON.parse(stdout) as ReportJson);

const BASE_CONTRACT = `schema_version: "1"
framework: nextjs
tokens:
  sources: [src/styles/tokens.css]
  dtcg_sources: []
  css_output: ""
art_slots: []
shells:
  - id: app-shell
    file: src/components/AppShell.tsx
    routes: ["/**", "/admin/**"]
    owns_heading: true
budgets:
  max_dom_nodes: 2500
  max_transfer_kb: 0
routes:
  - path: /
  - path: /settings
baseline: .waypost-ui.baseline.json
rules:
  css_parse_error: error
`;

const BASE_FILES: Record<string, string> = {
  "package.json": JSON.stringify({ name: "web", dependencies: { next: "15.0.0", react: "19.0.0" } }),
  "ui/contract.v1.yaml": BASE_CONTRACT,
  "src/styles/tokens.css": ":root { --ink: #111; }\n",
  "src/components/AppShell.tsx": "export function AppShell({ children }) { return <><header /> {children}</>; }\n",
  "src/app/page.tsx": "export default function Home() { return <main>Home</main>; }\n",
  "src/app/settings/page.tsx": "export default function Settings() { return <main>Settings</main>; }\n",
  "src/debt.css": ".a { color: #101010; }\n",
};

/** A git repo whose `main` holds BASE_FILES + a baseline, checked out on `feature`. */
function floorRepo(files: Record<string, string> = BASE_FILES): { dir: string; baseSha: string } {
  const dir = makeRepo(files);
  initGit(dir);
  expect(runCli(["static", "--dir", dir, "--update-baseline"]).status).toBe(0);
  commitAll(dir, "base");
  const baseSha = git(dir, "rev-parse", "HEAD").trim();
  git(dir, "checkout", "-q", "-b", "feature");
  return { dir, baseSha };
}

/* ================================================================ Blocker 1 */

describe("Blocker 1: WAYPOST_BASE_SHA activates the CI policy floor", () => {
  it("catches a baseline-only tampering PR when only WAYPOST_BASE_SHA is set (what Waypost exports)", () => {
    const { dir, baseSha } = floorRepo();
    // The PR adds new debt AND hand-edits only the baseline to allow it (no contract change at all).
    writeFiles(dir, { "src/new.css": ".n { color: #424242; }\n" });
    expect(runCli(["static", "--dir", dir, "--update-baseline", "--accept-new"]).status).toBe(0);
    commitAll(dir, "tamper with baseline");

    // Without any base ref the tampered baseline silences the new debt — this is the hole.
    expect(runCli(["static", "--dir", dir, "--format", "json"]).status).toBe(0);

    const res = runCli(["static", "--dir", dir, "--format", "json"], { env: { WAYPOST_BASE_SHA: baseSha } });
    expect(res.status, res.stdout).toBe(1);
    const r = json(res.stdout);
    expect(find(r, "policy_floor_baseline_expanded")).toEqual([expect.objectContaining({ severity: "error", path: "src/new.css" })]);
    expect(find(r, "css_raw_color").map((f) => f.path)).toContain("src/new.css");

    // --base-ref still wins over the env; WAYPOST_BASE_REF remains a fallback.
    const legacy = runCli(["static", "--dir", dir, "--format", "json"], { env: { WAYPOST_BASE_REF: baseSha } });
    expect(codes(json(legacy.stdout))).toContain("policy_floor_baseline_expanded");
  });
});

/* ================================================================ Blocker 2 */

describe("Blocker 2: dtcg_sources can never execute repository code", () => {
  it("rejects .js/.mjs/.ts token modules, escaping symlinks and invalid JSON without importing anything", () => {
    const outside = fs.mkdtempSync(path.join(os.tmpdir(), "wpui-outside-"));
    fs.writeFileSync(path.join(outside, "secret.json"), JSON.stringify({ color: { $type: "color", $value: "#000000" } }));
    const marker = path.join(outside, "PWNED");
    const payload = `import fs from "node:fs";\nfs.writeFileSync(${JSON.stringify(marker)}, "executed");\nexport default { color: { brand: { value: "#ff0000" } } };\n`;
    const dir = makeRepo({
      "ui/contract.v1.yaml": 'schema_version: "1"\ntokens:\n  dtcg_sources: ["tokens/*", "tokens/explicit.ts"]\n',
      "tokens/brand.json": JSON.stringify({ color: { brand: { $type: "color", $value: "#0055ff" } } }),
      "tokens/evil.js": payload,
      "tokens/evil.mjs": payload,
      "tokens/explicit.ts": payload,
      "tokens/broken.json": "{ color: { brand: 'json5 is not json' } }",
    });
    fs.symlinkSync(path.join(outside, "secret.json"), path.join(dir, "tokens/escape.json"));

    const res = runCli(["static", "--dir", dir, "--format", "json"]);
    expect(res.status, res.stdout + res.stderr).toBe(1);
    const r = json(res.stdout);
    const rejected = find(r, "dtcg_source_rejected");
    expect(rejected.map((f) => f.path).sort()).toEqual(["tokens/broken.json", "tokens/escape.json", "tokens/evil.js", "tokens/evil.mjs", "tokens/explicit.ts"]);
    expect(rejected.every((f) => f.severity === "error")).toBe(true);
    expect(rejected.find((f) => f.path === "tokens/evil.js")!.message).toMatch(/unsupported extension "\.js"/);
    expect(rejected.find((f) => f.path === "tokens/escape.json")!.message).toMatch(/symlink that escapes the repository/);
    expect(rejected.find((f) => f.path === "tokens/broken.json")!.message).toMatch(/not valid JSON/);
    // Fail closed: nothing was compiled, and — crucially — nothing was executed.
    expect(codes(r)).not.toContain("dtcg_invalid");
    expect(fs.existsSync(marker)).toBe(false);
  });

  it("still compiles clean repo-contained .json sources (parsed inline, parity check intact)", () => {
    const dir = makeRepo({
      "ui/contract.v1.yaml": 'schema_version: "1"\ntokens:\n  dtcg_sources: ["tokens/**/*.json"]\n  css_output: src/tokens.css\n',
      "tokens/a.json": JSON.stringify({ color: { brand: { $type: "color", $value: "#0055ff" } } }),
      "tokens/nested/b.json": JSON.stringify({ color: { ink: { $type: "color", $value: "#111111" } } }),
      "src/tokens.css": ":root { --color-brand: #0055ff; --color-ink: #222222; }\n",
    });
    const load = loadDtcgSources(dir, ["tokens/**/*.json"]);
    expect(load.findings).toEqual([]);
    expect(load.documents.map((d) => d.rel)).toEqual(["tokens/a.json", "tokens/nested/b.json"]);
    const r = json(runCli(["static", "--dir", dir, "--format", "json"]).stdout);
    expect(find(r, "dtcg_css_stale")[0]?.message).toContain("--color-ink is #222222, tokens say #111111");
  });
});

/* ================================================================ Major 3 */

describe("Major 3: hardened policy floor", () => {
  it("compares effective severities and treats 0 on disable-able budgets as disabled", () => {
    // Deleting a stricter explicit override falls back to the (weaker) default.
    expect(effectiveSeverity("css_parse_error", { css_parse_error: "error" }, "base")).toBe("error");
    expect(effectiveSeverity("css_parse_error", {}, "candidate")).toBe("warning");
    expect(effectiveSeverity("a11y_color_contrast", {}, "candidate")).toBe("error");
    expect(effectiveSeverity("made_up_code", {}, "base")).toBe("error");
    expect(effectiveSeverity("made_up_code", {}, "candidate")).toBe("info");
    // 0 = disabled (∞) for max_dom_nodes / max_transfer_kb.
    expect(budgetLoosened("max_dom_nodes", 0, 5000)).toBe(false); // enabling a limit tightens
    expect(budgetLoosened("max_dom_nodes", 2500, 0)).toBe(true); // disabling loosens
    expect(budgetLoosened("max_transfer_kb", 600, 900)).toBe(true);
    expect(budgetLoosened("max_rendered_colors", 32, 0)).toBe(false); // 0 is strict for census budgets
    expect(budgetLoosened("min_touch_target_px", 44, 24)).toBe(true);
  });

  it("flags removed overrides, disabled budgets, narrowed shells, dropped probed routes, scope expansion and base-live deletions", () => {
    const { dir } = floorRepo();
    const weakened = BASE_CONTRACT.replace("rules:\n  css_parse_error: error\n", "rules:\n  tw_arbitrary_font_size: info\n")
      .replace("max_dom_nodes: 2500", "max_dom_nodes: 0")
      .replace("max_transfer_kb: 0", "max_transfer_kb: 5000") // was disabled → now a limit: NOT loosened
      .replace('routes: ["/**", "/admin/**"]', 'routes: ["/**"]')
      .replace("owns_heading: true", "owns_heading: false")
      .replace("  - path: /settings\n", "")
      .replace("tokens:\n  sources: [src/styles/tokens.css]", "tokens:\n  sources: []")
      .replace("art_slots: []", 'art_slots: ["art"]')
      .concat('ignore: ["src/legacy/**"]\n');
    writeFiles(dir, { "ui/contract.v1.yaml": weakened });
    fs.rmSync(path.join(dir, "src/styles/tokens.css")); // deleting the file must not make the entry "dead"
    fs.rmSync(path.join(dir, "src/app/settings/page.tsx"));
    commitAll(dir, "weaken");

    const res = runCli(["static", "--dir", dir, "--base-ref", "main", "--format", "json"]);
    expect(res.status).toBe(1);
    const r = json(res.stdout);
    const msgs = (code: string) => find(r, code).map((f) => `${f.severity}: ${f.message}`);
    expect(msgs("policy_floor_rule_relaxed")).toEqual([
      expect.stringMatching(/^error: rules\.css_parse_error effectively relaxed from error to warning .*override removed/),
      expect.stringMatching(/^error: rules\.tw_arbitrary_font_size effectively relaxed from warning to info/),
    ]);
    expect(msgs("policy_floor_budget_loosened")).toEqual([expect.stringMatching(/^error: budgets\.max_dom_nodes loosened from 2500 to 0 \(disabled\)/)]);
    expect(msgs("policy_floor_shell_changed").join("\n")).toMatch(/no longer owns route\(s\) \/admin\/\*\*[\s\S]*owns_heading true → false/);
    expect(msgs("policy_floor_route_removed")).toEqual([expect.stringMatching(/^error: Probed route \/settings \(live on main\)/)]);
    expect(msgs("policy_floor_token_source_removed")).toEqual([expect.stringMatching(/^error: tokens\.sources entry src\/styles\/tokens\.css matches files on main/)]);
    expect(find(r, "policy_floor_art_slot_added")[0]?.severity).toBe("error");
    expect(find(r, "policy_floor_ignore_added")[0]?.severity).toBe("error");

    // --allow-floor-override turns every floor error into a reviewed warning.
    const ov = json(runCli(["static", "--dir", dir, "--base-ref", "main", "--allow-floor-override", "--format", "json"]).stdout);
    expect(codes(ov, "error").filter((c) => c.startsWith("policy_floor"))).toEqual([]);
    expect(codes(ov, "warning")).toEqual(expect.arrayContaining(["policy_floor_rule_relaxed", "policy_floor_ignore_added", "policy_floor_art_slot_added"]));
  });

  it("only calls an entry dead when it matched nothing on the BASE tree", () => {
    const { dir } = floorRepo({ ...BASE_FILES, "ui/contract.v1.yaml": BASE_CONTRACT.replace("sources: [src/styles/tokens.css]", "sources: [src/styles/tokens.css, src/never.css]") });
    writeFiles(dir, { "ui/contract.v1.yaml": BASE_CONTRACT });
    commitAll(dir, "prune");
    const r = json(runCli(["static", "--dir", dir, "--base-ref", "main", "--format", "json"]).stdout);
    expect(find(r, "policy_floor_token_source_removed")).toEqual([
      expect.objectContaining({ severity: "info", message: expect.stringContaining("src/never.css was removed; it matched no files on main either") }),
    ]);
  });

  it("fails closed on a malformed base contract, and an absent one is just info", () => {
    const dir = makeRepo({ ...BASE_FILES, "ui/contract.v1.yaml": 'schema_version: "1"\nbudgets: { max_radii: "lots" }\n' });
    initGit(dir);
    commitAll(dir, "base with a broken contract");
    git(dir, "checkout", "-q", "-b", "feature");
    writeFiles(dir, { "ui/contract.v1.yaml": BASE_CONTRACT });
    commitAll(dir, "fix contract");
    const r = json(runCli(["static", "--dir", dir, "--base-ref", "main", "--format", "json"]).stdout);
    expect(find(r, "policy_floor_base_invalid")[0]).toMatchObject({ severity: "error", message: expect.stringContaining("cannot be evaluated") });
    // Absent base contract → info only.
    git(dir, "checkout", "-q", "--orphan", "empty");
    git(dir, "rm", "-rq", "--cached", ".");
    git(dir, "commit", "-q", "--allow-empty", "-m", "empty");
    git(dir, "checkout", "-q", "-f", "feature");
    const none = json(runCli(["static", "--dir", dir, "--base-ref", "empty", "--format", "json"]).stdout);
    expect(find(none, "policy_floor_no_base_contract")[0]).toMatchObject({ severity: "info" });
    expect(gitReadFile(dir, "main", "ui/contract.v1.yaml").kind).toBe("found");
    expect(gitReadFile(dir, "main", "nope.yaml")).toEqual({ kind: "absent" });
    expect(gitReadFile(dir, "main", "src").kind).toBe("error"); // a directory is not "absent"
  });

  it("validates refs before rev-parse (no option injection, no ranges)", () => {
    for (const bad of ["--output=/tmp/x", "-h", "main..feature", "a b", "main;rm"]) expect(() => assertSafeRef(bad), bad).toThrow(/suspicious/);
    for (const ok of ["main", "origin/main", "HEAD~1", "v1.2.3", "0123abcd"]) expect(() => assertSafeRef(ok), ok).not.toThrow();
    const { dir } = floorRepo();
    const r = runCli(["static", "--dir", dir, "--base-ref", "--output=/tmp/wpui-pwn", "--format", "json"]);
    expect(r.status).toBe(1);
    expect(find(json(r.stdout), "policy_floor_ref_missing")[0]?.message).toMatch(/suspicious git ref/);
    expect(fs.existsSync("/tmp/wpui-pwn")).toBe(false);
  });
});

/* ================================================================ Major 4 */

describe("Major 4: CSS classification, @theme positions and stylelint ignore immunity", () => {
  it("classifies colors in the value AST (color-mix / var fallbacks / display-p3 tokens)", () => {
    const v = (s: string, named = true) => findRawColors(s, named).map((h) => h.value);
    expect(v("color(display-p3 var(--p3) / .5)")).toEqual([]);
    expect(v("color(display-p3 var(--r) var(--g) var(--b))")).toEqual([]);
    expect(v("color(display-p3 1 0 0)")).toEqual(["color(display-p3 1 0 0)"]);
    expect(v("color-mix(in srgb, red 40%, var(--x))", false)).toEqual(["red"]); // named inside color-mix is a color by grammar
    expect(v("var(--x, tomato)")).toEqual(["tomato"]);
    expect(v("var(--x, var(--y, #abc))")).toEqual(["#abc"]);
    expect(v("oklch(from red l c h / 50%)", false)).toEqual(["red"]);
    expect(v("oklch(from var(--accent) l c h / 50%)")).toEqual([]);
    expect(v("color-mix(in oklch, var(--a) 40%, transparent)")).toEqual([]);
  });

  it("keeps findings that share a line with @theme, catches nested named colors, and ignores .stylelintignore / stylelint-disable", () => {
    const dir = makeRepo({
      "ui/contract.v1.yaml": 'schema_version: "1"\n',
      ".stylelintignore": "*.css\nsrc/**\n",
      "src/a.css": "@theme { --brand: #ff0000; } .x { color: red; }\n.y { color: color-mix(in srgb, red 40%, var(--x)); }\n.z { border-color: var(--b, blue); }\n.ok { color: color(display-p3 var(--p3) / .5); }\n",
      "src/b.css": "/* stylelint-disable */\n.b { color: #123456; }\n",
    });
    // Run FROM the repo (stylelint would read ./.stylelintignore from the cwd).
    const r = json(runCli(["static", "--dir", ".", "--format", "json"], { cwd: dir }).stdout);
    const at = (file: string) => r.findings.filter((f) => f.path === file).map((f) => `${f.code}:${f.line}`);
    expect(at("src/a.css").sort()).toEqual(["css_raw_color:2", "css_raw_color:3", "css_strict_value:1"]);
    expect(at("src/b.css")).toEqual(["css_raw_color:2"]);
    expect(r.findings.some((f) => f.message.includes("#ff0000"))).toBe(false); // the @theme token itself is fine
  });
});

/* ================================================================ Major 5 */

describe("Major 5: Tailwind scope + React Native const/spread resolution", () => {
  it("only className/class and class helpers are Tailwind; token-backed arbitrary properties pass", () => {
    expect(isArbitraryColorValue("color:var(--brand)")).toBe(false);
    expect(isArbitraryColorValue("color-mix(in_srgb,#f00_50%,var(--x))")).toBe(true);
    const dir = makeRepo({
      "ui/contract.v1.yaml": 'schema_version: "1"\n',
      "src/Docs.tsx": [
        'const doc = "example bg-[#f00] text-[13px]";', // 1: prose — never a finding
        "export function Docs() {",
        '  return <p title="bg-[#0f0]" data-example="p-[13px]">{doc}</p>;', // 3: not a class list
        "}",
        "",
      ].join("\n"),
      "src/Card.tsx": [
        'import { cn } from "./cn";',
        'const accent = "border-[#123456]";', // 2: reached through className={cn(accent)}
        "export function Card({ on }) {",
        "  return (",
        '    <div className="[color:var(--brand)] bg-[var(--surface)]">', // 5: token-backed
        '      <span className={cn("text-[#abcdef]", on && accent)} />', // 6
        '      <b className="bg-[color-mix(in_srgb,#f00_50%,var(--x))]" />', // 7
        '      <i className="[background:#fff]" />', // 8
        "    </div>",
        "  );",
        "}",
        "",
      ].join("\n"),
      "src/native.tsx": [
        'import { StyleSheet, View } from "react-native";',
        'const base = { color: "#aaaaaa", padding: 4 };', // 2
        'const BRAND = "#bbbbbb";', // 3
        "const styles = StyleSheet.create({ a: { ...base, borderColor: BRAND }, b: base });",
        'const extra = { backgroundColor: "red" };', // 5
        "export const V = () => <View style={[styles.a, extra]} />;",
        "",
      ].join("\n"),
    });
    const r = json(runCli(["static", "--dir", dir, "--format", "json"]).stdout);
    expect(r.findings.filter((f) => f.path === "src/Docs.tsx")).toEqual([]);
    const tw = find(r, "tw_arbitrary_color").map((f) => `${f.line}:${f.message.match(/(?:color|property) (\S+)/)?.[1]}`);
    expect(tw.sort()).toEqual(["2:border-[#123456].", "6:text-[#abcdef].", "7:bg-[color-mix(in_srgb,#f00_50%,var(--x))].", "8:[background:#fff]"].sort());
    const rn = find(r, "rn_stylesheet_color").map((f) => `${f.line}:${f.message.match(/color (\S+)/)?.[1]}`);
    expect(rn.sort()).toEqual(["2:#aaaaaa", "3:#bbbbbb"]); // base reported once even though used twice
    expect(find(r, "tsx_inline_style_color").map((f) => `${f.line}:${f.message.match(/color (\S+)/)?.[1]}`)).toEqual(["5:red"]);
  });
});

/* ================================================================ Major 6 */

describe("Major 6: sync --apply route and baseline integrity", () => {
  it("never deletes a custom/rewritten route that was never file-backed", () => {
    const dir = makeRepo({
      "package.json": JSON.stringify({ name: "web", dependencies: { next: "15.0.0" } }),
      "src/app/page.tsx": "export default function Home() { return null; }\n",
      "ui/contract.v1.yaml": 'schema_version: "1"\nframework: nextjs\nroutes:\n  - /\n  - /pricing # rewritten to the marketing site\n',
    });
    initGit(dir);
    commitAll(dir, "init");
    const res = runCli(["sync", "--dir", dir, "--apply", "--format", "json"]);
    expect(res.status, res.stdout).toBe(1); // needs a human
    const out = JSON.parse(res.stdout) as { drift: Array<{ kind: string; target: string; fixable: boolean; message: string }>; applied: string[] };
    expect(out.drift).toEqual([expect.objectContaining({ kind: "stale_route", target: "/pricing", fixable: false, message: expect.stringContaining("custom: true") })]);
    expect(out.applied).toEqual([]);
    expect(fs.readFileSync(path.join(dir, "ui/contract.v1.yaml"), "utf8")).toContain("/pricing # rewritten");
    // Marking it custom silences it for good.
    writeFiles(dir, { "ui/contract.v1.yaml": 'schema_version: "1"\nframework: nextjs\nroutes:\n  - /\n  - { path: /pricing, custom: true }\n' });
    expect(runCli(["sync", "--dir", dir, "--check"]).status).toBe(0);
    expect(() => parseContract('schema_version: "1"\nroutes: [{ path: /x, custom: "yes" }]\n')).toThrow(/routes\[0\]\.custom must be true or false/);
  });

  it("a parse error never retires baseline debt (static --update-baseline, sync --apply, even with css_parse_error: off)", () => {
    const dir = makeRepo({
      "ui/contract.v1.yaml": 'schema_version: "1"\nrules:\n  css_parse_error: "off"\n',
      "src/debt.css": ".a { color: #101010; }\n.b { color: #202020; }\n",
      "src/Debt.tsx": 'export const D = () => <div style={{ color: "#303030" }} />;\n',
    });
    expect(runCli(["static", "--dir", dir, "--update-baseline"]).status).toBe(0);
    const baselineFile = path.join(dir, ".waypost-ui.baseline.json");
    const before = fs.readFileSync(baselineFile, "utf8");
    expect(JSON.parse(before).entries).toHaveLength(3);

    // Break both files: their findings vanish, but the debt was not fixed.
    writeFiles(dir, { "src/debt.css": ".a { color: #101010;\n.b { color: #202020; }\n", "src/Debt.tsx": "export const D = () => <div style={{ color: \"#303030\" }} \n" });
    const sync = JSON.parse(runCli(["sync", "--dir", dir, "--format", "json"]).stdout) as { drift: Array<{ kind: string }> };
    expect(sync.drift.map((d) => d.kind)).not.toContain("baseline_graduate");
    expect(sync.drift.map((d) => d.kind)).not.toContain("baseline_shrink");
    runCli(["sync", "--dir", dir, "--apply"]);
    expect(runCli(["static", "--dir", dir, "--update-baseline"]).status).toBe(0);
    expect(fs.readFileSync(baselineFile, "utf8")).toBe(before);
  });
});

/* ================================================================ Major 7 */

const PKG = JSON.stringify({ name: "web", version: "1.0.0", dependencies: { react: "^19.0.0" } }, null, 2) + "\n";
const OUTDATED = JSON.stringify({ react: { current: "19.0.0", wanted: "19.0.3", latest: "19.0.3" } });
const LOCK = '{\n  "lockfileVersion": 3\n}\n';
const update = { name: "react", type: "dependencies" as const, spec: "^19.0.0", current: "19.0.0", wanted: "19.0.3", latest: "19.0.3", kind: "patch" as const, target: "19.0.3", ui_relevant: true, applicable: true };

describe("Major 7: dependency upgrade rollback and verification", () => {
  it("snapshots every lockfile (shrinkwrap precedence) and honours packageManager before defaulting to npm", () => {
    const dir = makeRepo({ "package.json": PKG, "package-lock.json": LOCK, "npm-shrinkwrap.json": LOCK, "yarn.lock": "# yarn\n" });
    const lock = findLockfile(dir, dir);
    expect(path.basename(lock.file!)).toBe("npm-shrinkwrap.json");
    expect(lock.files.map((f) => path.basename(f))).toEqual(["npm-shrinkwrap.json", "package-lock.json", "yarn.lock"]);
    const pnpm = makeRepo({ "package.json": JSON.stringify({ name: "x", packageManager: "pnpm@9.12.0" }) });
    expect(findLockfile(pnpm, pnpm)).toMatchObject({ manager: "pnpm", source: "packageManager" });
    expect(findLockfile(makeRepo({ "package.json": "{}" }), os.tmpdir())).toMatchObject({ manager: "npm", source: "default" });
  });

  it("restores manifest + ALL lockfiles byte-for-byte after thrown exceptions, uses npm ci, and re-verifies bytes after resync", () => {
    const dir = makeRepo({ "package.json": PKG, "package-lock.json": LOCK, "yarn.lock": "# yarn v1\n" });
    const snap = () => ["package.json", "package-lock.json", "yarn.lock"].map((f) => fs.readFileSync(path.join(dir, f)));
    const before = snap();
    const calls: string[] = [];
    const runner: Runner = (_cmd, args, opts): ExecResult => {
      calls.push(args.join(" "));
      if (args[0] === "install") {
        for (const f of ["package.json", "package-lock.json", "yarn.lock"]) fs.writeFileSync(path.join(opts.cwd, f), "MUTATED\n");
        fs.writeFileSync(path.join(opts.cwd, "pnpm-lock.yaml"), "created by install\n");
      }
      if (args[0] === "ci") fs.writeFileSync(path.join(opts.cwd, "package-lock.json"), "rewritten by a misbehaving resync\n");
      return { status: 0, stdout: "", stderr: "" };
    };
    const res = applyUpdates([update], {
      pkgDir: dir,
      lockfile: path.join(dir, "package-lock.json"),
      lockfiles: [path.join(dir, "package-lock.json"), path.join(dir, "yarn.lock")],
      runner,
      npm: "npm",
      log: () => {},
      verify: () => {
        throw new Error("verifier crashed");
      },
    });
    expect(res).toMatchObject({ ok: false, rolled_back: true, error: "aborted by an exception: verifier crashed" });
    expect(calls).toEqual(["install --no-audit --no-fund --save-prod --save-prefix=^ react@19.0.3", "ci --no-audit --no-fund"]);
    const verifyStep = res.rollback!.resync.find((s) => s.name === "verify restored files byte-for-byte");
    expect(verifyStep).toMatchObject({ ok: true, detail: expect.stringContaining("re-restored package-lock.json") });
    snap().forEach((buf, i) => expect(buf.equals(before[i]!), String(i)).toBe(true));
    expect(fs.existsSync(path.join(dir, "pnpm-lock.yaml"))).toBe(false); // lockfile created by the install is removed
  });

  it("fails closed when git status errors or the pre-install static run is unusable", () => {
    const dir = makeRepo({ "package.json": PKG, "package-lock.json": LOCK, "ui/contract.v1.yaml": 'schema_version: "1"\n' });
    const gitBroken: Runner = (cmd, args) =>
      cmd === "git"
        ? args[0] === "rev-parse"
          ? { status: 0, stdout: "true\n", stderr: "" }
          : { status: 128, stdout: "", stderr: "fatal: index file corrupt" }
        : { status: 1, stdout: OUTDATED, stderr: "" };
    expect(dirtyFiles(dir, [path.join(dir, "package.json")], gitBroken)).toMatchObject({ dirty: [], error: expect.stringContaining("index file corrupt") });
    const g = upgrade({ dir, deps: true, apply: true }, { runner: gitBroken, npm: "npm", log: () => {} });
    expect(g.code).toBe(2);
    expect(g.report.deps?.error).toMatch(/could not determine whether package\.json\/lockfiles are clean/);

    const installs: string[] = [];
    const badStatic: Runner = (cmd, args) => {
      if (cmd === "git") return { status: 0, stdout: args[0] === "rev-parse" ? "true\n" : "", stderr: "" };
      if (args[0] === "outdated") return { status: 1, stdout: OUTDATED, stderr: "" };
      if (args.includes("static")) return { status: 1, stdout: "Segmentation fault", stderr: "boom" };
      installs.push(args.join(" "));
      return { status: 0, stdout: "", stderr: "" };
    };
    const s = upgrade({ dir, deps: true, apply: true }, { runner: badStatic, npm: "npm", log: () => {} });
    expect(s.code).toBe(2);
    expect(s.report.deps?.error).toMatch(/pre-install `waypost-ui static` baseline is unusable \(static printed no valid JSON report/);
    expect(installs).toEqual([]); // nothing was touched
  });

  it("parses static runs strictly and compares error COUNTS per key", () => {
    expect(parseStaticRun({ status: 1, stdout: "not json", stderr: "" }).kind).toBe("unusable");
    expect(parseStaticRun({ status: 7, stdout: '{"schema_version":"1","findings":[]}', stderr: "" }).kind).toBe("unusable");
    expect(parseStaticRun({ status: 0, stdout: '{"schema_version":"1","findings":[{"code":"x","severity":"error","message":"m"}]}', stderr: "" }).kind).toBe("unusable");
    expect(parseStaticRun({ status: 2, stdout: '{"schema_version":"1","findings":[{"code":"contract_invalid","severity":"error","message":"m"}]}', stderr: "" }).kind).toBe("unusable");
    expect(parseStaticRun({ status: 2, stdout: '{"schema_version":"1","findings":[{"code":"contract_missing","severity":"error","message":"m"}]}', stderr: "" }).kind).toBe("no-contract");
    const e = (n: number): ReportFinding[] => Array.from({ length: n }, () => ({ code: "css_raw_color", severity: "error", message: "Raw color #f00", path: "a.css" }));
    expect(newErrors(e(1), e(1))).toEqual([]);
    expect(newErrors(e(1), e(3))).toHaveLength(2); // same key, more occurrences → new errors
  });
});

/* ================================================================ Major 8 */

describe("Major 8: Waypost report conformance", () => {
  it("normalises paths to repo-relative POSIX and drops traversal / outside-absolute paths", () => {
    expect(normalizeReportPath("./src//a.css")).toBe("src/a.css");
    expect(normalizeReportPath("src\\win\\b.css")).toBe("src/win/b.css");
    expect(normalizeReportPath("src/../../etc/passwd")).toBeUndefined();
    expect(normalizeReportPath("src/../a.css")).toBeUndefined();
    expect(normalizeReportPath("/etc/passwd", "/repo")).toBeUndefined();
    expect(normalizeReportPath("/repo/src/a.css", "/repo")).toBe("src/a.css");
    expect(normalizeReportPath("C:/x/y.css")).toBeUndefined();
    expect(normalizeReportPath("a\u0000b")).toBeUndefined();
    const r = buildReport([{ code: "x", severity: "warning", message: "m", path: "../outside.css" }]);
    expect(r.findings[0]).toEqual({ code: "x", severity: "warning", message: "m" });
  });

  it("bounds findings to 1000 and 256 KiB while preserving errors", () => {
    const mk = (sev: "error" | "warning" | "info", n: number, msgLen = 20) =>
      Array.from({ length: n }, (_, i) => ({ code: `c_${sev}`, severity: sev, message: `${sev} ${i} ${"x".repeat(msgLen)}`, path: `src/f${i}.css` }));
    const mixed = buildReport([...mk("info", 900), ...mk("warning", 600), ...mk("error", 50)]);
    expect(mixed.findings.length).toBeLessThanOrEqual(MAX_REPORT_FINDINGS);
    expect(mixed.findings.filter((f) => f.code === "c_error")).toHaveLength(50); // every error survives
    expect(mixed.findings.at(-1)).toMatchObject({ code: "report_truncated", severity: "warning" });
    expect(Buffer.byteLength(JSON.stringify(mixed, null, 2) + "\n")).toBeLessThanOrEqual(MAX_REPORT_BYTES);

    const huge = buildReport(mk("error", 400, 3000)); // ~1.2 MB of errors
    expect(Buffer.byteLength(JSON.stringify(huge, null, 2) + "\n")).toBeLessThanOrEqual(MAX_REPORT_BYTES);
    expect(huge.findings.at(-1)).toMatchObject({ code: "report_truncated", severity: "error" }); // still failing
    expect(boundFindings([])).toEqual([]);
  });

  it("writes WAYPOST_REPORT_PATH for operational probe failures (invalid viewport)", () => {
    const dir = makeRepo({});
    const reportPath = path.join(dir, ".waypost/probe.json");
    const res = runCli(["probe", "--dir", dir, "--url", "http://127.0.0.1:9", "--viewports", "huge"], { env: { WAYPOST_REPORT_PATH: reportPath } });
    expect(res.status).toBe(2);
    const report = assertWaypostReport(readJson(reportPath));
    expect(report.findings).toEqual([expect.objectContaining({ code: "probe_invalid_option", severity: "error", message: expect.stringContaining('invalid viewport "huge"') })]);
  });
});

/* ================================================================ Minors 9 / 10 */

describe("Minor 9: YAML comments survive tokens/budgets null replacement", () => {
  it("keeps inline comments on `tokens: null` / `budgets: ~`", () => {
    const plan = planContractUpgrade('schema_version: "1"\ntokens: null # fill in after the brand refresh\nbudgets: ~ # defaults for now\n');
    expect(plan.valid).toBe(true);
    expect(plan.text).toContain("# fill in after the brand refresh");
    expect(plan.text).toContain("# defaults for now");
    expect(parseContract(plan.text).budgets.max_radii).toBe(8);
  });
});

describe("Minor 10: art directories, capture names, engines", () => {
  it('recognises a bare existing directory in art_slots ("art" covers art/**)', () => {
    const dir = makeRepo({
      "ui/contract.v1.yaml": 'schema_version: "1"\nart_slots: ["art", HeroArt]\n',
      "art/hero.css": ".h { color: #ff00ff; }\n",
      "art/deep/glow.tsx": 'export const G = () => <div style={{ color: "#00ff00" }} />;\n',
    });
    expect(isPathPattern("art", dir)).toBe(true);
    expect(isPathPattern("HeroArt", dir)).toBe(false);
    const scope = buildScope(dir, parseContract(fs.readFileSync(path.join(dir, "ui/contract.v1.yaml"), "utf8")));
    expect([...scope.artFiles].sort()).toEqual(["art/deep/glow.tsx", "art/hero.css"]);
    expect(matchCountIn(["art/a.png", "artifacts/b.png"], "art")).toBe(1);
    expect(json(runCli(["static", "--dir", dir, "--format", "json"]).stdout).findings).toEqual([]);
  });

  it("package.json engines.node matches the locked dependency floor and the running Node", () => {
    const pkg = JSON.parse(fs.readFileSync(path.join(__dirname, "..", "package.json"), "utf8")) as { engines: { node: string } };
    expect(pkg.engines.node).toBe(">=22.22.2");
    const [maj, min, pat] = process.versions.node.split(".").map(Number);
    expect(maj! > 22 || (maj === 22 && (min! > 22 || (min === 22 && pat! >= 2)))).toBe(true);
  });
});
