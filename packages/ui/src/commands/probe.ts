import crypto from "node:crypto";
import fs from "node:fs";
import path from "node:path";
import { ContractError, DEFAULT_CONTRACT_PATH, DEFAULT_VIEWPORTS, defaultContract, loadContract, parseScreen, type Contract } from "../core/contract.js";
import { slugify, toRepoRel } from "../core/paths.js";
import { applyRuleOverrides, emit } from "../core/report.js";
import type { Finding } from "../core/types.js";
import { discoverRoutes, matchDiscovered } from "../core/routes.js";
import {
  auditPage,
  collectTransfer,
  launchBrowser,
  parseList,
  parseViewport,
  TRANSFER_TYPES,
  transferFinding,
  withDeadline,
  type Viewport,
} from "../runtime/audit.js";
import { auditSharpness, badSelectors, loadTrouble } from "../runtime/sharpness.js";
import { routeMatches } from "../static/tsx.js";
import { buildSheet } from "./sheet.js";

export interface ProbeOptions {
  dir?: string;
  contract?: string;
  url?: string;
  routes?: string;
  viewports?: string;
  /** Run one part only. */
  only?: "sharpness" | "audits";
  /** Comma-separated screens for the sharpness check (default: contract). */
  screens?: string;
  /** Playwright storageState JSON for auth-gated routes. */
  storageState?: string;
  /** Comma-separated color schemes (light,dark,no-preference). */
  colorSchemes?: string;
  sheet?: string;
  outDir?: string;
  report?: string;
  format?: string;
}

/** Best-effort route → source file attribution so runtime findings land on a repo path. */
export function attributeRoute(root: string, contract: Contract, route: string, contractPath: string): string | undefined {
  const r = route === "/" ? "" : route.replace(/\/$/, "");
  const exts = ["tsx", "jsx", "ts", "js"];
  const candidates: string[] = [];
  for (const prefix of ["", "src/"]) {
    for (const ext of exts) {
      candidates.push(`${prefix}app${r}/page.${ext}`);
      candidates.push(`${prefix}pages${r || "/index"}.${ext}`, `${prefix}pages${r}/index.${ext}`);
      if (contract.framework === "expo") candidates.push(`${prefix}app${r || "/index"}.${ext}`, `${prefix}app${r}/index.${ext}`);
    }
  }
  if (contract.framework === "html" || contract.framework === "vite") candidates.push(`${r.slice(1) || "index"}.html`, `public/${r.slice(1) || "index"}.html`);
  const hit = candidates.find((c) => fs.existsSync(path.join(root, c)));
  if (hit) return hit;
  // Monorepo apps (apps/web/src/app/…), route groups and dynamic segments.
  try {
    const discovered = matchDiscovered(discoverRoutes(root, contract.framework), route);
    if (discovered) return discovered.file;
  } catch {
    /* best effort */
  }
  const declared = contract.routes.find((x) => x.path === route)?.shell;
  const shell = contract.shells.find((s) => s.id === declared) ?? contract.shells.find((s) => s.routes.some((p) => routeMatches(p, route)));
  if (shell && fs.existsSync(path.join(root, shell.file))) return shell.file;
  return fs.existsSync(path.join(root, contractPath)) ? contractPath : undefined;
}

export const COLOR_SCHEMES = ["light", "dark", "no-preference"] as const;
export type ColorScheme = (typeof COLOR_SCHEMES)[number];

/** Final location when navigation ended somewhere other than the requested path (else undefined). */
export function redirectTarget(requested: string, final: string): string | undefined {
  try {
    const a = new URL(requested);
    const b = new URL(final);
    const norm = (p: string) => (p.length > 1 ? p.replace(/\/+$/, "") : p);
    if (a.origin !== b.origin) return b.origin + b.pathname;
    if (norm(a.pathname) !== norm(b.pathname)) return b.pathname;
  } catch {
    /* about:blank / chrome-error pages are reported as navigation failures */
  }
  return undefined;
}

