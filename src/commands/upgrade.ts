import fs from "node:fs";
import path from "node:path";
import { fileURLToPath } from "node:url";
import { DEFAULT_CONTRACT_PATH, parseContract } from "../core/contract.js";
import type { ReportFinding } from "../core/types.js";
import { describeValue, planContractUpgrade, type ContractChange } from "../upgrade/contract.js";
import {
  applyUpdates,
  classifyOutdated,
  defaultRunner,
  dirtyFiles,
  findLockfile,
  isUiRelevant,
  npmBin,
  npmOutdated,
  readPackageJson,
  tail,
  type ApplyResult,
  type DepUpdate,
  type Runner,
  type SkippedDep,
  type StepResult,
} from "../upgrade/deps.js";
import { CONVENTIONAL_APP_DIRS } from "../core/workspace.js";
import { detect } from "./init.js";

export interface UpgradeOptions {
  dir?: string;
  contract?: boolean;
  deps?: boolean;
  self?: boolean;
  apply?: boolean;
  dryRun?: boolean;
  format?: string;
  /** Contract path relative to --dir. */
  contractPath?: string;
  /** Allow --apply with uncommitted package.json / lockfile changes. */
  allowDirty?: boolean;
  /** --deps: also apply non-UI direct dependencies. */
  allDeps?: boolean;
  /** --deps: package directory relative to --dir (auto-detected otherwise, e.g. apps/web). */
  packageDir?: string;
  /** --deps: extra npm scripts to run as verification after install (comma-separated). */
  verifyScript?: string;
}

/** Injection points for tests; production uses real processes. */
export interface UpgradeEnv {
  runner?: Runner;
  npm?: string;
  /** dist/cli.js used to run `waypost-ui static` for verification. */
  cliPath?: string;
  /** waypost-ui package root for --self. */
  selfRoot?: string;
  log?: (msg: string) => void;
}

interface DepsSection {
  package_dir: string;
  package_manager: string;
  lockfile?: string;
  /** Every lockfile snapshotted for rollback (repo-relative). */
  lockfiles?: string[];
  summary: { patch: number; minor: number; major: number; skipped: number; applicable: number };
  patch: DepUpdate[];
  minor: DepUpdate[];
  major: DepUpdate[];
  skipped: SkippedDep[];
  apply?: ApplyResult;
  error?: string;
}

export interface UpgradeReport {
  command: "upgrade";
  mode: "dry-run" | "apply";
  root: string;
  ok: boolean;
  contract?: {
    path: string;
    exists: boolean;
    up_to_date: boolean;
    changes: ContractChange[];
    valid: boolean;
    problems: string[];
    written?: boolean;
    error?: string;
  };
  deps?: DepsSection;
  self?: DepsSection & { version: string; dev_checkout: boolean };
}

/** waypost-ui's own package root (follows the global `npm link` symlink). */
export function selfPackageRoot(): string {
  let dir = path.dirname(fs.realpathSync(fileURLToPath(import.meta.url)));
  for (;;) {
    if (readPackageJson(dir)?.name === "waypost-ui") return dir;
    const up = path.dirname(dir);
    if (up === dir) throw new Error("could not locate the waypost-ui package root");
    dir = up;
  }
}

const rel = (root: string, p: string) => path.relative(root, p).split(path.sep).join("/") || ".";

