import fs from "node:fs";
import path from "node:path";
import fg from "fast-glob";
import {
  DEFAULT_CONTRACT_PATH,
  DEFAULT_VIEWPORTS,
  defaultContract,
  serializeContract,
  type Contract,
  type Framework,
  type ShellDef,
} from "../core/contract.js";
import { SHAPE_MD, SHAPE_PATH, STORY_MD, STORY_PATH } from "../core/briefs.js";
import { DEFAULT_IGNORE, TEST_IGNORE } from "../core/files.js";
import { discoverRoutes } from "../core/routes.js";
import { applyWrite, planWrite, type WritePlan } from "../core/safe-write.js";
import { listPackages, primaryUiPackage } from "../core/workspace.js";

export interface InitOptions {
  dir?: string;
  force?: boolean;
  withDesignDocs?: boolean;
  /** Also scaffold design/story.md; implies `withDesignDocs`. */
  story?: boolean;
  quiet?: boolean;
}

export interface Detection {
  framework: Framework;
  packageJsons: string[];
  tokenSources: string[];
  dtcgSources: string[];
  shells: ShellDef[];
  artSlots: string[];
  routes: string[];
  designMd?: string;
}

const ART_DIR_NAMES = ["sims", "sim", "mascot", "mascots", "icons", "illustrations", "illustration", "art", "artwork"];

function kebab(s: string): string {
  return s
    .replace(/([a-z0-9])([A-Z])/g, "$1-$2")
    .replace(/[^a-zA-Z0-9]+/g, "-")
    .replace(/^-+|-+$/g, "")
    .toLowerCase();
}

/** Static, read-only repository inspection. */
export function detect(root: string): Detection {
  const ignore = [...DEFAULT_IGNORE];
  // Monorepos: a nested app (apps/web, apps/mobile…) wins over a workspace root without UI deps.
  const packages = listPackages(root);
  const packageJsons = packages.map((p) => (p.dir ? `${p.dir}/package.json` : "package.json"));
  let framework: Framework = primaryUiPackage(root)?.framework ?? "unknown";
  if (framework === "unknown" && fs.existsSync(path.join(root, "index.html"))) framework = "html";

  const tokenCandidates = fg.sync(
    [
      "**/tokens.css",
      "**/tokens/*.css",
      "**/globals.css",
      "**/global.css",
      "**/theme/**/*.{css,ts,js}",
      "**/theme.{css,ts,js}",
      "**/tailwind.config.{js,cjs,mjs,ts}",
    ],
    { cwd: root, ignore: [...ignore, ...TEST_IGNORE] },
  );
  const tokenSources = tokenCandidates
    .filter((f) => {
      if (!/global\.css$|globals\.css$/.test(f)) return true;
      // globals.css counts as a token source only when it defines custom properties / @theme.
      const text = fs.readFileSync(path.join(root, f), "utf8");
      return /@theme\b|^\s*--[\w-]+\s*:/m.test(text);
    })
    .sort();
  const dtcgSources = fg.sync(["**/*.tokens.json", "**/tokens/*.json"], { cwd: root, ignore: [...ignore, "**/__fixtures__/**", "**/fixtures/**"] }).sort();

  const shellFiles = fg
    .sync(["**/layout.{tsx,jsx}", "**/_layout.{tsx,jsx}", "**/*Shell*.{tsx,jsx}", "**/*Nav*.{tsx,jsx}"], {
      cwd: root,
      ignore: [...ignore, "**/*.test.*", "**/*.spec.*", "**/*.stories.*"],
    })
    .sort((a, b) => a.split("/").length - b.split("/").length || a.localeCompare(b));
  const ids = new Set<string>();
  const shells: ShellDef[] = [];
  for (const file of shellFiles) {
    const base = path.basename(file).replace(/\.[jt]sx$/, "");
    let routes = ["/**"];
    let id = kebab(base);
    if (base === "layout" || base === "_layout") {
      const m = /(?:^|\/)app\/(.*?)\/?_?layout\.[jt]sx$/.exec(file);
      const routeDir = (m?.[1] ?? "").split("/").filter((s) => s && !/^\(.*\)$/.test(s));
      const groups = (m?.[1] ?? "").split("/").filter((s) => /^\(.*\)$/.test(s)).map((s) => s.slice(1, -1));
      routes = [routeDir.length ? `/${routeDir.join("/")}/**` : "/**"];
      id = ["layout", ...routeDir, ...groups].map(kebab).filter(Boolean).join("-") || "root-layout";
      if (id === "layout") id = "root-layout";
    }
    let unique = id;
    for (let i = 2; ids.has(unique); i++) unique = `${id}-${i}`;
    ids.add(unique);
    shells.push({ id: unique, file, routes, owns_heading: false });
  }

  const dirs = fg.sync(ART_DIR_NAMES.map((n) => `**/${n}`), { cwd: root, ignore, onlyDirectories: true }).sort();
  const artSlots = dirs.filter((d) => !dirs.some((o) => o !== d && d.startsWith(o + "/"))).map((d) => `${d}/**`);

  const routes = [...new Set(discoverRoutes(root, framework).filter((r) => !r.dynamic).map((r) => r.route))]
    .sort((a, b) => a.split("/").length - b.split("/").length || a.localeCompare(b))
    .slice(0, 12);

  const designMd = fs.existsSync(path.join(root, "DESIGN.md")) ? "DESIGN.md" : undefined;
  return { framework, packageJsons, tokenSources, dtcgSources, shells, artSlots, routes, designMd };
}

