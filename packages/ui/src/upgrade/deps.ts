import { spawnSync } from "node:child_process";
import fs from "node:fs";
import os from "node:os";
import path from "node:path";
import { classifyUpdate, parseSemver, type UpdateKind } from "./semver.js";

/* ------------------------------------------------------------------ process runner */

export interface ExecResult {
  status: number;
  stdout: string;
  stderr: string;
}
export interface ExecOptions {
  cwd: string;
  env?: NodeJS.ProcessEnv;
}
/** Injectable process runner (tests swap this for a fake; production uses spawnSync, no shell). */
export type Runner = (cmd: string, args: string[], opts: ExecOptions) => ExecResult;

export const defaultRunner: Runner = (cmd, args, opts) => {
  const res = spawnSync(cmd, args, {
    cwd: opts.cwd,
    env: opts.env ?? process.env,
    encoding: "utf8",
    maxBuffer: 256 * 1024 * 1024,
    shell: process.platform === "win32",
  });
  return {
    status: res.status ?? (res.error ? 127 : 1),
    stdout: res.stdout ?? "",
    stderr: (res.stderr ?? "") + (res.error ? `\n${res.error.message}` : ""),
  };
};

/** npm executable: `$WAYPOST_UI_NPM` (absolute path, used by tests/CI) or `npm` from PATH. */
export function npmBin(): string {
  return process.env.WAYPOST_UI_NPM || (process.platform === "win32" ? "npm.cmd" : "npm");
}

export const tail = (s: string, n = 12) => s.trim().split("\n").slice(-n).join("\n");

/* ------------------------------------------------------------------ package.json / lockfile */

export const DEP_TYPES = ["dependencies", "devDependencies", "optionalDependencies", "peerDependencies"] as const;
export type DepType = (typeof DEP_TYPES)[number];

export interface PackageJson {
  name?: string;
  version?: string;
  workspaces?: unknown;
  dependencies?: Record<string, string>;
  devDependencies?: Record<string, string>;
  optionalDependencies?: Record<string, string>;
  peerDependencies?: Record<string, string>;
}

export function readPackageJson(dir: string): PackageJson | undefined {
  const file = path.join(dir, "package.json");
  if (!fs.existsSync(file)) return undefined;
  try {
    return JSON.parse(fs.readFileSync(file, "utf8")) as PackageJson;
  } catch {
    return undefined;
  }
}

/** Lockfiles in npm's own precedence order: npm-shrinkwrap.json beats package-lock.json. */
export const LOCKFILES: Array<[string, string]> = [
  ["npm-shrinkwrap.json", "npm"],
  ["package-lock.json", "npm"],
  ["pnpm-lock.yaml", "pnpm"],
  ["yarn.lock", "yarn"],
  ["bun.lock", "bun"],
  ["bun.lockb", "bun"],
];

/** `"pnpm@9.1.0+sha…"` → `pnpm` (corepack `packageManager` field). */
export function managerFromField(v: unknown): string | undefined {
  if (typeof v !== "string") return undefined;
  const m = /^(npm|pnpm|yarn|bun)(?:@|$)/.exec(v.trim());
  return m?.[1];
}

export interface LockInfo {
  /** Primary lockfile (the one the package manager actually reads). */
  file?: string;
  /** Every lockfile present between the package and the repo root (all are snapshotted for rollback). */
  files: string[];
  manager: string;
  /** Where the manager was decided: `packageManager` field, a lockfile, or the npm default. */
  source: "packageManager" | "lockfile" | "default";
}

/**
 * Walk from `pkgDir` up to `stopAt` (inclusive) collecting lockfiles (npm workspaces keep it at the root).
 * The manager comes from the nearest `package.json` `packageManager` field, else the primary lockfile,
 * and only then defaults to npm.
 */
export function findLockfile(pkgDir: string, stopAt: string): LockInfo {
  let dir = path.resolve(pkgDir);
  const stop = path.resolve(stopAt);
  const files: string[] = [];
  let primary: { file: string; manager: string } | undefined;
  let declared: string | undefined;
  for (;;) {
    if (!declared) {
      const pj = readPackageJson(dir) as (PackageJson & { packageManager?: unknown }) | undefined;
      declared = managerFromField(pj?.packageManager);
    }
    for (const [name, manager] of LOCKFILES) {
      const f = path.join(dir, name);
      if (!fs.existsSync(f)) continue;
      files.push(f);
      if (!primary) primary = { file: f, manager };
    }
    if (dir === stop || dir === path.dirname(dir) || !dir.startsWith(stop)) break;
    dir = path.dirname(dir);
  }
  if (declared) return { ...(primary ? { file: primary.file } : {}), files, manager: declared, source: "packageManager" };
  if (primary) return { file: primary.file, files, manager: primary.manager, source: "lockfile" };
  return { files, manager: "npm", source: "default" };
}