/** Pick the npm package to inspect: --package-dir, else the root or a conventional web app dir with UI deps. */
export function resolvePackageDir(root: string, explicit?: string): string {
  if (explicit) {
    const abs = path.resolve(root, explicit);
    if (!readPackageJson(abs)) throw new Error(`no package.json in --package-dir ${explicit}`);
    return abs;
  }
  const hasUi = (dir: string) => {
    const pj = readPackageJson(dir);
    if (!pj) return false;
    return [pj.dependencies, pj.devDependencies].some((d) => d && Object.keys(d).some(isUiRelevant));
  };
  // A workspace root (npm/yarn/pnpm workspaces) defers to a nested app that has UI deps.
  const rootPj = readPackageJson(root) as { workspaces?: unknown } | undefined;
  const isWorkspaceRoot = Boolean(rootPj?.workspaces) || fs.existsSync(path.join(root, "pnpm-workspace.yaml"));
  if (hasUi(root) && !isWorkspaceRoot) return root;
  const candidates = [...CONVENTIONAL_APP_DIRS];
  for (const dir of ["apps", "packages"]) {
    const abs = path.join(root, dir);
    if (fs.existsSync(abs))
      for (const name of fs.readdirSync(abs).sort()) if (!candidates.includes(`${dir}/${name}`)) candidates.push(`${dir}/${name}`);
  }
  // Prefer apps over shared libraries (packages/ui) when both have UI deps.
  const ordered = [...candidates.filter((c) => !c.startsWith("packages/") || c === "packages/web"), ...candidates.filter((c) => c.startsWith("packages/") && c !== "packages/web")];
  for (const c of ordered) if (hasUi(path.join(root, c))) return path.join(root, c);
  if (hasUi(root) || readPackageJson(root)) return root;
  throw new Error(`no package.json found in ${root} (use --package-dir)`);
}

function cleanEnv(): NodeJS.ProcessEnv {
  const env = { ...process.env };
  delete env.WAYPOST_REPORT_PATH;
  delete env.WAYPOST_BASE_REF;
  delete env.WAYPOST_BASE_SHA;
  return env;
}

/** A parsed `waypost-ui static --format json` run. `kind` says whether it can serve as a verification baseline. */
export type StaticSnapshot =
  | { kind: "ok"; status: 0 | 1; errors: ReportFinding[]; stderr: string }
  /** Positively identified: exit 2 with a `contract_missing` finding — the only case where verification may be skipped. */
  | { kind: "no-contract"; status: 2; stderr: string }
  | { kind: "unusable"; status: number; reason: string; stderr: string };

/** Parse a static run strictly: valid report JSON AND a recognised exit status, or it is unusable. */
export function parseStaticRun(r: { status: number; stdout: string; stderr: string }): StaticSnapshot {
  let report: { schema_version?: unknown; findings?: unknown };
  try {
    report = JSON.parse(r.stdout) as typeof report;
  } catch {
    return { kind: "unusable", status: r.status, reason: `static printed no valid JSON report (exit ${r.status})`, stderr: r.stderr };
  }
  const findings = report?.findings;
  if (report?.schema_version !== "1" || !Array.isArray(findings) || findings.some((f) => !f || typeof f.code !== "string" || typeof f.severity !== "string")) {
    return { kind: "unusable", status: r.status, reason: `static printed an unexpected JSON shape (exit ${r.status})`, stderr: r.stderr };
  }
  const list = findings as ReportFinding[];
  const errors = list.filter((f) => f.severity === "error");
  if (r.status === 2) {
    if (list.length && list.every((f) => f.code === "contract_missing")) return { kind: "no-contract", status: 2, stderr: r.stderr };
    return { kind: "unusable", status: 2, reason: `static could not run: ${errors.map((f) => f.code).join(", ") || "exit 2"}`, stderr: r.stderr };
  }
  if (r.status !== 0 && r.status !== 1) return { kind: "unusable", status: r.status, reason: `static exited with unrecognised status ${r.status}`, stderr: r.stderr };
  if ((r.status === 1) !== errors.length > 0)
    return { kind: "unusable", status: r.status, reason: `static exit ${r.status} disagrees with its report (${errors.length} error(s))`, stderr: r.stderr };
  return { kind: "ok", status: r.status, errors, stderr: r.stderr };
}

function staticSnapshot(root: string, contractPath: string, cli: string, runner: Runner): StaticSnapshot {
  const r = runner(process.execPath, [cli, "static", "--dir", root, "--contract", contractPath, "--format", "json"], { cwd: root, env: cleanEnv() });
  return parseStaticRun(r);
}

const findingKey = (f: ReportFinding) => `${f.code}|${f.path ?? ""}|${f.message}`;

/** Error findings whose per-key COUNT grew (a duplicate of a pre-existing error is still a new error). */
export function newErrors(before: ReportFinding[], after: ReportFinding[]): ReportFinding[] {
  const seen = new Map<string, number>();
  for (const f of before) seen.set(findingKey(f), (seen.get(findingKey(f)) ?? 0) + 1);
  const fresh: ReportFinding[] = [];
  for (const f of after) {
    const k = findingKey(f);
    const left = seen.get(k) ?? 0;
    if (left > 0) seen.set(k, left - 1);
    else fresh.push(f);
  }
  return fresh;
}

