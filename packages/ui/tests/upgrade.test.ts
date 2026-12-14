import fs from "node:fs";
import path from "node:path";
import { describe, expect, it } from "vitest";
import { upgrade } from "../src/commands/upgrade.js";
import { parseContract } from "../src/core/contract.js";
import { classifyOutdated, type ExecResult, type Runner } from "../src/upgrade/deps.js";
import { classifyUpdate, parseSemver } from "../src/upgrade/semver.js";
import { commitAll, initGit, makeRepo, REPO_ROOT, runCli, writeFiles } from "./helpers.js";

/* ------------------------------------------------------------------ fixtures */

const CUSTOM_CONTRACT = `# Hand-tuned contract — keep this comment
schema_version: 1
framework: vite
tokens:
  sources: [src/styles/tokens.css, src/styles/brand.css]   # brand palette lives here
art_slots:
  - "src/components/sims/**"   # bespoke simulations
  - HeroArt
shells:
  - { id: app-shell, file: src/components/Shell.tsx, routes: ["/**"] }
  - id: docs-shell
    file: src/components/DocsShell.tsx
    owns_heading: true
budgets:
  max_rendered_colors: 12   # deliberately tight
  maxRadii: 3
rules: { tw_arbitrary_spacing: "off" }
ignore: ["src/legacy/**"]
probe: { base_url: "http://localhost:5173", art_selectors: [".hero-canvas"] }
`;

/**
 * Fake npm (an executable node script) for hermetic CLI tests:
 *  - `outdated --json` prints $FAKE_NPM_OUTDATED (a JSON file) and exits 1 like real npm when non-empty;
 *  - `install … name@x.y.z` rewrites package.json ranges + package-lock.json, and optionally writes
 *    $FAKE_NPM_POSTINSTALL_FILE (simulating a postinstall that generates raw-color CSS);
 *  - plain `install` (rollback resync) and `run <script>` are logged; scripts in $FAKE_NPM_FAIL_SCRIPTS fail.
 */
const FAKE_NPM = `#!/usr/bin/env node
const fs = require("node:fs");
const path = require("node:path");
const args = process.argv.slice(2);
if (process.env.FAKE_NPM_LOG) fs.appendFileSync(process.env.FAKE_NPM_LOG, args.join(" ") + "\\n");
const cmd = args[0];
if (cmd === "outdated") {
  const data = fs.readFileSync(process.env.FAKE_NPM_OUTDATED, "utf8");
  process.stdout.write(data);
  process.exit(Object.keys(JSON.parse(data)).length ? 1 : 0);
}
if (cmd === "ci") process.exit(process.env.FAKE_NPM_FAIL_CI ? 1 : 0);
if (cmd === "install") {
  const specs = args.slice(1).filter((a) => !a.startsWith("-"));
  if (!specs.length) process.exit(0);
  const exact = args.includes("--save-exact");
  const prefixArg = args.find((a) => a.startsWith("--save-prefix="));
  const prefix = exact ? "" : prefixArg ? prefixArg.split("=")[1] : "^";
  const pj = JSON.parse(fs.readFileSync("package.json", "utf8"));
  const lockFile = "package-lock.json";
  const lock = fs.existsSync(lockFile) ? JSON.parse(fs.readFileSync(lockFile, "utf8")) : { packages: {} };
  for (const s of specs) {
    const at = s.lastIndexOf("@");
    const name = s.slice(0, at), version = s.slice(at + 1);
    for (const t of ["dependencies", "devDependencies", "optionalDependencies"]) if (pj[t] && pj[t][name]) pj[t][name] = prefix + version;
    lock.packages = lock.packages || {};
    lock.packages["node_modules/" + name] = { version };
  }
  fs.writeFileSync("package.json", JSON.stringify(pj, null, 2) + "\\n");
  fs.writeFileSync(lockFile, JSON.stringify(lock, null, 2) + "\\n");
  if (process.env.FAKE_NPM_POSTINSTALL_FILE) {
    fs.mkdirSync(path.dirname(process.env.FAKE_NPM_POSTINSTALL_FILE), { recursive: true });
    fs.writeFileSync(process.env.FAKE_NPM_POSTINSTALL_FILE, ".generated { color: #ff0000; }\\n");
  }
  if (process.env.FAKE_NPM_FAIL_INSTALL) { process.stderr.write("ERR! simulated install failure\\n"); process.exit(1); }
  process.exit(0);
}
if (cmd === "run" || cmd === "test" || cmd === "exec") {
  const name = cmd === "run" ? args[1] : cmd;
  const failing = (process.env.FAKE_NPM_FAIL_SCRIPTS || "").split(",");
  if (failing.includes(name)) { process.stderr.write("simulated failure of " + name + "\\n"); process.exit(1); }
  process.exit(0);
}
process.stderr.write("fake npm: unsupported " + args.join(" ") + "\\n");
process.exit(3);
`;

