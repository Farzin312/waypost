import fs from "node:fs";
import path from "node:path";
import { describe, expect, it } from "vitest";
import { parseContract } from "../src/core/contract.js";
import { detect } from "../src/commands/init.js";
import { applyWrite, planWrite } from "../src/core/safe-write.js";
import { makeRepo, runCli, writeFiles } from "./helpers.js";

/** Every regular file (path → content); symlinks are listed by target and never followed. */
function snapshot(dir: string): Record<string, string> {
  const out: Record<string, string> = {};
  for (const e of fs.readdirSync(dir, { recursive: true, withFileTypes: true })) {
    const abs = path.join(e.parentPath, e.name);
    const rel = path.relative(dir, abs);
    if (e.isSymbolicLink()) out[rel] = `-> ${fs.readlinkSync(abs)}`;
    else if (e.isFile()) out[rel] = fs.readFileSync(abs, "utf8");
  }
  return out;
}

const nextRepo = () =>
  makeRepo({
    "package.json": JSON.stringify({ name: "web", dependencies: { next: "15.0.0", react: "19.0.0" } }),
    "src/styles/tokens.css": ":root { --color-bg: #fff; }\n",
    "src/app/globals.css": "@import 'tailwindcss';\n@theme { --color-brand: oklch(0.6 0.2 250); }\n",
    "src/app/layout.tsx": "export default function RootLayout({ children }) { return <html><body>{children}</body></html>; }\n",
    "src/app/page.tsx": "export default function Home() { return <main>Home</main>; }\n",
    "src/app/(marketing)/pricing/page.tsx": "export default function Pricing() { return <main>Pricing</main>; }\n",
    "src/app/dashboard/layout.tsx": "export default function L({ children }) { return children; }\n",
    "src/app/dashboard/page.tsx": "export default function D() { return <main>D</main>; }\n",
    "src/app/blog/[slug]/page.tsx": "export default function P() { return null; }\n",
    "src/components/AppShell.tsx": "export function AppShell() { return <header />; }\n",
    "src/components/sims/Orbit.tsx": "export const Orbit = () => <svg />;\n",
    "src/mascot/Wave.tsx": "export const Wave = () => null;\n",
    "tokens/brand.tokens.json": JSON.stringify({ color: { $type: "color", brand: { $value: "#ff0000" } } }),
    "DESIGN.md": "---\nname: Demo\n---\n## Overview\n",
  });