function npmScriptStep(name: string, args: string[], cwd: string, runner: Runner, npm: string): StepResult {
  const r = runner(npm, args, { cwd, env: cleanEnv() });
  return { name, ok: r.status === 0, ...(r.status === 0 ? {} : { detail: tail(r.stderr || r.stdout) }) };
}

function installedVersion(root: string, name: string): string | undefined {
  try {
    return (JSON.parse(fs.readFileSync(path.join(root, "node_modules", name, "package.json"), "utf8")) as { version?: string }).version;
  } catch {
    return undefined;
  }
}

function depsSection(pkgDir: string, root: string, runner: Runner, npm: string, uiOnly: boolean): DepsSection {
  const pkg = readPackageJson(pkgDir) ?? {};
  const lock = findLockfile(pkgDir, root);
  const outdated = npmOutdated(pkgDir, runner, npm);
  const plan = classifyOutdated(outdated, pkg, { uiOnly });
  const applicable = [...plan.patch, ...plan.minor].filter((u) => u.applicable).length;
  return {
    package_dir: rel(root, pkgDir),
    package_manager: lock.manager,
    ...(lock.file ? { lockfile: rel(root, lock.file) } : {}),
    ...(lock.files.length ? { lockfiles: lock.files.map((f) => rel(root, f)) } : {}),
    summary: { patch: plan.patch.length, minor: plan.minor.length, major: plan.major.length, skipped: plan.skipped.length, applicable },
    ...plan,
  };
}

function emptySection(pkgDir: string, root: string, error: string): DepsSection {
  return {
    package_dir: rel(root, pkgDir),
    package_manager: "npm",
    summary: { patch: 0, minor: 0, major: 0, skipped: 0, applicable: 0 },
    patch: [],
    minor: [],
    major: [],
    skipped: [],
    error,
  };
}