/** npm outdated --json fixture covering every classification branch. */
const OUTDATED = {
  react: { current: "19.0.0", wanted: "19.0.3", latest: "19.0.3", dependent: "web", location: "node_modules/react" },
  tailwindcss: { current: "4.0.0", wanted: "4.0.0", latest: "4.1.2", dependent: "web", location: "node_modules/tailwindcss" },
  next: { current: "15.0.0", wanted: "15.3.1", latest: "16.1.0", dependent: "web", location: "node_modules/next" },
  sharp: { current: "0.33.1", wanted: "0.33.5", latest: "0.34.2", dependent: "web", location: "node_modules/sharp" },
  "@playwright/test": { current: "1.50.0", wanted: "1.52.0", latest: "1.52.0", dependent: "web", location: "node_modules/@playwright/test" },
  lodash: { current: "4.17.20", wanted: "4.17.21", latest: "4.17.21", dependent: "web", location: "node_modules/lodash" },
  stylelint: { current: "18.2.0", wanted: "18.2.0", latest: "17.16.0", dependent: "web", location: "node_modules/stylelint" },
  "framer-motion": { wanted: "12.0.1", latest: "12.0.1", dependent: "web", location: "node_modules/framer-motion" },
  "lucide-react": { current: "0.400.0", wanted: "0.400.0", latest: "0.500.0", dependent: "web", location: "node_modules/lucide-react" },
};

const WEB_PKG = {
  name: "web",
  version: "1.0.0",
  dependencies: {
    react: "^19.0.0",
    tailwindcss: "~4.0.0",
    next: "^15.0.0",
    sharp: "^0.33.1",
    lodash: "^4.17.20",
    "framer-motion": "^12.0.0",
    "lucide-react": "0.400.0",
  },
  devDependencies: { "@playwright/test": "^1.50.0", stylelint: "^18.2.0" },
};

const LOCK = JSON.stringify({ name: "web", lockfileVersion: 3, packages: { "": { name: "web" }, "node_modules/react": { version: "19.0.0" } } }, null, 2) + "\n";

function fakeNpm(dir: string, outdated: unknown = OUTDATED): { npm: string; outdated: string; log: string } {
  const npm = path.join(dir, ".fake-bin", "npm");
  writeFiles(dir, { ".fake-bin/npm": FAKE_NPM, ".fake-bin/outdated.json": JSON.stringify(outdated, null, 2) });
  fs.chmodSync(npm, 0o755);
  return { npm, outdated: path.join(dir, ".fake-bin/outdated.json"), log: path.join(dir, ".fake-bin/npm.log") };
}