/* ------------------------------------------------------------------ UI relevance */

const UI_EXACT = new Set([
  "react", "react-dom", "next", "vite", "vue", "svelte", "astro", "solid-js", "preact", "nuxt", "expo", "react-native",
  "tailwindcss", "postcss", "autoprefixer", "sass", "less", "lightningcss", "styled-components", "clsx", "classnames",
  "class-variance-authority", "tailwind-merge", "tailwindcss-animate", "framer-motion", "motion", "lucide-react",
  "playwright", "axe-core", "storybook", "style-dictionary", "stylelint", "sharp", "waypost-ui", "three", "d3",
  "recharts", "chart.js", "shadcn", "react-aria", "react-aria-components", "vitest", "jsdom", "happy-dom",
  "postcss-value-parser", "ts-morph", "@google/design.md", "@types/react", "@types/react-dom", "@types/react-native",
]);
const UI_PREFIX = [
  "@radix-ui/", "@headlessui/", "@tailwindcss/", "@vitejs/", "@storybook/", "@axe-core/", "@playwright/", "@testing-library/",
  "@emotion/", "@mui/", "@chakra-ui/", "@mantine/", "@sveltejs/", "@react-three/", "@heroicons/", "@fontsource/",
  "@floating-ui/", "@ark-ui/", "@shadcn/", "@expo/", "expo-", "react-native-", "stylelint-", "postcss-", "@react-aria/",
  "@react-spring/", "@vanilla-extract/", "@pandacss/", "@stitches/", "@tokens-studio/", "@vercel/og",
];

/** UI and visual-verification packages (frameworks, styling, components, motion, a11y/browser testing). */
export function isUiRelevant(name: string): boolean {
  return UI_EXACT.has(name) || UI_PREFIX.some((p) => name.startsWith(p));
}

/* ------------------------------------------------------------------ npm outdated */

export interface OutdatedEntry {
  current?: string;
  wanted?: string;
  latest?: string;
  dependent?: string;
  location?: string;
  type?: string;
}

/** Run `npm outdated --json`. npm exits 1 when anything is outdated; that is success here. */
export function npmOutdated(pkgDir: string, runner: Runner, npm = npmBin()): Record<string, OutdatedEntry> {
  const res = runner(npm, ["outdated", "--json"], { cwd: pkgDir });
  const out = res.stdout.trim();
  if (!out) {
    if (res.status === 0 || res.status === 1) return {};
    throw new Error(`npm outdated failed (exit ${res.status}): ${tail(res.stderr) || "no output"}`);
  }
  let parsed: unknown;
  try {
    parsed = JSON.parse(out);
  } catch {
    throw new Error(`npm outdated returned non-JSON output (exit ${res.status}): ${tail(out, 5)}`);
  }
  if (parsed && typeof parsed === "object" && !Array.isArray(parsed) && "error" in parsed) {
    const e = (parsed as { error: { summary?: string; code?: string } }).error;
    throw new Error(`npm outdated failed: ${e?.summary ?? e?.code ?? "unknown error"}`);
  }
  if (!parsed || typeof parsed !== "object" || Array.isArray(parsed)) throw new Error("npm outdated returned an unexpected JSON shape");
  const result: Record<string, OutdatedEntry> = {};
  for (const [name, v] of Object.entries(parsed as Record<string, unknown>)) {
    // Workspaces / duplicated locations make npm emit an array per package; keep the first.
    const entry = (Array.isArray(v) ? v[0] : v) as OutdatedEntry | undefined;
    if (entry && typeof entry === "object") result[name] = entry;
  }
  return result;
}

/* ------------------------------------------------------------------ classification */

export interface DepUpdate {
  name: string;
  type: DepType | "unknown";
  /** Range currently declared in package.json. */
  spec: string;
  current: string;
  wanted: string;
  latest: string;
  kind: UpdateKind;
  /** Exact version that would be installed (patch/minor) or the newest breaking version (major). */
  target: string;
  ui_relevant: boolean;
  /** True when `--apply` would install this update. */
  applicable: boolean;
  reason?: string;
}

