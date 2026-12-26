import { AxeBuilder } from "@axe-core/playwright";
import { chromium, type Browser, type Page } from "playwright";
import type { Budgets } from "../core/contract.js";
import type { Finding, Severity } from "../core/types.js";
import { pageGeometry } from "./page-geometry.js";

export interface Viewport {
  width: number;
  height: number;
  label: string;
}

export function parseViewport(spec: string): Viewport {
  const m = /^(\d{2,5})x(\d{2,5})$/.exec(spec.trim());
  if (!m) throw new Error(`invalid viewport "${spec}" (expected e.g. 1440x900)`);
  return { width: Number(m[1]), height: Number(m[2]), label: `${m[1]}x${m[2]}` };
}

export function parseList(v: string | undefined): string[] {
  return (v ?? "")
    .split(",")
    .map((s) => s.trim())
    .filter(Boolean);
}

export async function launchBrowser(): Promise<Browser> {
  try {
    return await chromium.launch({ headless: true });
  } catch (err) {
    const msg = (err as Error).message;
    if (/Executable doesn't exist|browserType\.launch/i.test(msg)) {
      throw new Error(`Playwright Chromium is not installed. Run: npx playwright install chromium\n${msg.split("\n")[0]}`);
    }
    throw err;
  }
}

export interface AuditOptions {
  /** Short location label used in messages, e.g. `/ @390x844`. */
  label: string;
  /** Repo-relative file the findings are attributed to (optional). */
  path?: string;
  budgets: Budgets;
  artSelectors: string[];
  maxFocusSteps: number;
  checks?: Partial<Record<"overflow" | "clipped" | "overlap" | "targets" | "focus" | "axe" | "census" | "scale", boolean>>;
  /** Restrict axe to these rule ids (e.g. ["color-contrast"]); default = WCAG 2.2 AA tag set. */
  axeRules?: string[];
}

const MAX_PER_CHECK = 12;

interface FocusStep {
  idx: number;
  desc: string;
  style: string;
  covered: number;
  points: number;
  coverer: string;
}

function focusStep(): FocusStep | null {
  const el = document.activeElement;
  if (!el || el === document.body || el === document.documentElement) return null;
  const describe = (n: Element) => {
    let s = n.tagName.toLowerCase();
    if (n.id) s += `#${n.id}`;
    const text = (n.getAttribute("aria-label") || (n as HTMLElement).innerText || "").trim().replace(/\s+/g, " ").slice(0, 32);
    return text ? `${s} "${text}"` : s;
  };
  let idx = Number(el.getAttribute("data-wpui-focus"));
  if (!el.hasAttribute("data-wpui-focus")) {
    idx = document.querySelectorAll("[data-wpui-focus]").length;
    el.setAttribute("data-wpui-focus", String(idx));
  } else return { idx, desc: describe(el), style: "", covered: -1, points: 0, coverer: "" }; // cycled
  const cs = getComputedStyle(el);
  const style = [cs.outlineStyle, cs.outlineWidth, cs.outlineColor, cs.outlineOffset, cs.boxShadow, cs.backgroundColor, cs.color, cs.borderColor, cs.textDecorationLine].join("|");
  const r = el.getBoundingClientRect();
  const pts: Array<[number, number]> = [
    [r.left + r.width / 2, r.top + r.height / 2],
    [r.left + 2, r.top + 2],
    [r.right - 2, r.top + 2],
    [r.left + 2, r.bottom - 2],
    [r.right - 2, r.bottom - 2],
  ];
  let covered = 0;
  let points = 0;
  let coverer = "";
  for (const [x, y] of pts) {
    if (x < 0 || y < 0 || x >= window.innerWidth || y >= window.innerHeight) continue;
    points++;
    const top = document.elementFromPoint(x, y);
    if (!top || el.contains(top) || top.contains(el)) continue;
    let n: Element | null = top;
    while (n && n !== document.body) {
      const p = getComputedStyle(n).position;
      if (p === "fixed" || p === "sticky") {
        covered++;
        coverer = describe(n);
        break;
      }
      n = n.parentElement;
    }
  }
  return { idx, desc: describe(el), style, covered, points, coverer };
}