/** In-page: emulated scheme match, explicit theme markers, and a color fingerprint of the page. */
function schemeState(want: string): { matches: boolean; dataTheme: string | null; classTheme: string | null; look: string } {
  const html = document.documentElement;
  const body = document.body;
  const dataTheme = html.getAttribute("data-theme") ?? body?.getAttribute("data-theme") ?? html.getAttribute("data-color-scheme");
  const cls = `${html.className} ${body?.className ?? ""}`;
  const classTheme = /(?:^|\s)dark(?:\s|$)/.test(cls) ? "dark" : /(?:^|\s)light(?:\s|$)/.test(cls) ? "light" : null;
  const scheme = matchMedia("(prefers-color-scheme: dark)").matches ? "dark" : matchMedia("(prefers-color-scheme: light)").matches ? "light" : "";
  const pick = (el: Element | null) => {
    if (!el) return "";
    const cs = getComputedStyle(el);
    return `${cs.backgroundColor}|${cs.color}`;
  };
  const main = document.querySelector("main") ?? body;
  return {
    matches: want === "no-preference" ? scheme === "" : scheme === want,
    dataTheme: dataTheme && /^(light|dark)$/i.test(dataTheme) ? dataTheme.toLowerCase() : null,
    classTheme,
    look: [pick(html), pick(body), pick(main)].join("/"),
  };
}

/**
 * Collision-free capture basename for a route: a readable slug plus a short hash of the exact path,
 * so `/foo/bar` and `/foo-bar` (both slug `foo-bar`) never overwrite each other's screenshots.
 */
export function captureBase(route: string): string {
  return `${slugify(route)}-${crypto.createHash("sha256").update(route).digest("hex").slice(0, 8)}`;
}

const errText = (err: unknown) => ((err as Error)?.message ?? String(err)).split("\n")[0]!;

export async function runProbe(opts: ProbeOptions): Promise<number> {
  const root = path.resolve(opts.dir ?? ".");
  const contractPath = opts.contract ?? DEFAULT_CONTRACT_PATH;
  const out = { format: opts.format, report: opts.report, root, title: "waypost-ui probe" };
  let contract: Contract;
  try {
    contract = fs.existsSync(path.resolve(root, contractPath)) ? loadContract(root, contractPath) : defaultContract();
  } catch (err) {
    emit([{ code: "contract_invalid", severity: "error", message: err instanceof ContractError ? err.message : `Could not load ${contractPath}: ${errText(err)}`, path: contractPath }], out);
    return 2;
  }
  const findings: Finding[] = [];
  // Every operational failure below ends here, so WAYPOST_REPORT_PATH is always written.
  // The operational failure itself is never subject to `rules` overrides.
  const fail = (code: string, message: string, exit = 2): number => {
    emit([...applyRuleOverrides(findings, contract.rules), { code, severity: "error", message }], out);
    return exit;
  };
  try {
    return await probeRoutes(opts, root, contractPath, contract, findings, out, fail);
  } catch (err) {
    return fail("probe_failed", `Probe aborted: ${errText(err)}`);
  }
}

