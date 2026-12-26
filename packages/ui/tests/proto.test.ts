import fs from "node:fs";
import path from "node:path";
import { pathToFileURL } from "node:url";
import { chromium } from "playwright";
import sharp from "sharp";
import { describe, expect, it } from "vitest";
import { assertWaypostReport, makeRepo, readJson, runCli, runCliAsync } from "./helpers.js";

describe("waypost-ui proto", () => {
  it("proto new links live tokens; proto shoot captures desktop + mobile, checks, and builds a contact sheet", async () => {
    const dir = makeRepo({
      "ui/contract.v1.yaml": 'schema_version: "1"\ntokens:\n  sources:\n    - src/styles/tokens.css\n',
      "src/styles/tokens.css": ":root {\n  --color-bg: #0d1b2a;\n  --color-fg: #f1f5f9;\n  --color-accent: #fbbf24;\n}\n",
    });
    const created = runCli(["proto", "new", "Pricing Page", "--dir", dir]);
    expect(created.status, created.stderr).toBe(0);
    expect(created.stdout).toContain("open it in a browser, then: waypost-ui proto shoot ");
    const html = path.join(dir, "design/explore/pricing-page.html");
    const text = fs.readFileSync(html, "utf8");
    expect(text).toContain('<link rel="stylesheet" href="../../src/styles/tokens.css" />');
    expect(text).toContain("<title>Pricing Page · exploration</title>");
    expect(text).toContain("data-waypost-art");

    // Never clobbers without --force.
    expect(runCli(["proto", "new", "Pricing Page", "--dir", dir]).status).toBe(2);
    expect(runCli(["proto", "new", "Pricing Page", "--dir", dir, "--force"]).status).toBe(0);

    const out = path.join(dir, "shots");
    const reportPath = path.join(dir, "proto.json");
    const shot = await runCliAsync(["proto", "shoot", html, "--out", out, "--report", reportPath], { cwd: dir });
    expect(shot.status, shot.stdout + shot.stderr).toBe(0);
    expect(assertWaypostReport(readJson(reportPath))).toEqual({ schema_version: "1", findings: [] });
    for (const vp of ["1440x900", "390x844"]) {
      const meta = await sharp(path.join(out, `pricing-page@${vp}.png`)).metadata();
      expect(meta.width).toBe(Number(vp.split("x")[0]) * 2); // deviceScaleFactor 2
    }
    const sheet = await sharp(path.join(out, "pricing-page.sheet.png")).metadata();
    expect(sheet.format).toBe("png");
    expect(sheet.height).toBe(48 + 16 + 40 + 540 + 16);
  });

  it("proto new fails loudly on a broken contract and only falls back when there is none", () => {
    const tokens = { "src/tokens.css": ":root { --color-bg: #000; }\n" };
    for (const broken of ['schema_version: "2"\ncolour: red\n', "tokens: [unclosed\n"]) {
      const dir = makeRepo({ ...tokens, "ui/contract.v1.yaml": broken });
      // An explicit --tokens must not hide the broken contract either.
      for (const extra of [[], ["--tokens", "src/tokens.css"]]) {
        const res = runCli(["proto", "new", "x", "--dir", dir, ...extra]);
        expect(res.status).toBe(2);
        expect(res.stderr).toContain("invalid contract");
        expect(res.stderr).toContain("ui/contract.v1.yaml");
        expect(res.stdout).toBe("");
        expect(fs.existsSync(path.join(dir, "design/explore/x.html"))).toBe(false);
      }
    }
    const bare = runCli(["proto", "new", "x", "--dir", makeRepo(tokens)]);
    expect(bare.status, bare.stderr).toBe(0);
    expect(bare.stdout).toContain("standalone variables");
  });

  it("proto new --fixture embeds JSON losslessly, cannot be broken out of, and is readable by the page", async () => {
    const hostile = '{\n  "title": "</script><script>window.pwned = 1</script>",\n  "note": "<!-- <script> $& $1 & \\"q\\"",\n  "id": 12345678901234567890\n}\n';
    const dir = makeRepo({ "fixtures/dense & hostile.json": "\uFEFF" + hostile });
    const res = runCli(["proto", "new", "Feed", "--dir", dir, "--fixture", "fixtures/dense & hostile.json"]);
    expect(res.status, res.stderr).toBe(0);
    expect(res.stdout).toContain("with fixture fixtures/dense & hostile.json");
    const file = path.join(dir, "design/explore/feed.html");
    const html = fs.readFileSync(file, "utf8");
    expect(html).toContain('<script id="waypost-fixture" type="application/json" data-source="fixtures/dense &amp; hostile.json">');
    const body = /<script id="waypost-fixture"[^>]*>([\s\S]*?)<\/script>/.exec(html)![1]!;
    expect(body).not.toContain("<");
    expect(body).toContain("12345678901234567890"); // verbatim: big integers are not rounded
    expect(JSON.parse(body)).toEqual(JSON.parse(hostile));

    // The real browser agrees: same value, nothing injected.
    const browser = await chromium.launch();
    try {
      const page = await browser.newPage();
      const errors: string[] = [];
      page.on("pageerror", (e) => errors.push(e.message));
      await page.goto(pathToFileURL(file).toString());
      expect(await page.evaluate("fixture")).toEqual(JSON.parse(hostile));
      expect(await page.evaluate("window.pwned")).toBeUndefined();
      expect(errors).toEqual([]);
    } finally {
      await browser.close();
    }

    // Without --fixture the starter carries no script at all.
    expect(runCli(["proto", "new", "Plain", "--dir", dir]).status).toBe(0);
    expect(fs.readFileSync(path.join(dir, "design/explore/plain.html"), "utf8")).not.toContain("<script");
  });

  it("proto new --fixture rejects missing, unreadable and invalid JSON without writing anything", () => {
    const dir = makeRepo({ "bad.json": "{ nope", "empty.json": "", "data/x.json": "[]" });
    for (const [fixture, message] of [
      ["missing.json", "fixture not found: missing.json"],
      ["bad.json", "fixture is not valid JSON"],
      ["empty.json", "fixture is not valid JSON"],
      ["data", "fixture could not be read"],
    ] as const) {
      const res = runCli(["proto", "new", "x", "--dir", dir, "--fixture", fixture]);
      expect(res.status, fixture).toBe(2);
      expect(res.stderr).toContain(message);
      expect(fs.existsSync(path.join(dir, "design/explore/x.html"))).toBe(false);
    }
  });

  it("proto shoot reports overflow and contrast problems in an exploration", async () => {
    const dir = makeRepo({
      "design/explore/bad.html": `<!doctype html><html lang="en"><head><meta charset="utf-8"><title>Bad</title>
<meta name="viewport" content="width=device-width, initial-scale=1">
<style>body{margin:0;background:#fff} .wide{width:1800px;height:10px;background:#ddd} p{color:#d0d0d0}</style></head>
<body><main><p>Barely visible text</p><div class="wide"></div></main></body></html>`,
    });
    const sheet = path.join(dir, "bad-sheet.png");
    const res = await runCliAsync(["proto", "shoot", "design/explore/bad.html", "--viewports", "390x844", "--sheet", sheet, "--format", "json"], { cwd: dir });
    expect(res.status).toBe(1);
    const report = assertWaypostReport(JSON.parse(res.stdout));
    const codes = report.findings.map((f) => f.code);
    expect(codes).toContain("layout_horizontal_overflow");
    expect(codes).toContain("a11y_color_contrast");
    expect(report.findings.every((f) => f.path === "design/explore/bad.html")).toBe(true);
    expect(fs.existsSync(sheet)).toBe(true);
    expect(fs.existsSync(path.join(dir, ".waypost-ui/proto/bad/bad@390x844.png"))).toBe(true);
  });

  it("sheet composites an arbitrary PNG directory with labels and columns", async () => {
    const dir = makeRepo({});
    const inputs = path.join(dir, "caps");
    fs.mkdirSync(inputs);
    for (const [i, name] of ["home@1440x900", "home@390x844", "settings@1440x900"].entries()) {
      await sharp({ create: { width: 400, height: 300, channels: 3, background: { r: 40 * i, g: 120, b: 200 } } })
        .png()
        .toFile(path.join(inputs, `${name}.png`));
    }
    const out = path.join(dir, "sheet.png");
    const res = runCli(["sheet", "--inputs", inputs, "--out", out, "--columns", "2"]);
    expect(res.status, res.stderr).toBe(0);
    expect(res.stdout).toContain("3 capture(s)");
    const meta = await sharp(out).metadata();
    expect(meta.width).toBe(16 + 2 * (720 + 16));
    expect(meta.height).toBe(16 + 2 * (40 + 540 + 16));

    const glob = runCli(["sheet", "--inputs", "caps/home@*.png", "--out", "g.png"], { cwd: dir });
    expect(glob.status).toBe(0);
    expect(glob.stdout).toContain("2 capture(s)");
    expect(runCli(["sheet", "--inputs", "nothing/*.png", "--out", "x.png"], { cwd: dir }).status).toBe(2);
  });
});
