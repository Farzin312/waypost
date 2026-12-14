import fs from "node:fs";
import path from "node:path";
import { pathToFileURL } from "node:url";
import sharp from "sharp";
import { describe, expect, it } from "vitest";
import { makeRepo, REPO_ROOT, runCli, type CliResult } from "./helpers.js";

/** Preloaded into the CLI process: logs every module Node resolves, ESM and CommonJS, without changing resolution. */
const RECORDER = `
import { writeFileSync } from "node:fs";
import { registerHooks } from "node:module";
const urls = new Set();
registerHooks({
  resolve(specifier, context, nextResolve) {
    const resolved = nextResolve(specifier, context);
    urls.add(resolved.url);
    return resolved;
  },
});
process.on("exit", () => writeFileSync(process.env.WPUI_MODULE_LOG, JSON.stringify([...urls])));
`;

interface TracedRun extends CliResult {
  /** waypost-ui's own compiled modules other than the entry, relative to dist/. */
  own: string[];
  /** npm packages that were loaded. */
  packages: string[];
}

/** Run the compiled CLI and report what it loaded, so startup cost is checked without timing anything. */
function traceCli(args: string[], cwd?: string): TracedRun {
  const dir = makeRepo({ "recorder.mjs": RECORDER });
  const log = path.join(dir, "modules.json");
  const res = runCli(args, {
    cwd,
    env: { NODE_OPTIONS: `--import=${pathToFileURL(path.join(dir, "recorder.mjs")).href}`, WPUI_MODULE_LOG: log },
  });
  const urls = JSON.parse(fs.readFileSync(log, "utf8")) as string[];
  const dist = `${pathToFileURL(fs.realpathSync(path.join(REPO_ROOT, "dist"))).href}/`;
  const own = urls.filter((u) => u.startsWith(dist)).map((u) => u.slice(dist.length));
  const packages = urls.flatMap((u) => /.*\/node_modules\/((?:@[^/]+\/)?[^/]+)\//.exec(u)?.[1] ?? []);
  return { ...res, own: own.filter((m) => m !== "cli.js").sort(), packages: [...new Set(packages)].sort() };
}

describe("CLI startup", () => {
  it("--version prints the exact package version and loads only the argument parser", () => {
    const { version } = JSON.parse(fs.readFileSync(path.join(REPO_ROOT, "package.json"), "utf8")) as { version: string };
    const res = traceCli(["--version"]);
    expect(res).toEqual({ status: 0, stdout: `${version}\n`, stderr: "", own: [], packages: ["commander"] });
  });

  it.each([
    { args: ["--help"], usage: "Usage: waypost-ui [options] [command]" },
    { args: ["probe", "--help"], usage: "Usage: waypost-ui probe [options]" },
    { args: ["help", "static"], usage: "Usage: waypost-ui static [options]" },
  ])("$args prints help without loading command code", ({ args, usage }) => {
    const res = traceCli(args);
    expect(res).toMatchObject({ status: 0, stderr: "", own: [], packages: ["commander"] });
    expect(res.stdout).toContain(usage);
  });

  it("usage errors still exit 1 with help, without loading command code", () => {
    const res = traceCli(["sheet", "--inputs", "shots", "--out", "sheet.png", "--columns", "0"]);
    expect(res).toMatchObject({ status: 1, stdout: "", own: [], packages: ["commander"] });
    expect(res.stderr).toContain("must be a positive integer");
    expect(res.stderr).toContain("Usage: waypost-ui sheet [options]");
  });

  it("a command loads its own module, does its work, and leaves the other commands alone", async () => {
    const dir = makeRepo({ "shots/.keep": "" });
    await sharp({ create: { width: 40, height: 30, channels: 3, background: "#336699" } }).png().toFile(path.join(dir, "shots/home.png"));
    const res = traceCli(["sheet", "--inputs", "shots", "--out", "sheet.png"], dir);
    expect(res).toMatchObject({ status: 0, stderr: "", own: ["commands/sheet.js"] });
    expect(res.stdout).toContain("1 capture(s)");
    // Also proves the recorder sees heavy dependencies, so their absence above is meaningful.
    expect(res.packages).toContain("sharp");
    expect(res.packages).not.toContain("playwright");
    expect((await sharp(path.join(dir, "sheet.png")).metadata()).format).toBe("png");
  });

  it("a command's failure exit code survives the deferred import", () => {
    const dir = makeRepo({ "shots/.keep": "" });
    const res = traceCli(["sheet", "--inputs", "shots", "--out", "sheet.png"], dir);
    expect(res).toMatchObject({ status: 2, stdout: "", stderr: "waypost-ui sheet: no PNG files matched shots\n" });
  });
});