describe("waypost-ui init", () => {
  it("detects a Next.js app: tokens, DTCG, shells, art slots, static routes", () => {
    const dir = nextRepo();
    const d = detect(dir);
    expect(d.framework).toBe("nextjs");
    expect(d.tokenSources).toEqual(["src/app/globals.css", "src/styles/tokens.css"]);
    expect(d.dtcgSources).toEqual(["tokens/brand.tokens.json"]);
    expect(d.shells.map((s) => [s.id, s.file, s.routes[0]])).toEqual([
      ["root-layout", "src/app/layout.tsx", "/**"],
      ["app-shell", "src/components/AppShell.tsx", "/**"],
      ["layout-dashboard", "src/app/dashboard/layout.tsx", "/dashboard/**"],
    ]);
    expect(d.artSlots).toEqual(["src/components/sims/**", "src/mascot/**"]);
    expect(d.routes).toEqual(["/", "/dashboard", "/pricing"]);
    expect(d.designMd).toBe("DESIGN.md");
  });

  it("writes a valid schema_version 1 contract, never overwrites without --force, and prints a .waypost.yaml snippet", () => {
    const dir = nextRepo();
    const first = runCli(["init", "--dir", dir]);
    expect(first.status).toBe(0);
    expect(first.stdout).toContain("framework:     nextjs");
    expect(first.stdout).toContain('command: "waypost-ui static"');
    expect(first.stdout).toContain('report: ".waypost/ui-static.findings.json"');
    const file = path.join(dir, "ui/contract.v1.yaml");
    const text = fs.readFileSync(file, "utf8");
    expect(text).toContain('schema_version: "1"');
    expect(text).toContain("https://github.com/Farzin312/waypost/tree/main/packages/ui");
    const contract = parseContract(text);
    expect(contract.framework).toBe("nextjs");
    expect(contract.tokens.sources).toContain("src/styles/tokens.css");
    expect(contract.art_slots).toContain("src/components/sims/**");
    expect(contract.budgets.min_touch_target_px).toBe(44);
    expect(contract.routes[0]).toEqual({ path: "/", shell: "root-layout", viewports: ["1440x900", "390x844"] });
    expect(contract.baseline).toBe(".waypost-ui.baseline.json");
    expect(fs.existsSync(path.join(dir, "design/shape.md"))).toBe(false);

    fs.writeFileSync(file, "# hand edited\n" + text);
    const second = runCli(["init", "--dir", dir, "--with-design-docs"]);
    expect(second.status).toBe(0);
    expect(second.stdout).toContain("already exists");
    expect(fs.readFileSync(file, "utf8")).toContain("# hand edited");
    const shape = fs.readFileSync(path.join(dir, "design/shape.md"), "utf8");
    expect(shape.match(/^## .+$/gm)).toEqual([
      "## Users & Jobs",
      "## Success",
      "## Navigation & Flows",
      "## States",
      "## Scale & Fixtures",
      "## Hard Screen",
      "## References (Borrow / Avoid)",
      "## Riskiest Spike",
      "## System",
      "## Verification",
    ]);
    expect(shape.trimEnd().split("\n").length).toBeLessThanOrEqual(55); // stays a compact brief
    expect(fs.existsSync(path.join(dir, "design/story.md"))).toBe(false);
    expect(shape).toContain("--fixture <data.json>");

    expect(runCli(["init", "--dir", dir, "--force"]).status).toBe(0);
    expect(fs.readFileSync(file, "utf8")).not.toContain("# hand edited");
  });

  it("--story implies design docs, adds the story brief, and is idempotent", () => {
    const dir = nextRepo();
    const res = runCli(["init", "--dir", dir, "--story"]);
    expect(res.status).toBe(0);
    expect(res.stdout).toContain("Fill in design/shape.md and design/story.md");
    const story = fs.readFileSync(path.join(dir, "design/story.md"), "utf8");
    expect(story.match(/^## .+$/gm)).toEqual([
      "## Premise",
      "## Beats",
      "## Pacing",
      "## Interaction",
      "## Motion & Reduced Motion",
      "## Audio & Alternatives",
      "## Verification",
    ]);
    const before = snapshot(dir);
    expect(before["design/shape.md"]).toContain("# Shape");
    const again = runCli(["init", "--dir", dir, "--story"]);
    expect(again.status).toBe(0);
    expect(again.stdout).not.toContain("wrote");
    expect(again.stdout).not.toContain("Fill in");
    expect(snapshot(dir)).toEqual(before);
  });

  it("keeps a hand-written brief byte for byte when --story is added later; only --force replaces it", () => {
    const dir = nextRepo();
    const manual = "# Our brief\r\n\r\nno trailing newline";
    writeFiles(dir, { "design/shape.md": manual });
    const res = runCli(["init", "--dir", dir, "--story"]);
    expect(res.status).toBe(0);
    expect(res.stdout).toContain("design/shape.md already exists; leaving it untouched.");
    expect(snapshot(dir)["design/shape.md"]).toBe(manual);
    expect(snapshot(dir)["design/story.md"]).toContain("# Story");

    expect(runCli(["init", "--dir", dir, "--story", "--force"]).status).toBe(0);
    const after = snapshot(dir);
    expect(after["design/shape.md"]).toContain("# Shape");
    expect(Object.keys(after).filter((f) => f.endsWith(".tmp"))).toEqual([]);
  });

  it.each([
    ["ui directory", "ui", "dir"],
    ["design directory", "design", "dir"],
    ["dangling design directory", "design", "dangling"],
    ["dangling contract", "ui/contract.v1.yaml", "dangling"],
    ["dangling brief", "design/shape.md", "dangling"],
    ["dangling story", "design/story.md", "dangling"],
  ])("refuses an escaping symlink and writes nothing: %s", (_name, link, kind) => {
    const outside = makeRepo({ "real/keep.txt": "keep" });
    const dir = nextRepo();
    fs.mkdirSync(path.dirname(path.join(dir, link)), { recursive: true });
    fs.symlinkSync(path.join(outside, kind === "dir" ? "real" : "missing"), path.join(dir, link));
    const before = snapshot(dir);
    const res = runCli(["init", "--dir", dir, "--story"]);
    expect(res.status).toBe(2);
    expect(res.stderr).toMatch(/refusing to write .*symlink.*nothing written/);
    expect(snapshot(dir)).toEqual(before);
    expect(snapshot(outside)).toEqual({ "real/keep.txt": "keep" });
  });

  it("--force never writes through a file symlink that leaves the project", () => {
    const outside = makeRepo({ "notes.md": "private notes" });
    const dir = nextRepo();
    fs.mkdirSync(path.join(dir, "design"));
    fs.symlinkSync(path.join(outside, "notes.md"), path.join(dir, "design/shape.md"));
    expect(runCli(["init", "--dir", dir, "--with-design-docs", "--force"]).status).toBe(2);
    expect(snapshot(outside)).toEqual({ "notes.md": "private notes" });
    expect(fs.existsSync(path.join(dir, "ui"))).toBe(false);
  });

  it("follows symlinks that stay inside the project, including a symlinked project root", () => {
    const dir = nextRepo();
    fs.mkdirSync(path.join(dir, "docs/design"), { recursive: true });
    fs.symlinkSync("docs/design", path.join(dir, "design"));
    const alias = path.join(makeRepo({}), "alias");
    fs.symlinkSync(dir, alias);
    expect(runCli(["init", "--dir", alias, "--story"]).status).toBe(0);
    expect(fs.readdirSync(path.join(dir, "docs/design")).sort()).toEqual(["shape.md", "story.md"]);
    expect(fs.lstatSync(path.join(dir, "design")).isSymbolicLink()).toBe(true);
  });

  it("refuses when design is a file, without writing the contract", () => {
    const dir = nextRepo();
    writeFiles(dir, { design: "a file" });
    const res = runCli(["init", "--dir", dir, "--with-design-docs"]);
    expect(res.status).toBe(2);
    expect(res.stderr).toContain("design is not a directory");
    expect(fs.existsSync(path.join(dir, "ui"))).toBe(false);
  });

  it("keeps a file that appears between planning and writing", () => {
    const dir = makeRepo({});
    const plan = planWrite(dir, "design/shape.md");
    writeFiles(dir, { "design/shape.md": "theirs" });
    expect(applyWrite(plan, "ours")).toBe(false);
    expect(snapshot(dir)).toEqual({ "design/shape.md": "theirs" });
  });

  it("detects an Expo app in apps/* with Expo Router layout and theme folder", () => {
    const dir = makeRepo({
      "package.json": JSON.stringify({ name: "mono", private: true, workspaces: ["apps/*"] }),
      "apps/mobile/package.json": JSON.stringify({ name: "mobile", dependencies: { expo: "~53.0.0", "react-native": "0.79.0", react: "19.0.0" } }),
      "apps/mobile/app/_layout.tsx": "export default function Layout() { return null; }\n",
      "apps/mobile/app/index.tsx": "export default function Home() { return null; }\n",
      "apps/mobile/app/settings.tsx": "export default function Settings() { return null; }\n",
      "apps/mobile/src/theme/colors.ts": "export const colors = { bg: '#000' };\n",
      "apps/mobile/src/illustrations/Hero.tsx": "export const Hero = () => null;\n",
      "apps/mobile/src/components/TabNav.tsx": "export function TabNav() { return null; }\n",
    });
    const d = detect(dir);
    expect(d.framework).toBe("expo");
    expect(d.tokenSources).toEqual(["apps/mobile/src/theme/colors.ts"]);
    expect(d.shells.map((s) => s.file)).toEqual(["apps/mobile/app/_layout.tsx", "apps/mobile/src/components/TabNav.tsx"]);
    expect(d.artSlots).toEqual(["apps/mobile/src/illustrations/**"]);
    expect(d.routes).toEqual(["/", "/settings"]);

    const res = runCli(["init", "--dir", dir, "--format", "text"]);
    // init has no --format; commander rejects unknown options with a non-zero exit
    expect(res.status).not.toBe(0);
    expect(runCli(["init", "--dir", dir]).status).toBe(0);
    const contract = parseContract(fs.readFileSync(path.join(dir, "ui/contract.v1.yaml"), "utf8"));
    expect(contract.framework).toBe("expo");
    expect(contract.shells[0]).toMatchObject({ id: "root-layout", file: "apps/mobile/app/_layout.tsx", owns_heading: false });
  });

  it("rejects malformed contracts with every problem listed", () => {
    let message = "";
    try {
      parseContract('schema_version: "2"\nframework: angular\nbudgets: { max_radii: -1 }\ncolour: red\n');
    } catch (err) {
      message = (err as Error).message;
    }
    expect(message).toContain('schema_version must be "1"');
    expect(message).toContain("framework must be one of");
    expect(message).toContain("budgets.max_radii must be a non-negative number");
    expect(message).toContain('unknown top-level key "colour"');
  });
});
