import fg from "fast-glob";
import type { Framework } from "./contract.js";
import { DEFAULT_IGNORE, TEST_IGNORE } from "./files.js";
import { frameworkForFile } from "./workspace.js";

export type Router = "next-app" | "next-pages" | "expo-router";

/** A route discovered from file-system routing conventions. */
export interface DiscoveredRoute {
  /** URL route, e.g. `/`, `/about`, `/blog/[slug]`. Route groups and parallel slots are stripped. */
  route: string;
  /** Repo-relative POSIX path of the backing page file. */
  file: string;
  router: Router;
  /** Contains `[param]`, `[...catchAll]` or `[[...optional]]` segments. */
  dynamic: boolean;
}

/** Where routers live: repo root, `src/`, and monorepo `apps/*` (with or without `src/`). */
const ROUTER_BASES = ["", "src/", "apps/*/", "apps/*/src/"];
const SCRIPT_EXT = "{tsx,jsx,ts,js}";

const ignore = [...DEFAULT_IGNORE, ...TEST_IGNORE];

function cleanSegments(p: string): string[] | undefined {
  const out: string[] = [];
  for (const seg of p.split("/")) {
    if (!seg) continue;
    // Next.js intercepting routes ((.)photo, (..)(..)x) are overlays, not addressable routes.
    if (/^\(\.{1,3}\)/.test(seg)) return undefined;
    // Route groups `(marketing)` and parallel-route slots `@modal` don't appear in the URL.
    if (/^\(.*\)$/.test(seg) || seg.startsWith("@")) continue;
    // App Router private folders (`_components`) are not routable.
    if (seg.startsWith("_")) return undefined;
    out.push(seg);
  }
  return out;
}

function toRoute(p: string): string | undefined {
  const segs = cleanSegments(p);
  if (!segs) return undefined;
  return "/" + segs.join("/");
}

/** Map one file to a route for the given router (undefined when the file is not a page). */
export function fileRoute(rel: string, router: Router): string | undefined {
  if (router === "next-app") {
    const m = /(?:^|\/)app\/((?:.+\/)?)page\.[cm]?[jt]sx?$/.exec(rel);
    return m ? toRoute(m[1] ?? "") : undefined;
  }
  if (router === "next-pages") {
    const m = /(?:^|\/)pages\/(.+)\.[cm]?[jt]sx?$/.exec(rel);
    if (!m) return undefined;
    const p = m[1] ?? "";
    if (p === "api" || p.startsWith("api/") || /(^|\/)_(app|document|error)$/.test(p) || /^(404|500)$/.test(p)) return undefined;
    return toRoute(p.replace(/(^|\/)index$/, ""));
  }
  const m = /(?:^|\/)app\/(.+)\.[cm]?[jt]sx?$/.exec(rel);
  if (!m) return undefined;
  const p = m[1] ?? "";
  const base = p.split("/").pop() ?? "";
  // Expo Router: _layout, +html, +not-found, +native-intent, foo+api are not screens.
  if (base.startsWith("_") || base.includes("+")) return undefined;
  return toRoute(p.replace(/(^|\/)index$/, ""));
}

export const isDynamicRoute = (route: string): boolean => /\[[^\]]+\]/.test(route);

/** Compile a (possibly dynamic) discovered route into a matcher for concrete URL paths. */
export function routeRegex(route: string): RegExp {
  const segs = route.split("/").filter(Boolean);
  let re = "^";
  for (const seg of segs) {
    if (/^\[\[\.\.\.[^\]]+\]\]$/.test(seg)) re += "(?:/.*)?";
    else if (/^\[\.\.\.[^\]]+\]$/.test(seg)) re += "/.+";
    else re += "/" + seg.replace(/\[[^\]]+\]/g, "\u0000").replace(/[.*+?^${}()|[\]\\]/g, "\\$&").replace(/\u0000/g, "[^/]+");
  }
  return new RegExp(re === "^" ? "^/?$" : `${re}/?$`);
}

/** Normalise a contract route (`/about/`, `/x?y=1#z`) for comparison. */
export function normalizeDeclaredRoute(p: string): string {
  const bare = p.replace(/[?#].*$/, "");
  const trimmed = bare.length > 1 ? bare.replace(/\/+$/, "") : bare;
  return trimmed || "/";
}

/** Find the discovered route backing a concrete (or literally declared dynamic) path. */
export function matchDiscovered(routes: DiscoveredRoute[], declared: string): DiscoveredRoute | undefined {
  const p = normalizeDeclaredRoute(declared);
  return (
    routes.find((r) => r.route === p) ??
    routes.filter((r) => r.dynamic).find((r) => routeRegex(r.route).test(p))
  );
}

/**
 * Discover file-system routes for Next.js (App + Pages Router) and Expo Router,
 * including monorepo apps (`apps/web`, `apps/mobile`). Each file is interpreted with
 * the framework of its owning package (falling back to the contract framework), so a
 * Vite `src/pages/` component folder is never mistaken for a router.
 */
export function discoverRoutes(root: string, fallback: Framework): DiscoveredRoute[] {
  const fw = (rel: string) => frameworkForFile(root, rel, fallback);
  const out: DiscoveredRoute[] = [];
  const seen = new Set<string>();
  const add = (file: string, router: Router) => {
    const route = fileRoute(file, router);
    if (route === undefined) return;
    const key = `${router}\u0000${file}`;
    if (seen.has(key)) return;
    seen.add(key);
    out.push({ route, file, router, dynamic: isDynamicRoute(route) });
  };
  const glob = (pattern: string) => fg.sync(ROUTER_BASES.map((b) => b + pattern), { cwd: root, ignore, onlyFiles: true }).sort();

  for (const f of glob(`app/**/page.${SCRIPT_EXT}`)) {
    const framework = fw(f);
    // `page.tsx` is distinctive enough to trust when the framework is unknown.
    if (framework === "nextjs" || framework === "unknown") add(f, "next-app");
  }
  for (const f of glob(`pages/**/*.{tsx,jsx}`)) if (fw(f) === "nextjs") add(f, "next-pages");
  for (const f of glob(`app/**/*.{tsx,jsx}`)) if (fw(f) === "expo") add(f, "expo-router");

  return out.sort((a, b) => a.route.localeCompare(b.route) || a.file.localeCompare(b.file));
}

/**
 * Routes a FILE LIST would produce (e.g. a git tree or history), interpreting each file with the
 * framework of its owning package like {@link discoverRoutes}.
 */
export function routesFromFileList(root: string, files: readonly string[], fallback: Framework): DiscoveredRoute[] {
  const out: DiscoveredRoute[] = [];
  const seen = new Set<string>();
  for (const file of files) {
    if (/(^|\/)node_modules\//.test(file) || !/\.[cm]?[jt]sx?$/.test(file)) continue;
    const framework = frameworkForFile(root, file, fallback);
    const routers: Router[] =
      framework === "expo" ? ["expo-router"] : framework === "nextjs" ? ["next-app", "next-pages"] : framework === "unknown" ? ["next-app"] : [];
    for (const router of routers) {
      if (router === "next-pages" && !/\.(tsx|jsx)$/.test(file)) continue;
      if (router === "expo-router" && !/\.(tsx|jsx)$/.test(file)) continue;
      const route = fileRoute(file, router);
      if (route === undefined || seen.has(`${router}\u0000${file}`)) continue;
      seen.add(`${router}\u0000${file}`);
      out.push({ route, file, router, dynamic: isDynamicRoute(route) });
    }
  }
  return out;
}
