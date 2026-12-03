import fs from "node:fs";
import http from "node:http";
import type { AddressInfo } from "node:net";
import path from "node:path";
import sharp from "sharp";
import { afterAll, beforeAll, describe, expect, it } from "vitest";
import { captureBase } from "../src/commands/probe.js";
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
    for (const [route, vp] of [["/broken", "1280x800"], ["/broken", "390x844"], ["/clean", "1280x800"], ["/clean", "390x844"]]) {
      const name = `${captureBase(route!)}@${vp}`;
      expect(name).toMatch(new RegExp(`^${route!.slice(1)}-[0-9a-f]{8}@`));
      expect(fs.existsSync(path.join(outDir, `${name}.png`)), name).toBe(true);
    }
    expect(fs.readFileSync(path.join(outDir, `${captureBase("/clean")}@1280x800.aria.yml`), "utf8")).toContain('heading "Clean page"');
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

/* ------------------------------------------------------------ scale budgets, schemes, auth redirects */

const page = (title: string, body: string, opts: { head?: string; htmlAttrs?: string } = {}) =>
  `<!doctype html><html lang="en"${opts.htmlAttrs ?? ""}><head><meta charset="utf-8"><meta name="viewport" content="width=device-width, initial-scale=1">` +
  `<title>${title}</title><style>body{margin:0;font:16px/1.5 system-ui,sans-serif;background:#ffffff;color:#1a1a1a}main{padding:24px}</style>${opts.head ?? ""}</head>` +
  `<body><main><h1>${title}</h1>${body}</main></body></html>`;

const HEAVY = page("Heavy", `<div class="list">${'<div class="row"></div>'.repeat(3000)}</div>`, { head: '<script src="/big.js"></script>' });
const BIG_JS = `window.__pad = "${"x".repeat(150 * 1024)}";`;
const LOGIN = page("Sign in", "<p>Please sign in.</p>");
const ACCOUNT = page("Account", "<p>Your account.</p>");
const THEMED = page("Themed", "<p>Follows the system theme.</p>", {
  head: "<style>@media (prefers-color-scheme: dark){body{background:#111111;color:#eeeeee}}</style>",
});
const STALLED = page("Stalled", "<p>Opens a never-ending streamed document after load.</p>", {
  head: '<script>addEventListener("load", () => { const f = document.createElement("iframe"); f.title = "live feed"; f.src = "/stream"; document.body.append(f); });</script>',
});
const FORCED_LIGHT = page("Forced light", "<p>Always light.</p>", { htmlAttrs: ' data-theme="light"' });

let server2: http.Server;
let base2 = "";

beforeAll(async () => {
  server2 = http.createServer((req, res) => {
    const url = req.url ?? "/";
    const html = (body: string) => res.writeHead(200, { "content-type": "text/html; charset=utf-8" }).end(body);
    if (url === "/big.js") return void res.writeHead(200, { "content-type": "text/javascript" }).end(BIG_JS);
    if (url.startsWith("/heavy")) return void html(HEAVY);
    if (url.startsWith("/dashboard")) return void res.writeHead(302, { location: "/login?next=/dashboard" }).end();
    if (url.startsWith("/account")) {
      if (/(?:^|;\s*)session=ok/.test(req.headers.cookie ?? "")) return void html(ACCOUNT);
      return void res.writeHead(302, { location: "/login" }).end();
    }
    if (url.startsWith("/login")) return void html(LOGIN);
    if (url.startsWith("/themed")) return void html(THEMED);
    if (url.startsWith("/forced-light")) return void html(FORCED_LIGHT);
    if (url === "/stream") {
      // Headers + a partial HTML body, then nothing: a streamed document / long-poll that never completes.
      res.writeHead(200, { "content-type": "text/html; charset=utf-8" });
      res.flushHeaders();
      res.write(`<!doctype html><title>stream</title><p>streaming…${" ".repeat(4096)}`);
      return;
    }
    if (url.startsWith("/stalled")) return void html(STALLED);
    if (url === "/foo/bar") return void html(page("Foo slash bar", "<p>nested</p>"));
    if (url === "/foo-bar") return void html(page("Foo dash bar", "<p>flat</p>"));
    res.writeHead(404, { "content-type": "text/plain" }).end("not found");
  });
  await new Promise<void>((resolve) => server2.listen(0, "127.0.0.1", resolve));
  base2 = `http://127.0.0.1:${(server2.address() as AddressInfo).port}`;
});