/** A git-committed web app with a clean contract + CSS, ready for `--deps --apply`. */
function depsRepo(): string {
  const dir = makeRepo({
    "package.json": JSON.stringify(WEB_PKG, null, 2) + "\n",
    "package-lock.json": LOCK,
    "ui/contract.v1.yaml": 'schema_version: "1"\nframework: vite\ntokens:\n  sources: [src/styles/tokens.css]\n',
    "src/styles/tokens.css": ":root { --brand: #0055ff; }\n",
    "src/app.css": ".card { color: var(--brand); }\n",
    ".gitignore": ".fake-bin/\n",
  });
  initGit(dir);
  commitAll(dir, "init");
  return dir;
}

const npmEnv = (f: ReturnType<typeof fakeNpm>, extra: Record<string, string> = {}) => ({
  WAYPOST_UI_NPM: f.npm,
  FAKE_NPM_OUTDATED: f.outdated,
  FAKE_NPM_LOG: f.log,
  ...extra,
});

/* ------------------------------------------------------------------ semver */

describe("semver classification (caret semantics)", () => {
  const c = (a: string, b: string) => classifyUpdate(parseSemver(a)!, parseSemver(b)!);
  it("classifies patch / minor / major and treats 0.x minors and 0.0.x as breaking", () => {
    expect(c("1.2.3", "1.2.9")).toBe("patch");
    expect(c("1.2.3", "1.4.0")).toBe("minor");
    expect(c("1.2.3", "2.0.0")).toBe("major");
    expect(c("0.4.0", "0.4.7")).toBe("patch");
    expect(c("0.4.0", "0.5.0")).toBe("major");
    expect(c("0.0.3", "0.0.4")).toBe("major");
    expect(c("2.0.0", "1.9.9")).toBeUndefined();
    expect(c("1.0.0-beta.1", "1.0.0")).toBe("patch");
    expect(parseSemver("git+https://x")).toBeUndefined();
  });
});

/* ------------------------------------------------------------------ --contract */