/** Plan (and optionally apply) the upgrade. Returns the exit code and the structured report. */
export function upgrade(opts: UpgradeOptions, env: UpgradeEnv = {}): { code: number; report: UpgradeReport } {
  const root = path.resolve(opts.dir ?? ".");
  const runner = env.runner ?? defaultRunner;
  const npm = env.npm ?? npmBin();
  const log = env.log ?? ((m: string) => process.stderr.write(m + "\n"));
  const apply = Boolean(opts.apply) && !opts.dryRun;
  const scopes = { contract: Boolean(opts.contract), deps: Boolean(opts.deps), self: Boolean(opts.self) };
  if (!scopes.contract && !scopes.deps && !scopes.self) scopes.contract = true;
  const contractPath = opts.contractPath ?? DEFAULT_CONTRACT_PATH;
  const report: UpgradeReport = { command: "upgrade", mode: apply ? "apply" : "dry-run", root, ok: true };
  let code = 0;
  const fail = (c: number) => {
    code = Math.max(code, c);
    report.ok = false;
  };
  const selfRoot = () => env.selfRoot ?? selfPackageRoot();
  const cliPath = () => env.cliPath ?? path.join(selfRoot(), "dist", "cli.js");

  /* ---------------- contract ---------------- */
  if (scopes.contract) {
    const abs = path.resolve(root, contractPath);
    const section: NonNullable<UpgradeReport["contract"]> = { path: contractPath, exists: fs.existsSync(abs), up_to_date: false, changes: [], valid: false, problems: [] };
    report.contract = section;
    if (!section.exists) {
      section.error = `contract not found at ${contractPath} (run \`waypost-ui init\` first)`;
      fail(2);
    } else {
      const original = fs.readFileSync(abs, "utf8");
      const plan = planContractUpgrade(original, { framework: detect(root).framework });
      section.changes = plan.changes;
      section.valid = plan.valid;
      section.problems = plan.problems;
      section.up_to_date = plan.changes.length === 0 && plan.valid && !plan.blocked;
      if (plan.blocked) {
        section.error = plan.blocked;
        fail(2);
      } else if (!plan.valid) {
        section.error = "the upgraded contract would still not validate; fix the listed problems by hand (nothing was written)";
        fail(2);
      } else if (apply && plan.changes.length) {
        const tmp = `${abs}.waypost-ui-${process.pid}.tmp`;
        fs.writeFileSync(tmp, plan.text);
        try {
          parseContract(fs.readFileSync(tmp, "utf8"), contractPath);
          fs.renameSync(tmp, abs);
          section.written = true;
          log(`✔ updated ${contractPath} (${plan.changes.length} change(s))`);
        } catch (err) {
          fs.rmSync(tmp, { force: true });
          section.error = `refusing to write: ${(err as Error).message}`;
          fail(2);
        }
      }
    }
  }

  /* ---------------- deps ---------------- */
  if (scopes.deps) {
    let pkgDir = root;
    try {
      pkgDir = resolvePackageDir(root, opts.packageDir);
      const section = depsSection(pkgDir, root, runner, npm, !opts.allDeps);
      report.deps = section;
      if (apply) code = Math.max(code, applyDeps(section, pkgDir));
    } catch (err) {
      report.deps = emptySection(pkgDir, root, (err as Error).message);
      fail(2);
    }
  }

  function applyDeps(section: DepsSection, pkgDir: string): number {
    const todo = [...section.patch, ...section.minor].filter((u) => u.applicable);
    if (!todo.length) {
      log("• no safe patch/minor updates to apply");
      return 0;
    }
    if (section.package_manager !== "npm") {
      section.error = `--apply supports npm projects only (found ${section.lockfile}); apply these updates with ${section.package_manager}`;
      report.ok = false;
      return 2;
    }
    const lockAbs = section.lockfile ? path.resolve(root, section.lockfile) : undefined;
    const lockAll = (section.lockfiles ?? []).map((f) => path.resolve(root, f));
    const dirty = dirtyFiles(pkgDir, [path.join(pkgDir, "package.json"), ...lockAll], runner);
    if (dirty.error) {
      section.error = `refusing to modify dependencies: could not determine whether package.json/lockfiles are clean (${dirty.error})`;
      report.ok = false;
      return 2;
    }
    if (dirty.dirty.length && !opts.allowDirty) {
      section.error = `refusing to modify dependencies: uncommitted changes in ${dirty.dirty.join(", ")} (commit/stash them, or pass --allow-dirty)`;
      report.ok = false;
      return 2;
    }
    const before = staticSnapshot(root, contractPath, cliPath(), runner);
    if (before.kind === "unusable") {
      section.error = `refusing to modify dependencies: the pre-install \`waypost-ui static\` baseline is unusable (${before.reason}${before.stderr.trim() ? `: ${tail(before.stderr, 2)}` : ""})`;
      report.ok = false;
      return 2;
    }
    const scripts = (opts.verifyScript ?? "")
      .split(",")
      .map((s) => s.trim())
      .filter(Boolean);
    const res = applyUpdates(todo, {
      pkgDir,
      lockfile: lockAbs,
      lockfiles: lockAll,
      runner,
      npm,
      log,
      verify: () => {
        const steps: StepResult[] = [];
        if (before.kind === "no-contract") {
          steps.push({ name: "waypost-ui static", ok: true, skipped: true, detail: `no ${contractPath}; static verification skipped` });
        } else if (before.kind === "ok") {
          const after = staticSnapshot(root, contractPath, cliPath(), runner);
          if (after.kind !== "ok") {
            steps.push({
              name: "waypost-ui static",
              ok: false,
              detail: after.kind === "unusable" ? `${after.reason}${after.stderr.trim() ? `: ${tail(after.stderr, 3)}` : ""}` : "the contract disappeared during the upgrade",
            });
          } else {
            const fresh = newErrors(before.errors, after.errors);
            steps.push({
              name: "waypost-ui static",
              ok: fresh.length === 0,
              detail: fresh.length
                ? `${fresh.length} new error(s): ${fresh
                    .slice(0, 5)
                    .map((f) => `${f.code}${f.path ? ` ${f.path}` : ""}`)
                    .join(", ")}`
                : `no new errors (${after.errors.length} pre-existing)`,
            });
          }
        }
        for (const s of scripts) {
          if (steps.some((x) => !x.ok)) break;
          steps.push(npmScriptStep(`npm run ${s}`, ["run", s], pkgDir, runner, npm));
        }
        return steps;
      },
    });
    section.apply = res;
    if (!res.ok) {
      report.ok = false;
      return 1;
    }
    return 0;
  }

  /* ---------------- self ---------------- */
  if (scopes.self) {
    let sRoot = "";
    try {
      sRoot = selfRoot();
      const pj = readPackageJson(sRoot) ?? {};
      const devCheckout = fs.existsSync(path.join(sRoot, "src", "cli.ts")) && fs.existsSync(path.join(sRoot, "tsconfig.build.json"));
      const base = depsSection(sRoot, sRoot, runner, npm, false);
      const section = { ...base, package_dir: sRoot, version: pj.version ?? "0.0.0", dev_checkout: devCheckout };
      report.self = section;
      if (apply) code = Math.max(code, applySelf(section, sRoot));
    } catch (err) {
      report.self = { ...emptySection(sRoot || ".", sRoot || ".", (err as Error).message), version: "", dev_checkout: false };
      fail(2);
    }
  }

  function applySelf(section: DepsSection & { dev_checkout: boolean }, sRoot: string): number {
    const todo = [...section.patch, ...section.minor].filter((u) => u.applicable);
    if (!todo.length) {
      log("• waypost-ui: no safe patch/minor dependency updates to apply");
      return 0;
    }
    if (!section.dev_checkout) {
      section.error = "waypost-ui is installed as a published package, not a source checkout; update it with `npm install -g waypost-ui@latest`";
      report.ok = false;
      return 2;
    }
    const lockAbs = section.lockfile ? path.resolve(sRoot, section.lockfile) : path.join(sRoot, "package-lock.json");
    const lockAll = (section.lockfiles ?? []).map((f) => path.resolve(sRoot, f));
    const dirty = dirtyFiles(sRoot, [path.join(sRoot, "package.json"), lockAbs, ...lockAll], runner);
    if (dirty.error) {
      section.error = `refusing to modify waypost-ui dependencies: could not determine whether package.json/lockfiles are clean (${dirty.error})`;
      report.ok = false;
      return 2;
    }
    if (dirty.dirty.length && !opts.allowDirty) {
      section.error = `refusing to modify waypost-ui dependencies: uncommitted changes in ${dirty.dirty.join(", ")} (commit/stash them, or pass --allow-dirty)`;
      report.ok = false;
      return 2;
    }
    const pwBefore = installedVersion(sRoot, "playwright");
    const res = applyUpdates(todo, {
      pkgDir: sRoot,
      lockfile: lockAbs,
      lockfiles: lockAll,
      runner,
      npm,
      log,
      verify: () => {
        const steps: StepResult[] = [];
        steps.push(npmScriptStep("npm run build", ["run", "build"], sRoot, runner, npm));
        if (steps.at(-1)!.ok) steps.push(npmScriptStep("npm test", ["test"], sRoot, runner, npm));
        const pwAfter = installedVersion(sRoot, "playwright");
        if (steps.at(-1)!.ok && pwAfter !== pwBefore)
          steps.push(npmScriptStep(`npx playwright install chromium (playwright ${pwBefore ?? "?"} → ${pwAfter ?? "?"})`, ["exec", "--", "playwright", "install", "chromium"], sRoot, runner, npm));
        return steps;
      },
      afterRollback: () => [npmScriptStep("npm run build (restore dist)", ["run", "build"], sRoot, runner, npm)],
    });
    section.apply = res;
    if (!res.ok) {
      report.ok = false;
      return 1;
    }
    return 0;
  }

  if (!report.ok && code === 0) code = 1;
  return { code, report };
}