function unfocusedStyles(): Record<string, string> {
  const out: Record<string, string> = {};
  for (const el of Array.from(document.querySelectorAll("[data-wpui-focus]"))) {
    (el as HTMLElement).blur();
    const cs = getComputedStyle(el);
    out[el.getAttribute("data-wpui-focus")!] = [cs.outlineStyle, cs.outlineWidth, cs.outlineColor, cs.outlineOffset, cs.boxShadow, cs.backgroundColor, cs.color, cs.borderColor, cs.textDecorationLine].join("|");
    el.removeAttribute("data-wpui-focus");
  }
  return out;
}

function capped<T>(items: T[], make: (item: T) => Finding, summary: (rest: number) => Finding): Finding[] {
  const out = items.slice(0, MAX_PER_CHECK).map(make);
  if (items.length > MAX_PER_CHECK) out.push(summary(items.length - MAX_PER_CHECK));
  return out;
}

function axeSeverity(impact: string | null | undefined): Severity {
  return impact === "critical" || impact === "serious" ? "error" : "warning";
}

/** Audit an already-loaded page. Deterministic: no network beyond the page itself, no LLMs. */
export async function auditPage(page: Page, opts: AuditOptions): Promise<Finding[]> {
  const on = (k: keyof NonNullable<AuditOptions["checks"]>) => opts.checks?.[k] !== false;
  const findings: Finding[] = [];
  const at = opts.label;
  const base = opts.path ? { path: opts.path } : {};
  const vw = page.viewportSize()?.width ?? 1280;
  const mobile = vw <= 500;
  const minTarget = mobile ? opts.budgets.min_touch_target_px : opts.budgets.min_desktop_target_px;

  const geo = await page.evaluate(pageGeometry, { artSelectors: opts.artSelectors, minTarget, viewportWidth: vw });

  if (on("overflow") && geo.docOverflow) {
    const o = geo.docOverflow;
    findings.push({
      ...base,
      code: "layout_horizontal_overflow",
      severity: "error",
      message: `[${at}] Page scrolls horizontally: document is ${o.scrollWidth}px wide in a ${o.innerWidth}px viewport.${
        o.offenders.length ? ` Widest offenders: ${o.offenders.join("; ")}.` : ""
      }`,
    });
  }
  if (on("clipped")) {
    findings.push(
      ...capped(
        geo.clipped,
        (c) => ({
          ...base,
          code: "layout_text_clipped",
          severity: "warning",
          message: `[${at}] Text is clipped in ${c.desc}: content ${c.scroll}px vs box ${c.client}px (${c.axis}-axis). Allow wrapping or give it room.`,
        }),
        (rest) => ({ ...base, code: "layout_text_clipped", severity: "warning", message: `[${at}] …and ${rest} more clipped element(s).` }),
      ),
    );
  }
  if (on("overlap")) {
    findings.push(
      ...capped(
        geo.overlaps,
        (o) => ({
          ...base,
          code: "layout_control_overlap",
          severity: "error",
          message: `[${at}] Interactive controls overlap by ${o.w}×${o.h}px: ${o.a} and ${o.b}.`,
        }),
        (rest) => ({ ...base, code: "layout_control_overlap", severity: "error", message: `[${at}] …and ${rest} more overlapping control pair(s).` }),
      ),
    );
  }
  if (on("targets")) {
    const hard = opts.budgets.min_desktop_target_px;
    findings.push(
      ...capped(
        geo.smallTargets,
        (t) => ({
          ...base,
          code: "target_size_small",
          severity: Math.min(t.w, t.h) < hard ? "error" : "warning",
          message: `[${at}] Target ${t.desc} is ${t.w}×${t.h}px; minimum is ${minTarget}×${minTarget}px on ${mobile ? "touch/mobile" : "desktop"}.`,
        }),
        (rest) => ({ ...base, code: "target_size_small", severity: "warning", message: `[${at}] …and ${rest} more undersized target(s).` }),
      ),
    );
  }

  if (on("focus") && opts.maxFocusSteps > 0) {
    const steps: FocusStep[] = [];
    await page.evaluate(() => {
      (document.activeElement as HTMLElement | null)?.blur?.();
      window.scrollTo(0, 0);
    });
    for (let i = 0; i < opts.maxFocusSteps; i++) {
      await page.keyboard.press("Tab");
      const s = await page.evaluate(focusStep);
      if (!s) continue;
      if (s.covered === -1) break; // focus cycled back to the start
      steps.push(s);
    }
    const unfocused = await page.evaluate(unfocusedStyles);
    for (const s of steps) {
      if (s.points > 0 && s.covered >= s.points) {
        findings.push({ ...base, code: "focus_obscured", severity: "error", message: `[${at}] Focused ${s.desc} is completely hidden behind fixed/sticky ${s.coverer} (WCAG 2.4.11).` });
      } else if (s.covered > 0) {
        findings.push({ ...base, code: "focus_partially_obscured", severity: "warning", message: `[${at}] Focused ${s.desc} is partly covered by fixed/sticky ${s.coverer}. Add scroll-padding-top.` });
      }
      if (unfocused[String(s.idx)] === s.style) {
        findings.push({ ...base, code: "focus_not_visible", severity: "warning", message: `[${at}] Keyboard focus on ${s.desc} has no visible style change (outline/box-shadow/colors). Add a :focus-visible style.` });
      }
    }
  }

  if (on("axe")) {
    let builder = new AxeBuilder({ page });
    builder = opts.axeRules?.length ? builder.withRules(opts.axeRules) : builder.withTags(["wcag2a", "wcag2aa", "wcag21a", "wcag21aa", "wcag22aa"]);
    // Target size is covered by the budget-aware target_size_small check above.
    if (on("targets") && !opts.axeRules?.length) builder = builder.disableRules(["target-size"]);
    for (const sel of ["[data-waypost-art]", ...opts.artSelectors]) builder = builder.exclude(sel);
    const results = await builder.analyze();
    for (const v of results.violations) {
      const first = v.nodes[0];
      const detail = first?.any?.[0]?.message ?? first?.failureSummary?.split("\n")[1]?.trim() ?? "";
      findings.push({
        ...base,
        code: `a11y_${v.id.replace(/-/g, "_")}`,
        severity: axeSeverity(v.impact),
        message: `[${at}] ${v.help} — ${v.nodes.length} node(s), e.g. ${first?.target?.join(" ") ?? "?"}${detail ? `: ${detail}` : ""} (${v.helpUrl.replace(/\?.*$/, "")})`,
      });
    }
  }

  if (on("census")) {
    const c = geo.census;
    const budget = (code: string, what: string, values: string[], max: number) => {
      if (values.length > max) {
        findings.push({
          ...base,
          code,
          severity: "error",
          message: `[${at}] ${values.length} distinct rendered ${what} (budget ${max}). Least-used: ${values.slice(-6).join(", ")}. Consolidate onto tokens or mark bespoke art with data-waypost-art.`,
        });
      }
    };
    budget("census_colors_over_budget", "colors", c.colors, opts.budgets.max_rendered_colors);
    budget("census_font_sizes_over_budget", "font sizes", c.fontSizes, opts.budgets.max_font_sizes);
    budget("census_radii_over_budget", "border radii", c.radii, opts.budgets.max_radii);
  }
  if (on("scale") && opts.budgets.max_dom_nodes > 0 && geo.domNodes > opts.budgets.max_dom_nodes) {
    findings.push({
      ...base,
      code: "dom_node_budget_exceeded",
      severity: "error",
      message: `[${at}] ${geo.domNodes} DOM elements rendered (budget ${opts.budgets.max_dom_nodes}).${
        geo.domHotspots.length ? ` Largest repeated groups: ${geo.domHotspots.join("; ")}.` : ""
      } Paginate, virtualise or cluster large lists/maps.`,
    });
  }
  return findings;
}