describe("waypost-ui upgrade --contract", () => {
  it("--dry-run (default scope + mode) plans additions/migrations and never touches the file", () => {
    const dir = makeRepo({ "ui/contract.v1.yaml": CUSTOM_CONTRACT });
    const file = path.join(dir, "ui/contract.v1.yaml");
    const res = runCli(["upgrade", "--dir", dir, "--format", "json"]);
    expect(res.status, res.stderr).toBe(0);
    const report = JSON.parse(res.stdout);
    expect(report.mode).toBe("dry-run");
    expect(report.ok).toBe(true);
    const ops = report.contract.changes.map((c: { op: string; path: string }) => `${c.op} ${c.path}`);
    expect(ops).toEqual(
      expect.arrayContaining([
        "migrate schema_version",
        "add tokens.dtcg_sources",
        "add tokens.css_output",
        "add routes",
        "add baseline",
        "add shells[0].owns_heading",
        "add shells[1].routes",
        "rename budgets.max_radii",
        "add budgets.max_font_sizes",
        "add budgets.min_touch_target_px",
        "add budgets.min_desktop_target_px",
      ]),
    );
    // Never re-adds or overwrites anything the user already set.
    expect(ops).not.toContain("add budgets.max_rendered_colors");
    expect(ops).not.toContain("add art_slots");
    expect(ops).not.toContain("add framework");
    expect(report.contract.valid).toBe(true);
    expect(fs.readFileSync(file, "utf8")).toBe(CUSTOM_CONTRACT);

    const text = runCli(["upgrade", "--dir", dir, "--contract", "--dry-run"]);
    expect(text.status).toBe(0);
    expect(text.stdout).toContain("+ budgets.min_touch_target_px: 44");
    expect(text.stdout).toContain('~ schema_version: 1 → "1"');
    expect(text.stdout).toContain("Re-run with --apply to write.");
    expect(fs.readFileSync(file, "utf8")).toBe(CUSTOM_CONTRACT);
  });

  it("--apply preserves every user customization (art_slots, tokens, shells, budgets, rules, ignore, probe) and adds missing v1 defaults", () => {
    const dir = makeRepo({ "ui/contract.v1.yaml": CUSTOM_CONTRACT });
    const file = path.join(dir, "ui/contract.v1.yaml");
    const before = parseContract(CUSTOM_CONTRACT.replace("maxRadii: 3", "max_radii: 3"));
    const res = runCli(["upgrade", "--dir", dir, "--contract", "--apply"]);
    expect(res.status, res.stdout + res.stderr).toBe(0);
    expect(res.stdout).toContain("upgrade: OK");

    const text = fs.readFileSync(file, "utf8");
    const after = parseContract(text); // parses cleanly
    // 100% preserved user values
    expect(after.art_slots).toEqual(["src/components/sims/**", "HeroArt"]);
    expect(after.tokens.sources).toEqual(["src/styles/tokens.css", "src/styles/brand.css"]);
    expect(after.shells).toEqual([
      { id: "app-shell", file: "src/components/Shell.tsx", routes: ["/**"], owns_heading: false },
      { id: "docs-shell", file: "src/components/DocsShell.tsx", routes: [], owns_heading: true },
    ]);
    expect(after.budgets.max_rendered_colors).toBe(12);
    expect(after.budgets.max_radii).toBe(3);
    expect(after.framework).toBe("vite");
    expect(after.rules).toEqual(before.rules);
    expect(after.ignore).toEqual(["src/legacy/**"]);
    expect(after.probe).toEqual(before.probe);
    // Missing defaults added
    expect(after.budgets).toEqual({
      max_rendered_colors: 12,
      max_font_sizes: 10,
      max_radii: 3,
      min_touch_target_px: 44,
      min_desktop_target_px: 24,
      max_dom_nodes: 2500,
      max_transfer_kb: 600,
    });
    expect(after.baseline).toBe(".waypost-ui.baseline.json");
    expect(after.routes).toEqual([]);
    // Comments and quoting survive; schema_version is the canonical string.
    expect(text).toContain("# Hand-tuned contract — keep this comment");
    expect(text).toContain("# brand palette lives here");
    expect(text).toContain("# bespoke simulations");
    expect(text).toContain("# deliberately tight");
    expect(text).toContain('schema_version: "1"');
    expect(text).not.toContain("maxRadii");
    expect(fs.readdirSync(path.join(dir, "ui"))).toEqual(["contract.v1.yaml"]); // atomic write left no temp file

    // Idempotent: a second run is a no-op.
    const again = runCli(["upgrade", "--dir", dir, "--format", "json"]);
    expect(JSON.parse(again.stdout).contract).toMatchObject({ up_to_date: true, changes: [] });
    expect(runCli(["upgrade", "--dir", dir, "--apply"]).status).toBe(0);
    expect(fs.readFileSync(file, "utf8")).toBe(text);
  });

  it("refuses to write when the result would not validate, and reports a missing contract", () => {
    const dir = makeRepo({ "ui/contract.v1.yaml": 'schema_version: "1"\nmystery_key: true\n' });
    const res = runCli(["upgrade", "--dir", dir, "--apply", "--format", "json"]);
    expect(res.status).toBe(2);
    const report = JSON.parse(res.stdout);
    expect(report.contract.problems).toContain('unknown top-level key "mystery_key"');
    expect(fs.readFileSync(path.join(dir, "ui/contract.v1.yaml"), "utf8")).toBe('schema_version: "1"\nmystery_key: true\n');

    const empty = makeRepo({ "README.md": "x" });
    const missing = runCli(["upgrade", "--dir", empty]);
    expect(missing.status).toBe(2);
    expect(missing.stdout).toContain("run `waypost-ui init` first");
  });

  it("rejects --dry-run together with --apply", () => {
    const res = runCli(["upgrade", "--dry-run", "--apply"]);
    expect(res.status).not.toBe(0);
    expect(res.stderr).toMatch(/cannot be used with/);
  });
});

/* ------------------------------------------------------------------ --deps */