/* ------------------------------------------------------------------ text output */

function formatDeps(title: string, s: DepsSection, apply: boolean): string[] {
  const lines = [`${title}  ${s.package_dir}${s.lockfile ? ` (${s.package_manager}, ${s.lockfile})` : ` (${s.package_manager})`}`];
  if (s.error && !s.patch.length && !s.minor.length && !s.major.length) {
    lines.push(`  ERROR ${s.error}`);
    return lines;
  }
  const row = (u: DepUpdate) =>
    `  ${u.kind.padEnd(5)}  ${u.name.padEnd(28)} ${u.current} → ${u.target}${u.ui_relevant ? "  [ui]" : ""}${u.type === "devDependencies" ? "  (dev)" : ""}${
      u.kind !== "major" && !u.applicable && u.reason ? `  — skip: ${u.reason}` : ""
    }`;
  for (const u of [...s.patch, ...s.minor]) lines.push(row(u));
  for (const u of s.major) lines.push(row(u) + "  — not auto-applied");
  for (const k of s.skipped) lines.push(`  skip   ${k.name.padEnd(28)} ${k.reason}`);
  if (!s.patch.length && !s.minor.length && !s.major.length) lines.push("  ✔ all direct dependencies are up to date");
  lines.push(`  ${s.summary.patch} patch · ${s.summary.minor} minor · ${s.summary.major} major · ${s.summary.applicable} safe to apply`);
  if (s.apply) {
    const a = s.apply;
    for (const st of a.install) lines.push(`  ${st.ok ? "✔" : "✖"} ${st.name}${st.detail ? `\n      ${st.detail.split("\n").join("\n      ")}` : ""}`);
    for (const st of a.verification) lines.push(`  ${st.skipped ? "•" : st.ok ? "✔" : "✖"} ${st.name}${st.detail ? ` — ${st.detail.split("\n")[0]}` : ""}`);
    if (a.rolled_back) {
      lines.push(`  ✖ ROLLED BACK: ${a.error}`);
      lines.push(`    restored ${a.rollback?.restored.join(", ")} byte-for-byte`);
      for (const st of a.rollback?.resync ?? []) lines.push(`    ${st.ok ? "✔" : "✖"} ${st.name}${st.detail ? ` — ${st.detail.split("\n")[0]}` : ""}`);
      if (a.backup_dir) lines.push(`    backup kept at ${a.backup_dir}`);
    } else if (a.applied.length) lines.push(`  ✔ applied ${a.applied.length} update(s)`);
  } else if (s.error) lines.push(`  ERROR ${s.error}`);
  else if (!apply && s.summary.applicable) lines.push("  Re-run with --apply to install the safe updates (with verification + automatic rollback).");
  return lines;
}