/** A network response counted toward the transfer budget. */
export interface TransferEntry {
  url: string;
  type: string;
  bytes: number;
}

/** Resource types counted by `max_transfer_kb`: the HTML document plus JS/CSS assets. */
export const TRANSFER_TYPES = new Set(["document", "script", "stylesheet"]);

/** Resolve `p`, or `fallback` once `ms` elapse (the underlying promise is abandoned, never awaited). */
export function withDeadline<T>(p: Promise<T>, ms: number, fallback: T): Promise<T> {
  let timer: NodeJS.Timeout | undefined;
  const timeout = new Promise<T>((resolve) => {
    timer = setTimeout(() => resolve(fallback), Math.max(0, ms));
  });
  return Promise.race([p.catch(() => fallback), timeout]).finally(() => clearTimeout(timer));
}

/**
 * Bytes on the wire for one response: encoded body size from the network layer, falling
 * back to Content-Length, then the decoded body length. Only a response whose request has
 * FINISHED is asked for sizes/body (those calls wait for completion, which never comes for
 * a stalled stream / long-poll); unfinished ones count their Content-Length only.
 */
export async function responseBytes(res: import("playwright").Response, finished = true, timeoutMs = 2_000): Promise<number> {
  const declared = Number(res.headers()["content-length"]);
  const headerBytes = Number.isFinite(declared) && declared > 0 ? declared : 0;
  if (!finished) return headerBytes;
  const sizes = await withDeadline(res.request().sizes(), timeoutMs, undefined);
  if (sizes && sizes.responseBodySize > 0) return sizes.responseBodySize;
  if (headerBytes) return headerBytes;
  const body = await withDeadline(res.body(), timeoutMs, undefined);
  return body ? body.length : 0;
}

