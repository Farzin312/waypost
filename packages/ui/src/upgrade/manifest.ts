import fs from "node:fs";
import path from "node:path";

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
