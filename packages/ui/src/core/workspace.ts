import fs from "node:fs";
import path from "node:path";
import fg from "fast-glob";
import type { Framework } from "./contract.js";

/** A package.json-bearing directory in the repo (root, `apps/*`, `packages/*`, …). */
export interface WorkspacePackage {
  /** Repo-relative POSIX dir ("" for the repo root). */
  dir: string;
  /** UI framework implied by its dependencies (undefined when it has none). */
  framework?: Framework;
  /** Root declares npm/yarn/pnpm workspaces. */
  workspaces: boolean;
}

/** Conventional web app locations, tried before other `apps/*` / `packages/*` entries. */
export const CONVENTIONAL_APP_DIRS = ["apps/web", "packages/web", "web", "frontend", "client"];

function readJson(file: string): Record<string, unknown> | undefined {
  try {
    return JSON.parse(fs.readFileSync(file, "utf8")) as Record<string, unknown>;
  } catch {
    return undefined;
  }
}

export function frameworkOfPackage(pkg: Record<string, unknown>): Framework | undefined {
  const deps = {
    ...(pkg.dependencies as object),
    ...(pkg.devDependencies as object),
    ...(pkg.peerDependencies as object),
  } as Record<string, string>;
  if (deps.expo || deps["expo-router"]) return "expo";
  if (deps.next) return "nextjs";
  if (deps.vite) return "vite";
  if (deps.react) return "react";
  return undefined;
}

const cache = new Map<string, WorkspacePackage[]>();

/**
 * Every package.json dir that can host UI: the root, conventional app dirs, then
 * `apps/*` and `packages/*` (sorted). Deterministic order; ignores build output.
 */
export function listPackages(root: string): WorkspacePackage[] {
  const key = path.resolve(root);
  const hit = cache.get(key);
  if (hit) return hit;
  const found = fg
    .sync(["package.json", "*/package.json", "apps/*/package.json", "packages/*/package.json"], {
      cwd: root,
      ignore: ["**/node_modules/**", "**/dist/**", "**/build/**", "**/.next/**", "**/.expo/**"],
    })
    .map((p) => path.posix.dirname(p).replace(/^\.$/, ""));
  const rank = (dir: string) => {
    if (dir === "") return 0;
    const i = CONVENTIONAL_APP_DIRS.indexOf(dir);
    if (i !== -1) return 1 + i;
    if (dir.startsWith("apps/")) return 10;
    if (dir.startsWith("packages/")) return 11;
    return 12;
  };
  const out = [...new Set(found)]
    // Top-level dirs (`web/`, `frontend/`) only count when they are conventional app dirs.
    .filter((d) => d === "" || d.includes("/") || CONVENTIONAL_APP_DIRS.includes(d))
    .sort((a, b) => rank(a) - rank(b) || a.localeCompare(b))
    .map((dir) => {
      const pkg = readJson(path.join(root, dir, "package.json"));
      const workspaces = Boolean(pkg && (pkg.workspaces || (dir === "" && fs.existsSync(path.join(root, "pnpm-workspace.yaml")))));
      return { dir, framework: pkg ? frameworkOfPackage(pkg) : undefined, workspaces };
    });
  cache.set(key, out);
  return out;
}

/** Drop the memoised package list (tests / long-lived processes after files change). */
export function clearPackageCache(): void {
  cache.clear();
}

/**
 * The primary UI package: a nested app wins over a workspace root (or a root
 * without UI framework deps); otherwise the root.
 */
export function primaryUiPackage(root: string): WorkspacePackage | undefined {
  const pkgs = listPackages(root);
  const rootPkg = pkgs.find((p) => p.dir === "");
  const nested = pkgs.filter((p) => p.dir !== "" && p.framework);
  // packages/* are usually libraries (packages/ui); prefer apps / conventional dirs.
  const nestedApp = nested.find((p) => !p.dir.startsWith("packages/") || p.dir === "packages/web") ?? nested[0];
  if (rootPkg?.framework && !rootPkg.workspaces) return rootPkg;
  if (nestedApp) return nestedApp;
  return rootPkg;
}

/** Framework governing a repo-relative file: its owning package's, else the contract fallback. */
export function frameworkForFile(root: string, rel: string, fallback: Framework): Framework {
  const owner = listPackages(root)
    .filter((p) => p.dir !== "" && (rel === p.dir || rel.startsWith(p.dir + "/")))
    .sort((a, b) => b.dir.length - a.dir.length)[0];
  if (owner?.framework) return owner.framework;
  if (fallback !== "unknown") return fallback;
  return listPackages(root).find((p) => p.dir === "")?.framework ?? fallback;
}