export function formatUpgradeText(r: UpgradeReport): string {
  const lines = [`waypost-ui upgrade (${r.mode})`, ""];
  if (r.contract) {
    const c = r.contract;
    lines.push(`contract  ${c.path}`);
    if (c.error && !c.changes.length) lines.push(`  ERROR ${c.error}`);
    for (const ch of c.changes) {
      const sym = ch.op === "add" ? "+" : ch.op === "rename" ? "→" : "~";
      const what = ch.op === "rename" ? `${ch.from} → ${ch.path}` : ch.op === "migrate" ? `${ch.path}: ${describeValue(ch.from)} → ${describeValue(ch.value)}` : `${ch.path}: ${describeValue(ch.value)}`;
      lines.push(`  ${sym} ${what}  (${ch.reason})`);
    }
    for (const p of c.problems) lines.push(`  ! ${p}`);
    if (c.error && c.changes.length) lines.push(`  ERROR ${c.error}`);
    if (c.up_to_date) lines.push("  ✔ up to date with schema v1");
    else if (c.written) lines.push(`  ✔ wrote ${c.changes.length} change(s); contract validates`);
    else if (!c.error && c.changes.length) lines.push(`  ${c.changes.length} change(s) planned; user values are preserved. Re-run with --apply to write.`);
    lines.push("");
  }
  if (r.deps) lines.push(...formatDeps("deps", r.deps, r.mode === "apply"), "");
  if (r.self) lines.push(...formatDeps(`self  waypost-ui@${r.self.version}${r.self.dev_checkout ? " (source checkout)" : ""}`, r.self, r.mode === "apply"), "");
  lines.push(`upgrade: ${r.ok ? "OK" : "FAILED"}`);
  return lines.join("\n");
}

export function runUpgrade(opts: UpgradeOptions, env: UpgradeEnv = {}): number {
  const { code, report } = upgrade(opts, env);
  if (opts.format === "json") process.stdout.write(JSON.stringify(report, null, 2) + "\n");
  else process.stdout.write(formatUpgradeText(report) + "\n");
  return code;
}