afterAll(
  () =>
    new Promise<void>((resolve) => {
      server2.closeAllConnections();
      server2.close(() => resolve());
    }),
);

describe("waypost-ui probe: runtime scale budgets, color-scheme matrix, auth-gated routes", () => {
  it("max_dom_nodes / max_transfer_kb budgets, route_redirected, and --color-schemes light,dark", async () => {
    const dir = makeRepo({
      "ui/contract.v1.yaml": 'schema_version: "1"\nframework: html\nbudgets:\n  max_transfer_kb: 100\n',
    });
    const reportPath = path.join(dir, "r.json");
    const res = await runCliAsync([
      "probe", "--dir", dir, "--url", base2, "--routes", "/heavy,/dashboard,/themed,/forced-light",
      "--viewports", "1024x768", "--color-schemes", "light,dark", "--report", reportPath,
    ]);
    expect(res.status, res.stdout + res.stderr).toBe(1);
    const report = assertWaypostReport(readJson(reportPath));
    const at = (label: string) => report.findings.filter((f) => f.message.startsWith(`[${label}]`));

    for (const scheme of ["light", "dark"]) {
      const heavy = at(`/heavy @1024x768 ${scheme}`);
      const dom = heavy.find((f) => f.code === "dom_node_budget_exceeded");
      expect(dom, JSON.stringify(heavy)).toMatchObject({ severity: "error" });
      expect(dom!.message).toMatch(/30\d\d DOM elements rendered \(budget 2500\)/);
      expect(dom!.message).toContain("3000× div.row");
      const transfer = heavy.find((f) => f.code === "transfer_budget_exceeded");
      expect(transfer).toMatchObject({ severity: "error" });
      expect(transfer!.message).toMatch(/budget 100KB/);
      expect(transfer!.message).toContain("script /big.js");

      // Redirected routes are reported, never audited as the wrong page.
      expect(at(`/dashboard @1024x768 ${scheme}`)).toEqual([
        expect.objectContaining({ code: "route_redirected", severity: "warning", message: expect.stringContaining("/dashboard redirected to /login") }),
      ]);
      expect(at(`/themed @1024x768 ${scheme}`)).toEqual([]);
    }
    expect(at("/forced-light @1024x768 light")).toEqual([]);
    expect(at("/forced-light @1024x768 dark")).toEqual([
      expect.objectContaining({ code: "color_scheme_mismatch", severity: "warning", message: expect.stringContaining('data-theme/class "light"') }),
    ]);
    // Pages with no dark-mode support at all get a gentle info; /themed does not.
    const unresponsive = report.findings.filter((f) => f.code === "color_scheme_unresponsive");
    expect(unresponsive.every((f) => f.severity === "info")).toBe(true);
    expect(unresponsive.map((f) => f.message.match(/^\[(\S+)/)?.[1]).sort()).toEqual(["/forced-light", "/heavy"]);

    const outDir = path.join(dir, ".waypost-ui/probe");
    for (const name of [`${captureBase("/themed")}-light@1024x768`, `${captureBase("/themed")}-dark@1024x768`, `${captureBase("/dashboard")}-dark@1024x768`]) {
      expect(fs.existsSync(path.join(outDir, `${name}.png`)), name).toBe(true);
    }
    const captures = readJson<{ captures: Array<{ route: string; color_scheme?: string }> }>(path.join(outDir, "captures.json")).captures;
    expect(captures).toHaveLength(8);
    expect(captures.filter((c) => c.route === "/themed").map((c) => c.color_scheme)).toEqual(["light", "dark"]);
  });

  it("--storage-state unlocks auth-gated routes; missing state file and bad schemes fail closed", async () => {
    const dir = makeRepo({});
    const host = new URL(base2).hostname;
    fs.writeFileSync(
      path.join(dir, "auth.json"),
      JSON.stringify({ cookies: [{ name: "session", value: "ok", domain: host, path: "/", expires: -1, httpOnly: true, secure: false, sameSite: "Lax" }], origins: [] }),
    );
    const anon = await runCliAsync(["probe", "--dir", dir, "--url", base2, "--routes", "/account", "--viewports", "800x600", "--format", "json"]);
    // Every requested route redirected → nothing was audited → the probe must fail (probe_zero_coverage).
    expect(anon.status).toBe(1);
    expect(JSON.parse(anon.stdout).findings).toEqual([
      expect.objectContaining({ code: "probe_zero_coverage", severity: "error", message: expect.stringContaining("None of the 1 requested") }),
      expect.objectContaining({ code: "route_redirected", message: expect.stringContaining("pass --storage-state") }),
    ]);

    const authed = await runCliAsync([
      "probe", "--dir", dir, "--url", base2, "--routes", "/account", "--viewports", "800x600", "--storage-state", "auth.json", "--format", "json",
    ]);
    expect(authed.status, authed.stdout + authed.stderr).toBe(0);
    expect(JSON.parse(authed.stdout)).toEqual({ schema_version: "1", findings: [] });
    expect(fs.readFileSync(path.join(dir, `.waypost-ui/probe/${captureBase("/account")}@800x600.aria.yml`), "utf8")).toContain('heading "Account"');

    const missing = await runCliAsync(["probe", "--dir", dir, "--url", base2, "--storage-state", "nope.json", "--format", "json"]);
    expect(missing.status).toBe(2);
    expect(JSON.parse(missing.stdout).findings[0].code).toBe("probe_storage_state_missing");
    const bad = await runCliAsync(["probe", "--dir", dir, "--url", base2, "--color-schemes", "light,sepia", "--format", "json"]);
    expect(bad.status).toBe(2);
    expect(JSON.parse(bad.stdout).findings[0].message).toContain('"sepia"');
  });
  it("a stalled streaming response never hangs transfer collection or cleanup", async () => {
    const dir = makeRepo({});
    const started = Date.now();
    const res = await runCliAsync(["probe", "--dir", dir, "--url", base2, "--routes", "/stalled", "--viewports", "800x600", "--format", "json"]);
    expect(res.status, res.stdout + res.stderr).toBe(0);
    const findings = (JSON.parse(res.stdout) as { findings: Array<{ code: string; severity: string }> }).findings;
    expect(findings.filter((f) => f.severity === "error")).toEqual([]); // audited (no probe_zero_coverage), no failure
    expect(Date.now() - started).toBeLessThan(60_000);
  });

  it("capture names never collide (/foo/bar vs /foo-bar) and zero audited pages fail the probe", async () => {
    const dir = makeRepo({});
    const ok = await runCliAsync(["probe", "--dir", dir, "--url", base2, "--routes", "/foo/bar,/foo-bar", "--viewports", "800x600", "--format", "json"]);
    expect(ok.status, ok.stdout + ok.stderr).toBe(0);
    const captures = readJson<{ captures: Array<{ route: string; aria: string; screenshot: string }> }>(path.join(dir, ".waypost-ui/probe/captures.json")).captures;
    expect(new Set(captures.map((c) => c.screenshot)).size).toBe(2);
    expect(fs.readFileSync(path.join(dir, captures.find((c) => c.route === "/foo/bar")!.aria), "utf8")).toContain('heading "Foo slash bar"');
    expect(fs.readFileSync(path.join(dir, captures.find((c) => c.route === "/foo-bar")!.aria), "utf8")).toContain('heading "Foo dash bar"');

    const reportPath = path.join(dir, "zero.json");
    const zero = await runCliAsync(["probe", "--dir", dir, "--url", base2, "--routes", "/dashboard,/account", "--viewports", "800x600", "--report", reportPath]);
    expect(zero.status).toBe(1);
    const report = assertWaypostReport(readJson(reportPath));
    expect(report.findings.map((f) => f.code).sort()).toEqual(["probe_zero_coverage", "route_redirected", "route_redirected"]);
  });
});