describe("waypost-ui upgrade --deps", () => {
  it("classifies npm outdated output into patch / minor / major with ui_relevant flags (pure)", () => {
    const plan = classifyOutdated(OUTDATED, WEB_PKG, { uiOnly: true });
    const pick = (list: typeof plan.patch) => list.map((u) => `${u.name}@${u.target}${u.applicable ? "" : "!"}`);
    expect(pick(plan.patch)).toEqual(["lodash@4.17.21!", "react@19.0.3", "sharp@0.33.5"]);
    expect(pick(plan.minor)).toEqual(["@playwright/test@1.52.0", "next@15.3.1", "tailwindcss@4.1.2"]);
    expect(pick(plan.major)).toEqual(["lucide-react@0.500.0!", "next@16.1.0!", "sharp@0.34.2!"]);
    expect(plan.patch.find((u) => u.name === "lodash")).toMatchObject({ ui_relevant: false, reason: expect.stringContaining("--all-deps") });
    expect(plan.skipped.map((s) => s.name)).toEqual(["framer-motion", "stylelint"]);
    expect(classifyOutdated(OUTDATED, WEB_PKG, { uiOnly: false }).patch.find((u) => u.name === "lodash")?.applicable).toBe(true);
  });

  it("--dry-run --format json parses npm outdated (exit 1) and reports structured lists without touching files", () => {
    const dir = depsRepo();
    const f = fakeNpm(dir);
    const pkgBefore = fs.readFileSync(path.join(dir, "package.json"));
    const res = runCli(["upgrade", "--dir", dir, "--deps", "--format", "json"], { env: npmEnv(f) });
    expect(res.status, res.stderr).toBe(0);
    const r = JSON.parse(res.stdout);
    expect(r).toMatchObject({ command: "upgrade", mode: "dry-run", ok: true });
    expect(r.contract).toBeUndefined();
    expect(r.deps).toMatchObject({ package_dir: ".", package_manager: "npm", lockfile: "package-lock.json" });
    expect(r.deps.summary).toEqual({ patch: 3, minor: 3, major: 3, skipped: 2, applicable: 5 });
    expect(r.deps.minor.find((u: { name: string }) => u.name === "tailwindcss")).toMatchObject({ kind: "minor", current: "4.0.0", target: "4.1.2", spec: "~4.0.0", ui_relevant: true, applicable: true });
    expect(r.deps.major.every((u: { applicable: boolean }) => !u.applicable)).toBe(true);
    expect(fs.readFileSync(path.join(dir, "package.json")).equals(pkgBefore)).toBe(true);
    expect(fs.readFileSync(f.log, "utf8").trim()).toBe("outdated --json");
  });

  it("auto-detects a monorepo web package (apps/web) with the lockfile at the root", () => {
    const dir = makeRepo({
      "package.json": JSON.stringify({ name: "mono", private: true, workspaces: ["apps/*"] }),
      "package-lock.json": LOCK,
      "apps/web/package.json": JSON.stringify(WEB_PKG),
    });
    const f = fakeNpm(dir, { react: OUTDATED.react });
    const r = JSON.parse(runCli(["upgrade", "--dir", dir, "--deps", "--format", "json"], { env: npmEnv(f) }).stdout);
    expect(r.deps).toMatchObject({ package_dir: "apps/web", lockfile: "package-lock.json", summary: { patch: 1, applicable: 1 } });
  });

  it("--apply installs only safe patch/minor targets (keeping ^/~/exact styles) when verification passes", () => {
    const dir = depsRepo();
    const f = fakeNpm(dir);
    const res = runCli(["upgrade", "--dir", dir, "--deps", "--apply", "--verify-script", "build", "--format", "json"], { env: npmEnv(f) });
    expect(res.status, res.stdout + res.stderr).toBe(0);
    const r = JSON.parse(res.stdout);
    expect(r.deps.apply).toMatchObject({ ok: true, rolled_back: false });
    expect(r.deps.apply.verification.map((s: { name: string; ok: boolean }) => `${s.name}:${s.ok}`)).toEqual(["waypost-ui static:true", "npm run build:true"]);
    const pj = JSON.parse(fs.readFileSync(path.join(dir, "package.json"), "utf8"));
    expect(pj.dependencies).toMatchObject({ react: "^19.0.3", tailwindcss: "~4.1.2", next: "^15.3.1", sharp: "^0.33.5", lodash: "^4.17.20", "lucide-react": "0.400.0" });
    expect(pj.devDependencies["@playwright/test"]).toBe("^1.52.0");
    const log = fs.readFileSync(f.log, "utf8");
    expect(log).toContain("install --no-audit --no-fund --save-prod --save-prefix=^ next@15.3.1 react@19.0.3 sharp@0.33.5");
    expect(log).toContain("--save-prefix=~ tailwindcss@4.1.2");
    expect(log).toContain("--save-dev --save-prefix=^ @playwright/test@1.52.0");
    expect(log).not.toMatch(/next@16|sharp@0\.34|lodash@|lucide-react@/);
  });

  it("--apply rolls back package.json and lockfile byte-for-byte when `waypost-ui static` finds new errors", () => {
    const dir = depsRepo();
    const f = fakeNpm(dir);
    const pkgBefore = fs.readFileSync(path.join(dir, "package.json"));
    const lockBefore = fs.readFileSync(path.join(dir, "package-lock.json"));
    const res = runCli(["upgrade", "--dir", dir, "--deps", "--apply", "--format", "json"], {
      env: npmEnv(f, { FAKE_NPM_POSTINSTALL_FILE: path.join(dir, "src/generated.css") }),
    });
    expect(res.status).toBe(1);
    const r = JSON.parse(res.stdout);
    expect(r.ok).toBe(false);
    expect(r.deps.apply).toMatchObject({ ok: false, rolled_back: true, applied: [] });
    expect(r.deps.apply.error).toMatch(/verification failed: waypost-ui static/);
    expect(r.deps.apply.verification[0].detail).toContain("css_raw_color src/generated.css");
    expect(r.deps.apply.attempted.length).toBe(5);
    expect(r.deps.apply.rollback.restored).toEqual(["package.json", "package-lock.json"]);
    expect(fs.readFileSync(path.join(dir, "package.json")).equals(pkgBefore)).toBe(true);
    expect(fs.readFileSync(path.join(dir, "package-lock.json")).equals(lockBefore)).toBe(true);
    // Lock-preserving resync: `npm ci` from the restored lockfile (never a lockfile-rewriting `npm install`).
    expect(fs.readFileSync(f.log, "utf8").trim().split("\n").at(-1)).toBe("ci --no-audit --no-fund");
    expect(r.deps.apply.rollback.resync.map((s: { name: string; ok: boolean }) => s.ok)).toEqual([true, true]);
    expect(r.deps.apply.backup_dir).toBeUndefined();

    const text = runCli(["upgrade", "--dir", dir, "--deps", "--apply"], {
      env: npmEnv(f, { FAKE_NPM_POSTINSTALL_FILE: path.join(dir, "src/generated2.css") }),
    });
    expect(text.status).toBe(1);
    expect(text.stdout).toContain("ROLLED BACK: verification failed");
    expect(fs.readFileSync(path.join(dir, "package.json")).equals(pkgBefore)).toBe(true);
  });

  it("--apply rolls back on install failure and on a failing --verify-script", () => {
    const cases: Array<Record<string, string>> = [{ FAKE_NPM_FAIL_INSTALL: "1" }, { FAKE_NPM_FAIL_SCRIPTS: "build" }];
    for (const extra of cases) {
      const dir = depsRepo();
      const f = fakeNpm(dir);
      const pkgBefore = fs.readFileSync(path.join(dir, "package.json"));
      const lockBefore = fs.readFileSync(path.join(dir, "package-lock.json"));
      const res = runCli(["upgrade", "--dir", dir, "--deps", "--apply", "--verify-script", "build", "--format", "json"], { env: npmEnv(f, extra) });
      expect(res.status).toBe(1);
      const r = JSON.parse(res.stdout);
      expect(r.deps.apply.rolled_back).toBe(true);
      expect(r.deps.apply.error).toMatch(extra.FAKE_NPM_FAIL_INSTALL ? /install failed/ : /verification failed: npm run build/);
      expect(fs.readFileSync(path.join(dir, "package.json")).equals(pkgBefore)).toBe(true);
      expect(fs.readFileSync(path.join(dir, "package-lock.json")).equals(lockBefore)).toBe(true);
    }
  });

  it("--apply refuses to touch uncommitted package.json/lockfile changes unless --allow-dirty", () => {
    const dir = depsRepo();
    const f = fakeNpm(dir);
    fs.appendFileSync(path.join(dir, "package-lock.json"), "\n");
    const dirtyLock = fs.readFileSync(path.join(dir, "package-lock.json"));
    const res = runCli(["upgrade", "--dir", dir, "--deps", "--apply", "--format", "json"], { env: npmEnv(f) });
    expect(res.status).toBe(2);
    expect(JSON.parse(res.stdout).deps.error).toMatch(/uncommitted changes in package-lock\.json.*--allow-dirty/);
    expect(fs.readFileSync(path.join(dir, "package-lock.json")).equals(dirtyLock)).toBe(true);
    expect(fs.readFileSync(f.log, "utf8")).not.toContain("install");

    const ok = runCli(["upgrade", "--dir", dir, "--deps", "--apply", "--allow-dirty", "--format", "json"], { env: npmEnv(f) });
    expect(ok.status, ok.stdout).toBe(0);
  });

  it("programmatic API: injected runner proves rollback when static verification regresses", () => {
    const dir = depsRepo();
    const pkgBefore = fs.readFileSync(path.join(dir, "package.json"));
    const lockBefore = fs.readFileSync(path.join(dir, "package-lock.json"));
    let staticCalls = 0;
    const calls: string[] = [];
    const runner: Runner = (cmd, args, opts): ExecResult => {
      calls.push([path.basename(cmd), ...args.filter((a) => !a.endsWith("cli.js"))].join(" "));
      if (cmd === "git") return { status: 0, stdout: args[0] === "rev-parse" ? "true\n" : "", stderr: "" };
      if (args[0] === "outdated") return { status: 1, stdout: JSON.stringify({ react: OUTDATED.react }), stderr: "" };
      if (args.includes("static")) {
        staticCalls++;
        const findings = staticCalls === 1 ? [] : [{ code: "css_raw_color", severity: "error", message: "Raw color #f00", path: "src/x.css" }];
        return { status: findings.length ? 1 : 0, stdout: JSON.stringify({ schema_version: "1", findings }), stderr: "" };
      }
      if (args[0] === "install" && args.length > 3) {
        fs.writeFileSync(path.join(opts.cwd, "package.json"), "{}\n");
        fs.writeFileSync(path.join(opts.cwd, "package-lock.json"), "{}\n");
      }
      return { status: 0, stdout: "", stderr: "" };
    };
    const { code, report } = upgrade({ dir, deps: true, apply: true }, { runner, npm: "npm", log: () => {} });
    expect(code).toBe(1);
    expect(report.deps?.apply?.rolled_back).toBe(true);
    expect(staticCalls).toBe(2);
    expect(fs.readFileSync(path.join(dir, "package.json")).equals(pkgBefore)).toBe(true);
    expect(fs.readFileSync(path.join(dir, "package-lock.json")).equals(lockBefore)).toBe(true);
    expect(calls).toContain("npm install --no-audit --no-fund --save-prod --save-prefix=^ react@19.0.3");
  });
});

