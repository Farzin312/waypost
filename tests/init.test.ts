import fs from "node:fs";
import path from "node:path";
import { describe, expect, it } from "vitest";
import { parseContract } from "../src/core/contract.js";
import { detect } from "../src/commands/init.js";
import { makeRepo, runCli } from "./helpers.js";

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
      "## Intent",
      "## References (Borrow / Avoid)",
      "## Riskiest Spike",
      "## Shells",
      "## Art slots",
      "## Tokens",
      "## Explorations",
    ]);
    expect(shape.trimEnd().split("\n").length).toBeLessThanOrEqual(45); // stays a one-screen brief
    expect(shape).toContain("--fixture <data.json>");

    expect(runCli(["init", "--dir", dir, "--force"]).status).toBe(0);
    expect(fs.readFileSync(file, "utf8")).not.toContain("# hand edited");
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
