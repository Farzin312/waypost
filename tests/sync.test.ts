import fs from "node:fs";
import path from "node:path";
import { describe, expect, it } from "vitest";
import { detect } from "../src/commands/init.js";
import { resolvePackageDir } from "../src/commands/upgrade.js";
import { parseContract } from "../src/core/contract.js";
import { discoverRoutes } from "../src/core/routes.js";
import { assertWaypostReport, commitAll, git, initGit, makeRepo, readJson, runCli, writeFiles, type ReportJson } from "./helpers.js";

interface SyncJson {
  schema_version: string;
  mode: string;
  framework: string;
  discovered: Array<{ route: string; file: string; router: string; dynamic: boolean }>;
  drift: Array<{ kind: string; target?: string; field?: string; actionable: boolean; fixable: boolean; message: string }>;
  applied: string[];
  ok: boolean;
}

const CONTRACT = `# Top comment — keep me
schema_version: "1"
framework: nextjs
tokens:
  sources:
    - src/styles/tokens.css # live tokens
    - src/styles/old-tokens.css # removed long ago
  dtcg_sources: []
  css_output: ""
art_slots:
  - "src/art/**" # never created
  - HeroArt
  - pattern: "src/components/sims/**"
    reason: physics sims
    review_after: 2020-01-01
shells:
  - id: app-shell
    file: src/components/AppShell.tsx
    routes: ["/**"]
    owns_heading: false
  - id: legacy-shell # deleted in the redesign
    file: src/components/LegacyShell.tsx
    routes: ["/legacy/**"]
    owns_heading: false
budgets:
  max_dom_nodes: 1800 # tuned for the map view
  max_transfer_kb: 450
routes:
  - path: /
    shell: app-shell
  - path: /legacy/home
    shell: legacy-shell
  - path: /blog/hello-world # served by blog/[slug]
  - path: /go/docs # proxied to the docs site by a rewrite
    custom: true
baseline: .waypost-ui.baseline.json
rules:
  tw_arbitrary_spacing:
    severity: "off"
    review_after: 2999-01-01
crutches:
  - id: legacy-modal-zindex
    summary: z-index hack for the third-party modal
    review_after: 2020-06-30
ignore: ["src/legacy/**"] # vendored
probe: { base_url: "http://localhost:3000", max_focus_steps: 10 }
`;

const DEBT_CSS = ".a { color: #101010; }\n.b { color: #202020; }\n.c { background: #303030; }\n";

const nextRepo = () =>
  makeRepo({
    "package.json": JSON.stringify({ name: "web", dependencies: { next: "15.0.0", react: "19.0.0" } }),
    "ui/contract.v1.yaml": CONTRACT,
    "src/styles/tokens.css": ":root { --ink: #111; }\n",
    "src/components/AppShell.tsx": "export function AppShell({ children }) { return <><header /> {children}</>; }\n",
    "src/components/sims/Orbit.tsx": 'export const Orbit = () => <svg fill="#f00" />;\n',
    "src/components/debt.css": DEBT_CSS,
    "src/app/layout.tsx": "export default function RootLayout({ children }) { return <html><body>{children}</body></html>; }\n",
    "src/app/page.tsx": "export default function Home() { return <main>Home</main>; }\n",
    "src/app/(marketing)/about/page.tsx": "export default function About() { return <main>About</main>; }\n",
    "src/app/(marketing)/pricing/page.jsx": "export default function Pricing() { return <main>Pricing</main>; }\n",
    "src/app/blog/[slug]/page.tsx": "export default function Post() { return null; }\n",
    "src/app/docs/[...slug]/page.tsx": "export default function Docs() { return null; }\n",
    "src/app/@modal/(.)photo/page.tsx": "export default function Intercept() { return null; }\n",
    "src/app/_components/Card/page.tsx": "export default function NotARoute() { return null; }\n",
    "src/app/api/health/route.ts": "export const GET = () => new Response('ok');\n",
  });

const kinds = (r: SyncJson) => r.drift.map((d) => `${d.kind} ${d.target ?? ""}`.trim()).sort();