async function probeRoutes(
  opts: ProbeOptions,
  root: string,
  contractPath: string,
  contract: Contract,
  findings: Finding[],
  out: { format?: string; report?: string; root: string; title: string },
  fail: (code: string, message: string, exit?: number) => number,
): Promise<number> {
  const baseUrl = opts.url || contract.probe.base_url || process.env.WAYPOST_UI_BASE_URL;
  if (!baseUrl) return fail("probe_no_url", "No base URL. Pass --url http://localhost:3000 (or set probe.base_url in the contract).");
  try {
    new URL(baseUrl);
  } catch {
    return fail("probe_invalid_option", `Base URL "${baseUrl}" is not a valid absolute URL.`);
  }

  const cliRoutes = parseList(opts.routes);
  const cliViewports = parseList(opts.viewports);
  const schemes = parseList(opts.colorSchemes).map((s) => s.toLowerCase());
  const badScheme = schemes.find((s) => !COLOR_SCHEMES.includes(s as ColorScheme));
  if (badScheme) return fail("probe_invalid_option", `--color-schemes: "${badScheme}" is not one of ${COLOR_SCHEMES.join(", ")}.`);
  let storageState: string | undefined;
  if (opts.storageState) {
    storageState = path.resolve(root, opts.storageState);
    if (!fs.existsSync(storageState) && fs.existsSync(path.resolve(opts.storageState))) storageState = path.resolve(opts.storageState);
    if (!fs.existsSync(storageState))
      return fail("probe_storage_state_missing", `--storage-state file not found: ${opts.storageState}. Save one with Playwright (context.storageState({ path })).`);
  }
  let targets: Array<{ path: string; viewports: Viewport[] }>;
  try {
    targets = (cliRoutes.length ? cliRoutes.map((p) => ({ path: p })) : contract.routes.length ? contract.routes : [{ path: "/" }]).map(
      (r: { path: string; viewports?: string[] }) => ({
        path: r.path.startsWith("/") ? r.path : `/${r.path}`,
        viewports: (cliViewports.length ? cliViewports : r.viewports?.length ? r.viewports : DEFAULT_VIEWPORTS).map(parseViewport),
      }),
    );
  } catch (err) {
    return fail("probe_invalid_option", `--viewports: ${errText(err)}`);
  }
  const sharpness = { ...contract.probe.sharpness };
  try {
    if (opts.screens !== undefined) {
      sharpness.screens = parseList(opts.screens).map(parseScreen);
      if (!sharpness.screens.length) throw new Error("name at least one screen, e.g. 1728x1117@2");
    }
  } catch (err) {
    return fail("probe_invalid_option", `--screens: ${errText(err)}`);
  }
  if (opts.only === "sharpness" && !sharpness.enabled) return fail("probe_invalid_option", "probe.sharpness is off in the contract, so --only sharpness has nothing to run.");
  if (opts.only === "sharpness") targets = targets.map((t) => ({ ...t, viewports: [] }));
  const measure = sharpness.enabled && opts.only !== "audits";
  const outDir = path.resolve(root, opts.outDir ?? ".waypost-ui/probe");
  if (opts.only !== "sharpness") fs.mkdirSync(outDir, { recursive: true });

  const captures: Array<{ route: string; viewport: string; color_scheme?: string; screenshot: string; aria: string }> = [];
  const schemeRuns: Array<ColorScheme | undefined> = schemes.length ? [...new Set(schemes as ColorScheme[])] : [undefined];
  let browser: import("playwright").Browser;
  try {
    browser = await launchBrowser();
  } catch (err) {
    return fail("probe_failed", `Could not launch the browser: ${errText(err)}`);
  }
  /** Page loads that were actually audited (loaded < 400, not redirected, audit completed). */
  let audited = 0;
  let requested = 0;
  /** The same for the picture check, which opens other screens and can fail on its own. */
  const pictures = { audited: 0, requested: 0 };
  try {
    if (measure) {
      const bad = await badSelectors(browser, sharpness);
      if (bad.length) return fail("contract_invalid", `probe.sharpness: ${bad.map((s) => `"${s}"`).join(", ")} is not a selector the browser understands.`);
    }
    for (const target of targets) {
      /** Why this route did not load, or loaded another page, as already reported. */
      const troubles = new Set<string>();
      const url = new URL(target.path.replace(/^\/+/, ""), baseUrl.endsWith("/") ? baseUrl : `${baseUrl}/`).toString();
      const attributed = attributeRoute(root, contract, target.path, contractPath);
      const base = attributed ? { path: attributed } : {};
      for (const vp of target.viewports) {
        const looks = new Map<string, string>();
        for (const scheme of schemeRuns) {
          requested++;
          const label = `${target.path} @${vp.label}${scheme ? ` ${scheme}` : ""}`;
          let context: import("playwright").BrowserContext;
          try {
            context = await browser.newContext({
              viewport: { width: vp.width, height: vp.height },
              deviceScaleFactor: 2,
              reducedMotion: "reduce",
              isMobile: vp.width <= 500,
              hasTouch: vp.width <= 500,
              ...(scheme ? { colorScheme: scheme } : {}),
              ...(storageState ? { storageState } : {}),
            });
          } catch (err) {
            findings.push({ ...base, code: "probe_failed", severity: "error", message: `[${label}] Could not create a browser context: ${errText(err)}` });
            continue;
          }
          try {
            const page = await context.newPage();
            const responses: import("playwright").Response[] = [];
            const finished = new Set<import("playwright").Request>();
            page.on("response", (r) => {
              if (TRANSFER_TYPES.has(r.request().resourceType())) responses.push(r);
            });
            page.on("requestfinished", (r) => finished.add(r));
            page.on("requestfailed", (r) => finished.add(r));
            if (scheme) await page.emulateMedia({ colorScheme: scheme });
            const res = await page.goto(url, { waitUntil: "load", timeout: 30_000 });
            await page.waitForLoadState("networkidle", { timeout: 5_000 }).catch(() => undefined);
            const httpError = Boolean(res && res.status() >= 400);
            if (httpError) {
              troubles.add(loadTrouble("http", String(res!.status())));
              findings.push({ ...base, code: "probe_http_error", severity: "error", message: `[${label}] ${url} responded HTTP ${res!.status()}.` });
            }
            const slug = `${captureBase(target.path)}${scheme ? `-${scheme}` : ""}@${vp.label}`;
            try {
              const shot = path.join(outDir, `${slug}.png`);
              await page.screenshot({ path: shot, fullPage: false });
              const aria = path.join(outDir, `${slug}.aria.yml`);
              fs.writeFileSync(aria, (await page.locator("body").ariaSnapshot()) + "\n");
              captures.push({
                route: target.path,
                viewport: vp.label,
                ...(scheme ? { color_scheme: scheme } : {}),
                screenshot: toRepoRel(root, shot),
                aria: toRepoRel(root, aria),
              });
            } catch (err) {
              findings.push({ ...base, code: "probe_failed", severity: "error", message: `[${label}] Capture failed: ${errText(err)}` });
            }

            // Server or client redirect (e.g. /dashboard → /login): never audit the wrong page under this route.
            const landed = redirectTarget(url, page.url());
            if (landed) {
              troubles.add(loadTrouble("redirected", landed));
              findings.push({
                ...base,
                code: "route_redirected",
                severity: "warning",
                message: `[${label}] ${target.path} redirected to ${landed}; audits skipped so ${landed} is not reported as ${target.path}. ${
                  storageState ? "The --storage-state session may be expired." : "If the route is auth-gated, pass --storage-state <file>."
                } Otherwise register the final route in routes[].`,
              });
              continue;
            }

            if (scheme) {
              const state = await page.evaluate(schemeState, scheme);
              const explicit = state.dataTheme ?? state.classTheme;
              if (scheme !== "no-preference" && explicit && explicit !== scheme) {
                findings.push({
                  ...base,
                  code: "color_scheme_mismatch",
                  severity: "warning",
                  message: `[${label}] prefers-color-scheme: ${scheme} is emulated${state.matches ? "" : " (media query did not match)"}, but the page renders data-theme/class "${explicit}". The theme ignores the system preference.`,
                });
              }
              looks.set(scheme, state.look);
            }

            findings.push(
              ...(await auditPage(page, {
                label,
                path: attributed,
                budgets: contract.budgets,
                artSelectors: contract.probe.art_selectors,
                maxFocusSteps: contract.probe.max_focus_steps,
              })),
            );
            if (!httpError) audited++;

            // Bounded: stalled streams / long-polls count their Content-Length and never block cleanup.
            const { entries } = await collectTransfer(responses, finished, 5_000);
            const over = transferFinding(entries, contract.budgets.max_transfer_kb, label, base);
            if (over) findings.push(over);
          } catch (err) {
            troubles.add(loadTrouble("failed", errText(err)));
            findings.push({
              ...base,
              code: "probe_navigation_failed",
              severity: "error",
              message: `[${label}] Could not load ${url}: ${errText(err)}`,
            });
          } finally {
            await withDeadline(context.close().then(() => true), 10_000, false);
          }
        }
        if (looks.has("light") && looks.has("dark") && looks.get("light") === looks.get("dark")) {
          findings.push({
            ...base,
            code: "color_scheme_unresponsive",
            severity: "info",
            message: `[${target.path} @${vp.label}] renders identical page colors under light and dark color schemes (no prefers-color-scheme / data-theme support).`,
          });
        }
      }
      if (measure) {
        const seen = await auditSharpness(browser, {
          url,
          route: target.path,
          base,
          settings: sharpness,
          storageState,
          colorSchemes: schemeRuns,
          redirectTarget,
          troubles,
        });
        findings.push(...seen.findings);
        pictures.requested += seen.requested;
        pictures.audited += seen.audited;
        if (opts.only === "sharpness") process.stderr.write(`${target.path}: ${seen.measured} picture(s) measured${seen.hidden ? `, ${seen.hidden} never became visible` : ""}\n`);
      }
    }
  } finally {
    await withDeadline(browser.close().then(() => true), 15_000, false);
  }
  const uncovered = requested > 0 && audited === 0 ? requested : pictures.requested > 0 && pictures.audited === 0 ? pictures.requested : 0;
  if (uncovered) {
    findings.push({
      code: "probe_zero_coverage",
      severity: "error",
      message: `None of the ${uncovered} requested page load(s) was ${requested > 0 && audited === 0 ? "audited" : "opened to measure its pictures"} (every route redirected, failed or returned an HTTP error). A probe that audits nothing cannot pass: fix the routes, pass --storage-state for auth-gated pages, or register the final URLs in routes[].`,
      ...(fs.existsSync(path.join(root, contractPath)) ? { path: contractPath } : {}),
    });
  }
  if (opts.only === "sharpness") return emit(applyRuleOverrides(findings, contract.rules), out);
  try {
    fs.writeFileSync(path.join(outDir, "captures.json"), JSON.stringify({ schema_version: "1", base_url: baseUrl, captures }, null, 2) + "\n");
  } catch (err) {
    findings.push({ code: "probe_failed", severity: "error", message: `Could not write captures.json: ${errText(err)}` });
  }
  if (opts.sheet && captures.length) {
    const sheetOut = path.resolve(root, opts.sheet);
    try {
      await buildSheet(
        captures.map((c) => ({
          file: path.join(root, c.screenshot),
          label: c.color_scheme ? `${c.route} ${c.color_scheme}  ·  ${c.viewport.replace("x", "×")}` : `${c.route}  ·  ${c.viewport.replace("x", "×")}`,
        })),
        { out: sheetOut, columns: Math.max(...targets.map((t) => t.viewports.length)) * schemeRuns.length, title: `waypost-ui probe · ${baseUrl}` },
      );
      process.stderr.write(`contact sheet: ${sheetOut}\n`);
    } catch (err) {
      findings.push({ code: "probe_failed", severity: "error", message: `Could not build the contact sheet ${opts.sheet}: ${errText(err)}` });
    }
  }
  process.stderr.write(`captures: ${outDir} (${captures.length} screenshot(s) + ARIA snapshots)\n`);
  return emit(applyRuleOverrides(findings, contract.rules), out);
}