export interface SkippedDep {
  name: string;
  current?: string;
  wanted?: string;
  latest?: string;
  reason: string;
}

export interface DepsPlan {
  patch: DepUpdate[];
  minor: DepUpdate[];
  major: DepUpdate[];
  skipped: SkippedDep[];
}

/** The save style of a managed range: `^x.y.z`, `~x.y.z` or exact `x.y.z`. Anything else is left alone. */
export function savePrefix(spec: string): "^" | "~" | "" | undefined {
  const s = spec.trim();
  const m = /^([\^~]?)(\d+\.\d+\.\d+(?:-[0-9A-Za-z.-]+)?)$/.exec(s) ?? /^([\^~])(\d+(?:\.\d+)?)$/.exec(s);
  if (!m) return undefined;
  return m[1] as "^" | "~" | "";
}

function depTypeOf(pkg: PackageJson, name: string): { type: DepType | "unknown"; spec: string } {
  for (const t of DEP_TYPES) {
    const spec = pkg[t]?.[name];
    if (typeof spec === "string") return { type: t, spec };
  }
  return { type: "unknown", spec: "" };
}

/**
 * Classify `npm outdated` output into patch / minor / major (caret semantics, see classifyUpdate).
 * Patch/minor targets are the newest non-prerelease version among `wanted`/`latest` that stays
 * caret-compatible with `current`. Major updates are reported, never applied.
 */
export function classifyOutdated(outdated: Record<string, OutdatedEntry>, pkg: PackageJson, opts: { uiOnly: boolean }): DepsPlan {
  const plan: DepsPlan = { patch: [], minor: [], major: [], skipped: [] };
  for (const name of Object.keys(outdated).sort()) {
    const e = outdated[name]!;
    const base = { name, current: e.current, wanted: e.wanted, latest: e.latest };
    const { type, spec } = depTypeOf(pkg, name);
    const cur = parseSemver(e.current);
    if (!cur) {
      plan.skipped.push({ ...base, reason: e.current ? `unrecognised installed version "${e.current}"` : "not installed (run npm install first)" });
      continue;
    }
    const ui = isUiRelevant(name);
    let safe: { v: string; kind: UpdateKind } | undefined;
    let major: string | undefined;
    for (const cand of [e.wanted, e.latest]) {
      const v = parseSemver(cand);
      if (!v || v.prerelease.length) continue;
      const kind = classifyUpdate(cur, v);
      if (!kind) continue;
      if (kind === "major") {
        if (!major || (parseSemver(major) && classifyUpdate(parseSemver(major)!, v))) major = v.raw;
      } else if (!safe || classifyUpdate(parseSemver(safe.v)!, v)) safe = { v: v.raw, kind };
    }
    if (!safe && !major) {
      plan.skipped.push({ ...base, reason: "no newer stable version (registry `latest` is not ahead of the installed version)" });
      continue;
    }
    const common = { name, type, spec, current: cur.raw, wanted: e.wanted ?? "", latest: e.latest ?? "", ui_relevant: ui };
    if (safe) {
      let reason: string | undefined;
      if (type === "unknown") reason = "not a direct dependency of this package.json";
      else if (type === "peerDependencies") reason = "peerDependencies ranges are a public contract; update them by hand";
      else if (savePrefix(spec) === undefined) reason = `range "${spec}" is not a plain ^/~/exact version; left for manual review`;
      else if (opts.uiOnly && !ui) reason = "not a UI/verification package (pass --all-deps to include it)";
      plan[safe.kind].push({ ...common, kind: safe.kind, target: safe.v, applicable: !reason, ...(reason ? { reason } : {}) });
    }
    if (major) plan.major.push({ ...common, kind: "major", target: major, applicable: false, reason: "major (breaking) updates are never auto-applied" });
  }
  return plan;
}

/* ------------------------------------------------------------------ git dirty check */

/**
 * Repo-relative dirty paths among `files` (empty when clean or when `dir` is not a git work tree).
 * Any other git failure is reported as `error` — callers must fail closed, never treat it as clean.
 */