describe("waypost-ui sync", () => {
  it("discovers App Router routes ((group) stripping, dynamic tagging, private/intercepting folders skipped)", () => {
    const dir = nextRepo();
    const routes = discoverRoutes(dir, "nextjs");
    expect(routes.map((r) => [r.route, r.dynamic])).toEqual([
      ["/", false],
      ["/about", false],
      ["/blog/[slug]", true],
      ["/docs/[...slug]", true],
      ["/pricing", false],
    ]);
    expect(routes.find((r) => r.route === "/about")).toMatchObject({ file: "src/app/(marketing)/about/page.tsx", router: "next-app" });
  });

  it("preview → --check → --apply: registers routes, prunes stale entries with comments preserved, tightens then graduates the baseline", () => {
    const dir = nextRepo();
    // /legacy/home WAS file-backed (git history shows its page being deleted) → safe to prune.
    initGit(dir);
    writeFiles(dir, { "src/app/legacy/home/page.tsx": "export default function Legacy() { return null; }\n" });
    commitAll(dir, "legacy page");
    git(dir, "rm", "-q", "src/app/legacy/home/page.tsx");
    commitAll(dir, "drop legacy page");
    const file = path.join(dir, "ui/contract.v1.yaml");
    const baselineFile = path.join(dir, ".waypost-ui.baseline.json");
    expect(runCli(["static", "--dir", dir, "--update-baseline"]).status).toBe(0);
    expect(readJson<{ entries: unknown[] }>(baselineFile).entries).toHaveLength(3);
    // Fix one raw color → the baseline can shrink.
    fs.writeFileSync(path.join(dir, "src/components/debt.css"), DEBT_CSS.replace("#101010", "var(--ink)"));

    // Static surfaces growth advisories without failing the (valid) change.
    const reportPath = path.join(dir, ".waypost/ui-static.findings.json");
    const st = runCli(["static", "--dir", dir], { env: { WAYPOST_REPORT_PATH: reportPath } });
    expect(st.status, st.stdout).toBe(0);
    const stReport = assertWaypostReport(readJson(reportPath));
    const adv = (code: string) => stReport.findings.filter((f) => f.code === code);
    expect(adv("ui_unregistered_routes")).toEqual([
      expect.objectContaining({ severity: "info", path: "ui/contract.v1.yaml", message: expect.stringContaining("/about, /pricing") }),
    ]);
    expect(adv("ui_baseline_shrink")[0]).toMatchObject({ severity: "info", path: ".waypost-ui.baseline.json" });
    expect(adv("ui_crutch_expired").map((f) => f.severity)).toEqual(["warning", "warning"]);
    const crutchText = adv("ui_crutch_expired").map((f) => f.message).join("\n");
    expect(crutchText).toContain('UI crutch "legacy-modal-zindex"');
    expect(crutchText).toContain('Art slot "src/components/sims/**" (physics sims) was due for review on 2020-01-01');
    expect(stReport.findings.filter((f) => f.severity === "error")).toEqual([]);

    // Preview (default): reports, never writes, exits 0.
    const preview = runCli(["sync", "--dir", dir, "--format", "json"]);
    expect(preview.status, preview.stderr).toBe(0);
    const p = JSON.parse(preview.stdout) as SyncJson;
    expect(p.mode).toBe("preview");
    expect(p.ok).toBe(false);
    expect(kinds(p)).toEqual([
      "baseline_shrink .waypost-ui.baseline.json",
      "empty_art_slot src/art/**",
      "expired_ui_crutch legacy-modal-zindex",
      "expired_ui_crutch src/components/sims/**",
      "stale_route /legacy/home",
      "stale_shell_file legacy-shell",
      "stale_token_source src/styles/old-tokens.css",
      "unregistered_route /about",
      "unregistered_route /pricing",
    ]);
    // /blog/hello-world is backed by blog/[slug]; the rules override is not yet due.
    expect(p.drift.some((d) => d.target === "/blog/hello-world" || d.target === "tw_arbitrary_spacing")).toBe(false);
    expect(fs.readFileSync(file, "utf8")).toBe(CONTRACT);
    const text = runCli(["sync", "--dir", dir]);
    expect(text.status).toBe(0);
    expect(text.stdout).toContain("waypost-ui sync: DRIFT");
    expect(text.stdout).toContain("Re-run with --apply");

    // --check gates CI.
    expect(runCli(["sync", "--dir", dir, "--check"]).status).toBe(1);
    expect(runCli(["sync", "--dir", dir, "--check", "--apply"]).status).not.toBe(0); // mutually exclusive

    // --apply fixes everything mechanical; expired crutches need a human → still exits 1.
    const applied = runCli(["sync", "--dir", dir, "--apply", "--format", "json"]);
    expect(applied.status, applied.stdout).toBe(1);
    const a = JSON.parse(applied.stdout) as SyncJson;
    expect(a.applied).toEqual(
      expect.arrayContaining([
        'ui/contract.v1.yaml: removed shell "legacy-shell" (file no longer exists)',
        'ui/contract.v1.yaml: removed tokens.sources "src/styles/old-tokens.css" (matches no files)',
        'ui/contract.v1.yaml: removed art slot "src/art/**" (matches no files)',
        "ui/contract.v1.yaml: removed stale route /legacy/home (no backing page)",
        "ui/contract.v1.yaml: registered route /about (shell app-shell)",
        "ui/contract.v1.yaml: registered route /pricing (shell app-shell)",
        "tightened .waypost-ui.baseline.json (2 entries)",
      ]),
    );
    const after = fs.readFileSync(file, "utf8");
    const c = parseContract(after);
    // The custom (rewritten) route is never pruned.
    expect(c.routes.map((r) => r.path)).toEqual(["/", "/blog/hello-world", "/go/docs", "/about", "/pricing"]);
    expect(c.routes[2]).toEqual({ path: "/go/docs", custom: true });
    expect(c.routes[3]).toEqual({ path: "/about", shell: "app-shell" });
    expect(c.shells.map((s) => s.id)).toEqual(["app-shell"]);
    expect(c.tokens.sources).toEqual(["src/styles/tokens.css"]);
    expect(c.art_slots).toEqual(["HeroArt", "src/components/sims/**"]);
    expect(c.art_slot_entries[1]).toEqual({ pattern: "src/components/sims/**", reason: "physics sims", review_after: "2020-01-01" });
    // Every customisation survives: budgets, rules (object form), crutches, ignore, probe.
    expect(c.budgets.max_dom_nodes).toBe(1800);
    expect(c.budgets.max_transfer_kb).toBe(450);
    expect(c.rules).toEqual({ tw_arbitrary_spacing: "off" });
    expect(c.rule_reviews).toEqual({ tw_arbitrary_spacing: "2999-01-01" });
    expect(c.crutches).toEqual([{ id: "legacy-modal-zindex", summary: "z-index hack for the third-party modal", review_after: "2020-06-30" }]);
    expect(c.ignore).toEqual(["src/legacy/**"]);
    expect(c.probe.max_focus_steps).toBe(10);
    // Comments preserved.
    for (const comment of ["# Top comment — keep me", "# live tokens", "# tuned for the map view", "# served by blog/[slug]", "# vendored"]) {
      expect(after, comment).toContain(comment);
    }
    expect(after).not.toContain("old-tokens");
    expect(after).not.toContain("LegacyShell");
    expect(fs.readdirSync(path.join(dir, "ui"))).toEqual(["contract.v1.yaml"]); // atomic: no temp files
    expect(readJson<{ entries: Array<{ count: number }> }>(baselineFile).entries).toHaveLength(2);

    // Only the human-owned drift remains.
    const recheck = JSON.parse(runCli(["sync", "--dir", dir, "--format", "json"]).stdout) as SyncJson;
    expect(kinds(recheck)).toEqual(["expired_ui_crutch legacy-modal-zindex", "expired_ui_crutch src/components/sims/**"]);
    fs.writeFileSync(file, after.replaceAll("2020-01-01", "2999-01-01").replaceAll("2020-06-30", "2999-06-30"));
    const green = runCli(["sync", "--dir", dir, "--check"]);
    expect(green.status, green.stdout).toBe(0);
    expect(green.stdout).toContain("are in sync");

    // Fix the rest of the debt → baseline graduates (file removed).
    fs.writeFileSync(path.join(dir, "src/components/debt.css"), ".a { color: var(--ink); }\n");
    const grad = JSON.parse(runCli(["sync", "--dir", dir, "--check", "--format", "json"]).stdout) as SyncJson;
    expect(kinds(grad)).toEqual(["baseline_graduate .waypost-ui.baseline.json"]);
    const st2 = assertWaypostReport(JSON.parse(runCli(["static", "--dir", dir, "--format", "json"]).stdout) as ReportJson);
    expect(st2.findings.find((f) => f.code === "ui_baseline_shrink")?.message).toContain("can graduate");
    const done = runCli(["sync", "--dir", dir, "--apply", "--format", "json"]);
    expect(done.status, done.stdout).toBe(0);
    expect((JSON.parse(done.stdout) as SyncJson).applied).toEqual(["graduated baseline: removed .waypost-ui.baseline.json"]);
    expect(fs.existsSync(baselineFile)).toBe(false);
    expect(runCli(["sync", "--dir", dir, "--check"]).status).toBe(0);
    const final = runCli(["static", "--dir", dir, "--format", "json"]);
    expect(final.status).toBe(0);
    expect(JSON.parse(final.stdout).findings).toEqual([]);
  });

  it("monorepo: Pages Router (apps/web) + Expo Router (apps/mobile), string-style routes, init/upgrade package detection", () => {
    const dir = makeRepo({
      "package.json": JSON.stringify({ name: "mono", private: true, workspaces: ["apps/*", "packages/*"], devDependencies: { react: "19.0.0" } }),
      "packages/ui/package.json": JSON.stringify({ name: "@acme/ui", peerDependencies: { react: "19.0.0" } }),
      "packages/ui/src/Button.tsx": "export const Button = () => null;\n",
      "apps/web/package.json": JSON.stringify({ name: "web", dependencies: { next: "15.0.0", react: "19.0.0" } }),
      "apps/web/pages/_app.tsx": "export default function App() { return null; }\n",
      "apps/web/pages/_document.tsx": "export default function Doc() { return null; }\n",
      "apps/web/pages/index.tsx": "export default function Home() { return null; }\n",
      "apps/web/pages/about.tsx": "export default function About() { return null; }\n",
      "apps/web/pages/blog/[id].tsx": "export default function Post() { return null; }\n",
      "apps/web/pages/api/hello.tsx": "export default function handler() {}\n",
      "apps/mobile/package.json": JSON.stringify({ name: "mobile", dependencies: { expo: "~53.0.0", "react-native": "0.79.0" } }),
      "apps/mobile/app/_layout.tsx": "export default function Layout() { return null; }\n",
      "apps/mobile/app/(tabs)/_layout.tsx": "export default function Tabs() { return null; }\n",
      "apps/mobile/app/(tabs)/index.tsx": "export default function Home() { return null; }\n",
      "apps/mobile/app/(tabs)/settings.tsx": "export default function Settings() { return null; }\n",
      "apps/mobile/app/profile/[id].tsx": "export default function Profile() { return null; }\n",
      "apps/mobile/app/+not-found.tsx": "export default function NotFound() { return null; }\n",
      "apps/mobile/app/+html.tsx": "export default function Html() { return null; }\n",
      // A Vite-style component folder named pages/ in a non-Next package is not a router.
      "packages/ui/src/pages/Gallery.tsx": "export const Gallery = () => null;\n",
      "ui/contract.v1.yaml": 'schema_version: "1"\nframework: nextjs\nroutes:\n  - / # home\n  - /gone\n',
      "apps/web/pages/gone.tsx": "export default function Gone() { return null; }\n",
    });
    // /gone was mapped at HEAD; its page is deleted in the working tree → prunable.
    initGit(dir);
    commitAll(dir, "init");
    fs.rmSync(path.join(dir, "apps/web/pages/gone.tsx"));
    const routes = discoverRoutes(dir, "nextjs");
    expect(routes.map((r) => `${r.router} ${r.route} ${r.file}`)).toEqual([
      "expo-router / apps/mobile/app/(tabs)/index.tsx",
      "next-pages / apps/web/pages/index.tsx",
      "next-pages /about apps/web/pages/about.tsx",
      "next-pages /blog/[id] apps/web/pages/blog/[id].tsx",
      "expo-router /profile/[id] apps/mobile/app/profile/[id].tsx",
      "expo-router /settings apps/mobile/app/(tabs)/settings.tsx",
    ]);

    // init / upgrade --deps pick the nested web app over the workspace root and packages/ui.
    const d = detect(dir);
    expect(d.framework).toBe("nextjs");
    expect(d.routes).toEqual(["/", "/about", "/settings"]);
    expect(path.relative(dir, resolvePackageDir(dir))).toBe(path.join("apps", "web"));

    const res = runCli(["sync", "--dir", dir, "--check", "--format", "json"]);
    expect(res.status).toBe(1);
    const r = JSON.parse(res.stdout) as SyncJson;
    expect(kinds(r)).toEqual(["stale_route /gone", "unregistered_route /about", "unregistered_route /settings"]);

    expect(runCli(["sync", "--dir", dir, "--apply"]).status).toBe(0);
    const text = fs.readFileSync(path.join(dir, "ui/contract.v1.yaml"), "utf8");
    expect(text).toContain("- / # home");
    expect(parseContract(text).routes.map((x) => x.path)).toEqual(["/", "/about", "/settings"]);
    expect(text).toMatch(/- \/about\n\s+- \/settings/); // string style kept
    expect(runCli(["sync", "--dir", dir, "--check"]).status).toBe(0);
  });

  it("never flags custom routes as stale without file-system routing (html / vite) and handles missing contracts", () => {
    const dir = makeRepo({
      "package.json": JSON.stringify({ name: "site", devDependencies: { vite: "7.0.0" } }),
      "index.html": "<!doctype html><title>x</title>",
      "src/pages/Home.tsx": "export const Home = () => null;\n",
      "ui/contract.v1.yaml": 'schema_version: "1"\nframework: vite\nroutes: ["/", "/pricing", "/app/settings"]\n',
    });
    const ok = runCli(["sync", "--dir", dir, "--check", "--format", "json"]);
    expect(ok.status, ok.stdout).toBe(0);
    expect(JSON.parse(ok.stdout)).toMatchObject({ discovered: [], drift: [], ok: true });

    const empty = makeRepo({});
    const missing = runCli(["sync", "--dir", empty, "--format", "json"]);
    expect(missing.status).toBe(2);
    expect(JSON.parse(missing.stdout).error).toContain("waypost-ui init");
  });

  it("validates crutch / review_after dates in the contract", () => {
    expect(() =>
      parseContract('schema_version: "1"\ncrutches:\n  - { id: x, summary: y, review_after: "next week" }\n  - { id: z, summary: w }\nart_slots:\n  - { pattern: a/**, review_after: 2026-02-30 }\n'),
    ).toThrow(/art_slots\[0\]\.review_after must be a date[\s\S]*crutches\[0\]\.review_after must be a date[\s\S]*crutches\[1\] needs review_after/);
    const c = parseContract('schema_version: "1"\nbudgets: { max_dom_nodes: 900 }\n');
    expect(c.budgets.max_dom_nodes).toBe(900);
    expect(c.budgets.max_transfer_kb).toBe(600);
  });

  it("drift checks run in the same repo after edits (writeFiles helper sanity)", () => {
    const dir = nextRepo();
    writeFiles(dir, { "src/app/contact/page.tsx": "export default function C() { return null; }\n" });
    const r = JSON.parse(runCli(["sync", "--dir", dir, "--format", "json"]).stdout) as SyncJson;
    expect(r.drift.filter((d) => d.kind === "unregistered_route").map((d) => d.target)).toEqual(["/about", "/contact", "/pricing"]);
  });
});