/**
 * Transfer entries for every captured response under ONE overall deadline, so a stalled
 * response can never hang the probe (or keep `finally { context.close() }` from running).
 */
export async function collectTransfer(
  responses: import("playwright").Response[],
  finished: ReadonlySet<import("playwright").Request>,
  deadlineMs = 5_000,
): Promise<{ entries: TransferEntry[]; pending: number }> {
  const start = Date.now();
  const entries: TransferEntry[] = [];
  let pending = 0;
  await Promise.all(
    responses.map(async (r) => {
      const done = finished.has(r.request());
      if (!done) pending++;
      const left = deadlineMs - (Date.now() - start);
      const bytes = await withDeadline(responseBytes(r, done, Math.max(0, left)), Math.max(0, left), 0);
      entries.push({ url: r.url(), type: r.request().resourceType(), bytes });
    }),
  );
  entries.sort((a, b) => a.url.localeCompare(b.url) || a.type.localeCompare(b.type));
  return { entries, pending };
}

export function transferFinding(entries: TransferEntry[], maxKb: number, at: string, base: { path?: string }): Finding | undefined {
  if (maxKb <= 0) return undefined;
  const total = entries.reduce((n, e) => n + e.bytes, 0);
  if (total <= maxKb * 1024) return undefined;
  const kb = (n: number) => `${Math.round(n / 102.4) / 10}KB`;
  const top = [...entries]
    .sort((a, b) => b.bytes - a.bytes)
    .slice(0, 3)
    .map((e) => `${e.type} ${e.url.replace(/^https?:\/\/[^/]+/, "").slice(0, 60) || "/"} (${kb(e.bytes)})`);
  return {
    ...base,
    code: "transfer_budget_exceeded",
    severity: "error",
    message: `[${at}] Route loaded ${kb(total)} of HTML/JS/CSS across ${entries.length} response(s) (budget ${maxKb}KB). Largest: ${top.join("; ")}. Split the route bundle, lazy-load heavy widgets, or trim dependencies.`,
  };
}

export interface CensusSummary {
  colors: number;
  fontSizes: number;
  radii: number;
}