/* ------------------------------------------------------------------ --self */

describe("waypost-ui upgrade --self", () => {
  it("--dry-run --format json returns a structured report for waypost-ui's own dependencies", () => {
    const tmp = makeRepo({});
    const f = fakeNpm(tmp, {
      playwright: { current: "1.65.2", wanted: "1.66.0", latest: "1.66.0", dependent: "waypost-ui" },
      postcss: { current: "8.5.34", wanted: "8.5.35", latest: "8.5.35", dependent: "waypost-ui" },
      "ts-morph": { current: "28.0.0", wanted: "28.0.0", latest: "29.0.0", dependent: "waypost-ui" },
      sharp: { current: "0.35.6", wanted: "0.35.6", latest: "0.36.0", dependent: "waypost-ui" },
    });
    const pkgBefore = fs.readFileSync(path.join(REPO_ROOT, "package.json"));
    const res = runCli(["upgrade", "--self", "--dry-run", "--format", "json"], { cwd: tmp, env: npmEnv(f) });
    expect(res.status, res.stderr).toBe(0);
    const r = JSON.parse(res.stdout);
    expect(r).toMatchObject({ command: "upgrade", mode: "dry-run", ok: true });
    expect(r.contract).toBeUndefined();
    expect(r.self).toMatchObject({ package_dir: REPO_ROOT, dev_checkout: true, package_manager: "npm", lockfile: "package-lock.json" });
    expect(r.self.version).toMatch(/^\d+\.\d+\.\d+/);
    expect(r.self.patch.map((u: { name: string }) => u.name)).toEqual(["postcss"]);
    expect(r.self.minor.map((u: { name: string; type: string }) => `${u.name}:${u.type}`)).toEqual(["playwright:dependencies"]);
    expect(r.self.major.map((u: { name: string }) => u.name)).toEqual(["sharp", "ts-morph"]);
    expect(r.self.summary).toMatchObject({ patch: 1, minor: 1, major: 2, applicable: 2 });
    expect(fs.readFileSync(path.join(REPO_ROOT, "package.json")).equals(pkgBefore)).toBe(true);
  });

  it("--apply rolls back waypost-ui itself when build/test fail (injected runner, temp copy)", () => {
    const self = makeRepo({
      "package.json": JSON.stringify({ name: "waypost-ui", version: "9.9.9", dependencies: { postcss: "^8.5.34" } }, null, 2) + "\n",
      "package-lock.json": LOCK,
      "src/cli.ts": "",
      "tsconfig.build.json": "{}",
    });
    const pkgBefore = fs.readFileSync(path.join(self, "package.json"));
    const steps: string[] = [];
    const runner: Runner = (cmd, args, opts) => {
      if (cmd === "git") return { status: 128, stdout: "", stderr: "fatal: not a git repository (or any of the parent directories): .git" };
      if (args[0] === "outdated") return { status: 1, stdout: JSON.stringify({ postcss: { current: "8.5.34", wanted: "8.5.40", latest: "8.5.40" } }), stderr: "" };
      steps.push(args.join(" "));
      if (args[0] === "install" && args.length > 3) fs.writeFileSync(path.join(opts.cwd, "package.json"), "{}\n");
      if (args[0] === "test") return { status: 1, stdout: "", stderr: "1 test failed" };
      return { status: 0, stdout: "", stderr: "" };
    };
    const { code, report } = upgrade({ self: true, apply: true }, { runner, npm: "npm", selfRoot: self, log: () => {} });
    expect(code).toBe(1);
    expect(report.self?.apply).toMatchObject({ rolled_back: true, error: "verification failed: npm test (1 test failed)" });
    expect(steps).toEqual([
      "install --no-audit --no-fund --save-prod --save-prefix=^ postcss@8.5.40",
      "run build",
      "test",
      "ci --no-audit --no-fund",
      "run build",
    ]);
    expect(fs.readFileSync(path.join(self, "package.json")).equals(pkgBefore)).toBe(true);
  });
});