export function contractFromDetection(d: Detection): Contract {
  const rootShell = d.shells.find((s) => s.routes[0] === "/**");
  return defaultContract({
    framework: d.framework,
    tokens: { sources: d.tokenSources, dtcg_sources: d.dtcgSources, css_output: "" },
    art_slots: d.artSlots,
    shells: d.shells,
    routes: (d.routes.length ? d.routes : ["/"]).map((p) => ({
      path: p,
      ...(rootShell ? { shell: rootShell.id } : {}),
      viewports: [...DEFAULT_VIEWPORTS],
    })),
  });
}

const HEADER = `# waypost-ui contract (schema_version "1") — https://github.com/Farzin312/waypost/tree/main/packages/ui
# Deterministic UI policy for this repo. Nothing here mandates a palette, layout, or
# component library: raw colors are only checked outside tokens.sources and art_slots.
#   art_slots: path globs, directories, or component names where bespoke visuals stay 100% free.
#   shells:    files that own top-level <header>/<nav> chrome; page routes must not re-create it.
#   budgets:   runtime census limits used by \`waypost-ui probe\`.
#   probe.sharpness: \`probe\` also measures every picture, film and canvas on a large laptop, a monitor and a phone.
#              Change it when people enlarge pictures or a camera moves into them:
#              probe: { sharpness: { zoom: [{ selector: ".map img", factor: 2 }] } }`;

export const WAYPOST_SNIPPET = `checks:
  - id: ui-static
    command: "waypost-ui static"
    report: ".waypost/ui-static.findings.json"
    paths: ["src/**", "app/**", "apps/**", "**/*.html", "ui/**", ".waypost-ui.baseline.json"]
    required: true
    requires_bin: "waypost-ui"
    timeout_seconds: 300`;

export function runInit(opts: InitOptions): number {
  const root = path.resolve(opts.dir ?? ".");
  const log = (s: string) => {
    if (!opts.quiet) process.stdout.write(s + "\n");
  };
  if (!fs.existsSync(root)) {
    process.stderr.write(`waypost-ui init: directory not found: ${root}\n`);
    return 2;
  }
  const d = detect(root);
  const contract = contractFromDetection(d);
  const briefs: Array<[rel: string, text: string]> = [];
  if (opts.withDesignDocs || opts.story) briefs.push([SHAPE_PATH, SHAPE_MD]);
  if (opts.story) briefs.push([STORY_PATH, STORY_MD]);
  // Plan every target before writing any, so an unsafe path never leaves a half-initialised repo.
  let contractPlan: WritePlan;
  let briefPlans: Array<{ plan: WritePlan; text: string }>;
  try {
    contractPlan = planWrite(root, DEFAULT_CONTRACT_PATH, opts.force);
    briefPlans = briefs.map(([rel, text]) => ({ plan: planWrite(root, rel, opts.force), text }));
  } catch (err) {
    process.stderr.write(`waypost-ui init: ${(err as Error).message}; nothing written\n`);
    return 2;
  }
  const wrote = applyWrite(contractPlan, serializeContract(contract, HEADER));
  if (!wrote) log(`• ${DEFAULT_CONTRACT_PATH} already exists (use --force to overwrite); leaving it untouched.`);
  const newBriefs: string[] = [];
  for (const { plan, text } of briefPlans) {
    if (applyWrite(plan, text)) {
      newBriefs.push(plan.rel);
      log(`• wrote ${plan.rel}`);
    } else log(`• ${plan.rel} already exists; leaving it untouched.`);
  }
  const list = (xs: string[]) => (xs.length ? xs.join(", ") : "none");
  log(`${wrote ? "✔ wrote" : "•"} ${DEFAULT_CONTRACT_PATH}`);
  log(`  framework:     ${d.framework}${d.packageJsons.length ? ` (from ${d.packageJsons.join(", ")})` : ""}`);
  log(`  token sources: ${list(d.tokenSources)}`);
  log(`  DTCG tokens:   ${list(d.dtcgSources)}`);
  log(`  shells:        ${list(d.shells.map((s) => `${s.id} → ${s.file}`))}`);
  log(`  art slots:     ${list(d.artSlots)}`);
  log(`  routes:        ${list(contract.routes.map((r) => r.path))}`);
  log(`  DESIGN.md:     ${d.designMd ? "found (validated by `waypost-ui static` via @google/design.md)" : "not found"}`);
  log("\nNext steps:");
  if (newBriefs.length) log(`  0. Fill in ${newBriefs.join(" and ")} before writing product code.`);
  log("  1. Review ui/contract.v1.yaml (add art_slots for bespoke visuals; prune shells you don't want enforced).");
  log("  2. waypost-ui static --update-baseline   # snapshot existing debt, then ratchet down");
  log("  3. waypost-ui probe --url http://localhost:3000 --sheet .waypost-ui/sheet.png");
  log("\nSuggested .waypost.yaml check:\n");
  log(WAYPOST_SNIPPET);
  return 0;
}
