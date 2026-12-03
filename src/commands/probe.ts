import fs from "node:fs";
import path from "node:path";
import { ContractError, DEFAULT_CONTRACT_PATH, DEFAULT_VIEWPORTS, defaultContract, loadContract, type Contract } from "../core/contract.js";
import { slugify, toRepoRel } from "../core/paths.js";
import { applyRuleOverrides, emit } from "../core/report.js";
import type { Finding } from "../core/types.js";
import { auditPage, launchBrowser, parseList, parseViewport } from "../runtime/audit.js";
import { routeMatches } from "../static/tsx.js";
import { buildSheet, labelFromFile } from "./sheet.js";

export interface ProbeOptions {
  dir?: string;
  contract?: string;
  url?: string;
  routes?: string;
  viewports?: string;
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
  const declared = contract.routes.find((x) => x.path === route)?.shell;
  const shell = contract.shells.find((s) => s.id === declared) ?? contract.shells.find((s) => s.routes.some((p) => routeMatches(p, route)));
  if (shell && fs.existsSync(path.join(root, shell.file))) return shell.file;
  return fs.existsSync(path.join(root, contractPath)) ? contractPath : undefined;
}

export async function runProbe(opts: ProbeOptions): Promise<number> {
  const root = path.resolve(opts.dir ?? ".");
  const contractPath = opts.contract ?? DEFAULT_CONTRACT_PATH;
  const out = { format: opts.format, report: opts.report, root, title: "waypost-ui probe" };
  let contract: Contract;
  try {
    contract = fs.existsSync(path.resolve(root, contractPath)) ? loadContract(root, contractPath) : defaultContract();
  } catch (err) {
    if (!(err instanceof ContractError)) throw err;
    emit([{ code: "contract_invalid", severity: "error", message: err.message, path: contractPath }], out);
    return 2;
  }
  const baseUrl = opts.url || contract.probe.base_url || process.env.WAYPOST_UI_BASE_URL;
  if (!baseUrl) {
    emit([{ code: "probe_no_url", severity: "error", message: "No base URL. Pass --url http://localhost:3000 (or set probe.base_url in the contract)." }], out);
    return 2;
  }

  const cliRoutes = parseList(opts.routes);
  const cliViewports = parseList(opts.viewports);
  const targets = (cliRoutes.length ? cliRoutes.map((p) => ({ path: p })) : contract.routes.length ? contract.routes : [{ path: "/" }]).map(
    (r: { path: string; viewports?: string[] }) => ({
      path: r.path.startsWith("/") ? r.path : `/${r.path}`,
      viewports: (cliViewports.length ? cliViewports : r.viewports?.length ? r.viewports : DEFAULT_VIEWPORTS).map(parseViewport),
    }),
  );
  const outDir = path.resolve(root, opts.outDir ?? ".waypost-ui/probe");
  fs.mkdirSync(outDir, { recursive: true });

  const findings: Finding[] = [];
  const captures: Array<{ route: string; viewport: string; screenshot: string; aria: string }> = [];
  const browser = await launchBrowser();
  try {
    for (const target of targets) {
      const url = new URL(target.path.replace(/^\/+/, ""), baseUrl.endsWith("/") ? baseUrl : `${baseUrl}/`).toString();
      const attributed = attributeRoute(root, contract, target.path, contractPath);
      for (const vp of target.viewports) {
        const label = `${target.path} @${vp.label}`;
        const context = await browser.newContext({
          viewport: { width: vp.width, height: vp.height },
          deviceScaleFactor: 2,
          reducedMotion: "reduce",
          isMobile: vp.width <= 500,
          hasTouch: vp.width <= 500,
        });
        const page = await context.newPage();
        try {
          const res = await page.goto(url, { waitUntil: "load", timeout: 30_000 });
          await page.waitForLoadState("networkidle", { timeout: 5_000 }).catch(() => undefined);
          if (res && res.status() >= 400) {
            findings.push({ code: "probe_http_error", severity: "error", message: `[${label}] ${url} responded HTTP ${res.status()}.`, ...(attributed ? { path: attributed } : {}) });
          }
          const slug = `${slugify(target.path)}@${vp.label}`;
          const shot = path.join(outDir, `${slug}.png`);
          await page.screenshot({ path: shot, fullPage: false });
          const aria = path.join(outDir, `${slug}.aria.yml`);
          fs.writeFileSync(aria, (await page.locator("body").ariaSnapshot()) + "\n");
          captures.push({ route: target.path, viewport: vp.label, screenshot: toRepoRel(root, shot), aria: toRepoRel(root, aria) });
          findings.push(
            ...(await auditPage(page, {
              label,
              path: attributed,
              budgets: contract.budgets,
              artSelectors: contract.probe.art_selectors,
              maxFocusSteps: contract.probe.max_focus_steps,
            })),
          );
        } catch (err) {
          findings.push({
            code: "probe_navigation_failed",
            severity: "error",
            message: `[${label}] Could not load ${url}: ${(err as Error).message.split("\n")[0]}`,
            ...(attributed ? { path: attributed } : {}),
          });
        } finally {
          await context.close();
        }
      }
    }
  } finally {
    await browser.close();
  }
  fs.writeFileSync(path.join(outDir, "captures.json"), JSON.stringify({ schema_version: "1", base_url: baseUrl, captures }, null, 2) + "\n");
  if (opts.sheet && captures.length) {
    const sheetOut = path.resolve(root, opts.sheet);
    await buildSheet(
      captures.map((c) => ({ file: path.join(root, c.screenshot), label: labelFromFile(c.screenshot).replace(/^root(?=\s)/, "/") })),
      { out: sheetOut, columns: Math.max(...targets.map((t) => t.viewports.length)), title: `waypost-ui probe · ${baseUrl}` },
    );
    process.stderr.write(`contact sheet: ${sheetOut}\n`);
  }
  process.stderr.write(`captures: ${outDir} (${captures.length} screenshot(s) + ARIA snapshots)\n`);
  return emit(applyRuleOverrides(findings, contract.rules), out);
}