export function dirtyFiles(dir: string, files: string[], runner: Runner): { git: boolean; dirty: string[]; error?: string } {
  const inside = runner("git", ["rev-parse", "--is-inside-work-tree"], { cwd: dir });
  if (inside.status !== 0 || inside.stdout.trim() !== "true") {
    if (/not a git repository/i.test(inside.stderr) || inside.stdout.trim() === "false") return { git: false, dirty: [] };
    return { git: false, dirty: [], error: `git rev-parse failed (exit ${inside.status}): ${tail(inside.stderr, 3) || "no output"}` };
  }
  const existing = files.filter((f) => fs.existsSync(f)).map((f) => path.relative(dir, f) || ".");
  if (!existing.length) return { git: true, dirty: [] };
  const st = runner("git", ["status", "--porcelain", "--", ...existing], { cwd: dir });
  if (st.status !== 0) return { git: true, dirty: [], error: `git status failed (exit ${st.status}): ${tail(st.stderr, 3) || "no output"}` };
  const dirty = st.stdout
    .split("\n")
    .map((l) => l.slice(3).trim())
    .filter(Boolean);
  return { git: true, dirty };
}

/* ------------------------------------------------------------------ apply with rollback */

export interface StepResult {
  name: string;
  ok: boolean;
  skipped?: boolean;
  detail?: string;
}

export interface ApplyResult {
  ok: boolean;
  /** Updates that were installed and kept (empty after a rollback). */
  applied: Array<{ name: string; from: string; to: string; kind: UpdateKind; type: string }>;
  /** Updates that were attempted (kept even after a rollback, for the explanation). */
  attempted: Array<{ name: string; from: string; to: string; kind: UpdateKind; type: string }>;
  install: StepResult[];
  verification: StepResult[];
  rolled_back: boolean;
  rollback?: { restored: string[]; resync: StepResult[] };
  error?: string;
  backup_dir?: string;
}

export interface ApplyContext {
  pkgDir: string;
  /** Primary lockfile (kept for compatibility; every entry of `lockfiles` is snapshotted too). */
  lockfile?: string;
  /** All lockfiles to snapshot and restore byte-for-byte. */
  lockfiles?: string[];
  runner: Runner;
  npm: string;
  log: (msg: string) => void;
  /** Runs after a successful install; any failing step triggers a rollback. */
  verify: () => StepResult[];
  /** Extra steps to run after the files are restored (e.g. rebuild). */
  afterRollback?: () => StepResult[];
}

function atomicWrite(file: string, data: Buffer): void {
  const tmp = `${file}.waypost-ui-${process.pid}.tmp`;
  fs.writeFileSync(tmp, data);
  fs.renameSync(tmp, file);
}

const NPM_LOCKS = new Set(["package-lock.json", "npm-shrinkwrap.json"]);

