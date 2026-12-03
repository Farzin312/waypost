import fs from "node:fs";
import http from "node:http";
import type { AddressInfo } from "node:net";
import path from "node:path";
import sharp from "sharp";
import { afterAll, beforeAll, describe, expect, it } from "vitest";
import { assertWaypostReport, makeRepo, readJson, runCliAsync } from "./helpers.js";

const swatches = Array.from({ length: 40 }, (_, i) => `<span style="background:hsl(${i * 9} 70% 50%)"></span>`).join("");

const BROKEN = `<!doctype html><html lang="en"><head><meta charset="utf-8">
<meta name="viewport" content="width=device-width, initial-scale=1"><title>Broken</title><style>
body { margin: 0; font: 16px system-ui, sans-serif; background: #ffffff; color: #111111; }
.bar { position: fixed; top: 0; left: 0; right: 0; height: 72px; background: #222222; color: #ffffff; z-index: 10; }
.under { position: absolute; top: 8px; left: 8px; }
.wide { width: 2000px; height: 20px; background: #eeeeee; }
.low { color: #c4c4c4; background: #ffffff; }
.tiny { width: 16px; height: 16px; padding: 0; border: 0; background: #333333; }
.pair { position: relative; height: 60px; }
.pair button { position: absolute; top: 0; width: 100px; height: 48px; }
.pair .b2 { left: 40px; }
.swatches span { display: inline-block; width: 6px; height: 6px; }
</style></head><body>
<div class="bar">Fixed bar</div>
<a class="under" href="#x">Hidden link</a>
<main style="padding-top: 90px">
  <h1>Broken page</h1>
  <p class="low">Low contrast paragraph text that fails WCAG AA.</p>
  <button class="tiny" aria-label="Tiny"></button>
  <div class="pair"><button class="b1">One</button><button class="b2">Two</button></div>
  <div class="wide"></div>
  <div class="swatches">${swatches}</div>
</main></body></html>`;

const CLEAN = `<!doctype html><html lang="en"><head><meta charset="utf-8">
<meta name="viewport" content="width=device-width, initial-scale=1"><title>Clean</title><style>
body { margin: 0; font: 16px/1.5 system-ui, sans-serif; background: #ffffff; color: #1a1a1a; }
main { padding: 24px; max-width: 640px; }
.btn { display: inline-flex; align-items: center; min-height: 48px; min-width: 48px; padding: 0 16px; border-radius: 8px;
  background: #1d4ed8; color: #ffffff; border: 0; font: inherit; text-decoration: none; }
:focus-visible { outline: 3px solid #b45309; outline-offset: 2px; }
.row { display: flex; gap: 12px; flex-wrap: wrap; }
</style></head><body><main>
  <h1>Clean page</h1>
  <p>Readable text with <a href="#more">an inline link</a> inside a sentence.</p>
  <div class="row"><button class="btn" type="button">Save</button><a class="btn" href="#next">Next</a></div>
</main></body></html>`;

let server: http.Server;
let baseUrl = "";

beforeAll(async () => {
  server = http.createServer((req, res) => {
    const body = req.url?.startsWith("/broken") ? BROKEN : req.url?.startsWith("/clean") ? CLEAN : undefined;
    if (!body) {
      res.writeHead(404, { "content-type": "text/plain" }).end("not found");
      return;
    }
    res.writeHead(200, { "content-type": "text/html; charset=utf-8" }).end(body);
  });
  await new Promise<void>((resolve) => server.listen(0, "127.0.0.1", resolve));
  baseUrl = `http://127.0.0.1:${(server.address() as AddressInfo).port}`;
});

afterAll(() => new Promise<void>((resolve) => server.close(() => resolve())));

describe("waypost-ui probe (real Chromium + axe)", () => {
  it("catches overflow, contrast, tiny/overlapping targets, obscured focus and census overruns; clean page passes; builds a contact sheet", async () => {
    const dir = makeRepo({ "ui/contract.v1.yaml": 'schema_version: "1"\nframework: html\n' });
    const reportPath = path.join(dir, "probe-report.json");
    const sheet = path.join(dir, "sheet.png");
    const res = await runCliAsync(
      ["probe", "--dir", dir, "--url", baseUrl, "--routes", "/broken,/clean", "--viewports", "1280x800,390x844", "--sheet", sheet, "--report", reportPath],
    );
    expect(res.status, res.stdout + res.stderr).toBe(1);
    const report = assertWaypostReport(readJson(reportPath));
    const at = (route: string, vp: string) => report.findings.filter((f) => f.message.startsWith(`[${route} @${vp}]`));

    for (const vp of ["1280x800", "390x844"]) {
      const broken = at("/broken", vp);
      const codes = new Set(broken.map((f) => f.code));
      expect(codes, `broken @${vp}: ${[...codes].join(", ")}`).toContain("layout_horizontal_overflow");
      expect(codes).toContain("a11y_color_contrast");
      expect(codes).toContain("target_size_small");
      expect(codes).toContain("layout_control_overlap");
      expect(codes).toContain("focus_obscured");
      expect(codes).toContain("census_colors_over_budget");
      expect(broken.find((f) => f.code === "layout_horizontal_overflow")!.message).toMatch(/2000px|div\.wide/);
      expect(broken.find((f) => f.code === "target_size_small" && f.message.includes("Tiny"))!.severity).toBe("error");
      expect(broken.every((f) => f.path === "ui/contract.v1.yaml")).toBe(true);

      const clean = at("/clean", vp);
      expect(clean, JSON.stringify(clean, null, 2)).toEqual([]);
    }

    // Captures: screenshots + ARIA snapshots + manifest + sharp contact sheet.
    const outDir = path.join(dir, ".waypost-ui/probe");
    for (const name of ["broken@1280x800", "broken@390x844", "clean@1280x800", "clean@390x844"]) {
      expect(fs.existsSync(path.join(outDir, `${name}.png`)), name).toBe(true);
    }
    expect(fs.readFileSync(path.join(outDir, "clean@1280x800.aria.yml"), "utf8")).toContain('heading "Clean page"');
    expect(readJson<{ captures: unknown[] }>(path.join(outDir, "captures.json")).captures).toHaveLength(4);
    const meta = await sharp(sheet).metadata();
    expect(meta.format).toBe("png");
    // Justified rows: one row per route, one column per viewport, shared 540px thumbnail height.
    expect(meta.width).toBe(16 + (864 + 16) + (Math.round((540 * 390) / 844) + 16));
    expect(meta.height).toBe(48 + 16 + 2 * (40 + 540 + 16));
  });

  it("exits 0 with an empty report for a clean route and fails closed on navigation errors", async () => {
    const dir = makeRepo({});
    const ok = await runCliAsync(["probe", "--dir", dir, "--url", baseUrl, "--routes", "/clean", "--viewports", "1024x768", "--format", "json"]);
    expect(ok.status, ok.stdout + ok.stderr).toBe(0);
    expect(JSON.parse(ok.stdout)).toEqual({ schema_version: "1", findings: [] });

    const missing = await runCliAsync(["probe", "--dir", dir, "--url", baseUrl, "--routes", "/nope", "--viewports", "800x600", "--format", "json"]);
    expect(missing.status).toBe(1);
    expect(JSON.parse(missing.stdout).findings.map((f: { code: string }) => f.code)).toContain("probe_http_error");

    const noUrl = await runCliAsync(["probe", "--dir", dir, "--format", "json"]);
    expect(noUrl.status).toBe(2);
    expect(JSON.parse(noUrl.stdout).findings[0].code).toBe("probe_no_url");
  });
});