/** Install only the given (patch/minor) updates, verify, and restore package.json + every lockfile byte-for-byte on failure. */
export function applyUpdates(updates: DepUpdate[], ctx: ApplyContext): ApplyResult {
  const result: ApplyResult = { ok: false, applied: [], attempted: [], install: [], verification: [], rolled_back: false };
  if (!updates.length) {
    result.ok = true;
    return result;
  }
  const pkgFile = path.join(ctx.pkgDir, "package.json");
  // Snapshot the manifest plus EVERY lockfile name in the package dir and the primary lockfile's dir
  // (absent ones are recorded as null so a lockfile the install creates is removed again).
  const lockDir = ctx.lockfile ? path.dirname(ctx.lockfile) : ctx.pkgDir;
  const lockTargets = new Set<string>([...(ctx.lockfiles ?? []), ...(ctx.lockfile ? [ctx.lockfile] : [])]);
  for (const d of new Set([ctx.pkgDir, lockDir])) for (const [name] of LOCKFILES) lockTargets.add(path.join(d, name));
  const backup = new Map<string, Buffer | null>();
  backup.set(pkgFile, fs.readFileSync(pkgFile));
  for (const f of [...lockTargets].sort()) backup.set(f, fs.existsSync(f) ? fs.readFileSync(f) : null);
  const backupDir = fs.mkdtempSync(path.join(os.tmpdir(), "waypost-ui-upgrade-"));
  let n = 0;
  for (const [file, data] of backup) if (data) fs.writeFileSync(path.join(backupDir, `${n++}-${path.basename(file)}`), data);
  result.backup_dir = backupDir;

  const restoreBytes = (): string[] => {
    const restored: string[] = [];
    for (const [file, data] of backup) {
      if (data) atomicWrite(file, data);
      else if (fs.existsSync(file)) fs.rmSync(file);
      else continue;
      restored.push(path.relative(ctx.pkgDir, file).split(path.sep).join("/") || path.basename(file));
    }
    return restored;
  };
  const mismatched = (): string[] =>
    [...backup].filter(([file, data]) => (data ? !fs.existsSync(file) || !fs.readFileSync(file).equals(data) : fs.existsSync(file))).map(([file]) => path.basename(file));

  const rollback = (why: string): ApplyResult => {
    ctx.log(`✖ ${why} — rolling back package.json and lockfile(s)`);
    const resync: StepResult[] = [];
    let restored: string[] = [];
    try {
      restored = restoreBytes();
      // Lock-preserving resync: `npm ci` installs exactly what the restored lockfile says and never rewrites it.
      const npmLock = [...backup].find(([file, data]) => data && NPM_LOCKS.has(path.basename(file)));
      const [args, cwd, label] = npmLock
        ? [["ci", "--no-audit", "--no-fund"], path.dirname(npmLock[0]), "npm ci (resync node_modules from the restored lockfile)"]
        : [["install", "--no-audit", "--no-fund", "--no-package-lock"], ctx.pkgDir, "npm install --no-package-lock (resync without writing a lockfile)"];
      const r = ctx.runner(ctx.npm, args, { cwd });
      resync.push({ name: label, ok: r.status === 0, ...(r.status ? { detail: tail(r.stderr || r.stdout) } : {}) });
      if (ctx.afterRollback) resync.push(...ctx.afterRollback());
    } catch (err) {
      resync.push({ name: "rollback", ok: false, detail: (err as Error).message });
    }
    // Byte-for-byte proof: anything a resync/rebuild rewrote is restored again and reported.
    try {
      let bad = mismatched();
      if (bad.length) {
        restoreBytes();
        const still = mismatched();
        resync.push({
          name: "verify restored files byte-for-byte",
          ok: still.length === 0,
          detail: still.length ? `still differ: ${still.join(", ")}` : `re-restored ${bad.join(", ")} after resync rewrote them`,
        });
        bad = still;
      } else resync.push({ name: "verify restored files byte-for-byte", ok: true });
    } catch (err) {
      resync.push({ name: "verify restored files byte-for-byte", ok: false, detail: (err as Error).message });
    }
    result.rolled_back = true;
    result.applied = [];
    result.rollback = { restored, resync };
    result.error = why;
    result.ok = false;
    if (resync.every((s) => s.ok)) {
      fs.rmSync(backupDir, { recursive: true, force: true });
      delete result.backup_dir;
    }
    return result;
  };

  // Group by (dependency type, save style) so ranges keep their section and ^/~/exact style.
  result.attempted = updates.map((u) => ({ name: u.name, from: u.current, to: u.target, kind: u.kind, type: u.type }));
  const installed: ApplyResult["applied"] = [];
  try {
    const groups = new Map<string, DepUpdate[]>();
    for (const u of [...updates].sort((a, b) => a.name.localeCompare(b.name))) {
      const key = `${u.type}|${savePrefix(u.spec) ?? "^"}`;
      groups.set(key, [...(groups.get(key) ?? []), u]);
    }
    for (const [key, list] of groups) {
      const [type, prefix] = key.split("|") as [DepType, string];
      const flags = ["install", "--no-audit", "--no-fund"];
      if (type === "devDependencies") flags.push("--save-dev");
      else if (type === "optionalDependencies") flags.push("--save-optional");
      else flags.push("--save-prod");
      flags.push(prefix === "" ? "--save-exact" : `--save-prefix=${prefix}`);
      const specs = list.map((u) => `${u.name}@${u.target}`);
      const cmd = `npm ${[...flags, ...specs].join(" ")}`;
      ctx.log(`→ ${cmd}`);
      const r = ctx.runner(ctx.npm, [...flags, ...specs], { cwd: ctx.pkgDir });
      const ok = r.status === 0;
      result.install.push({ name: cmd, ok, ...(ok ? {} : { detail: tail(r.stderr || r.stdout) }) });
      if (!ok) return rollback(`install failed: ${cmd}`);
      for (const u of list) installed.push({ name: u.name, from: u.current, to: u.target, kind: u.kind, type: u.type });
    }

    ctx.log("→ verifying");
    result.verification = ctx.verify();
  } catch (err) {
    return rollback(`aborted by an exception: ${(err as Error).message.split("\n")[0]}`);
  }
  const failed = result.verification.find((s) => !s.ok && !s.skipped);
  if (failed) return rollback(`verification failed: ${failed.name}${failed.detail ? ` (${failed.detail.split("\n")[0]})` : ""}`);
  fs.rmSync(backupDir, { recursive: true, force: true });
  delete result.backup_dir;
  result.applied = installed;
  result.ok = true;
  return result;
}
