import fs from "node:fs";
import path from "node:path";
import YAML from "yaml";
import type { RuleSetting } from "./types.js";

export const DEFAULT_CONTRACT_PATH = "ui/contract.v1.yaml";
export const DEFAULT_BASELINE_PATH = ".waypost-ui.baseline.json";
export const FRAMEWORKS = ["nextjs", "expo", "vite", "react", "html", "unknown"] as const;
export type Framework = (typeof FRAMEWORKS)[number];

export interface ShellDef {
  id: string;
  file: string;
  routes: string[];
  owns_heading: boolean;
}

export interface RouteDef {
  path: string;
  shell?: string;
  viewports?: string[];
  /**
   * Served without a file-system page (rewrites, middleware, a proxy, a CMS catch-all…):
   * never reported as stale and never pruned by `sync --apply`.
   */
  custom?: boolean;
}

export interface Budgets {
  max_rendered_colors: number;
  max_font_sizes: number;
  max_radii: number;
  min_touch_target_px: number;
  min_desktop_target_px: number;
  /** Runtime scale budget: total DOM elements per rendered route (`probe`). */
  max_dom_nodes: number;
  /** Runtime scale budget: HTML document + JS + CSS response bytes per route load, in KB (`probe`). */
  max_transfer_kb: number;
}

/** An art slot with optional review metadata (`{ pattern, reason?, review_after? }`). */
export interface ArtSlotEntry {
  pattern: string;
  reason?: string;
  /** UTC date (YYYY-MM-DD) after which this exemption must be re-reviewed. */
  review_after?: string;
}

/** A temporary, dated UI exemption ("crutch") that must be revisited. */
export interface Crutch {
  id: string;
  summary: string;
  review_after: string;
}

/** A real screen: CSS pixels, density, and how far the browser is zoomed in. */
export interface SharpnessScreen {
  width: number;
  height: number;
  density: number;
  zoom: number;
  label: string;
}

/** What this product asks of its pictures, films and canvases (`probe.sharpness`). */
export interface SharpnessSettings {
  enabled: boolean;
  screens: SharpnessScreen[];
  /** Screen pixels one file pixel may cover before the picture is reported. */
  max_stretch: number;
  /** Densities above this count as this: more pixels per point cannot be seen at reading distance. */
  max_density: number;
  /** Pictures shown smaller than this on both sides are left out (CSS pixels). */
  min_size: number;
  /** Pictures people enlarge, or that a camera moves into further than the scroll shows. */
  zoom: Array<{ selector: string; factor: number }>;
  /** Pictures that are meant to be soft. */
  ignore: string[];
}

export interface Contract {
  schema_version: "1";
  framework: Framework;
  tokens: { sources: string[]; dtcg_sources: string[]; css_output: string };
  /** Art slot patterns / component names (object entries are flattened to their `pattern`). */
  art_slots: string[];
  /** Full art slot entries, including optional `reason` / `review_after`. */
  art_slot_entries: ArtSlotEntry[];
  shells: ShellDef[];
  budgets: Budgets;
  routes: RouteDef[];
  baseline: string;
  /** Optional extensions (all have permissive defaults). */
  forbid_gradients: boolean;
  rules: Record<string, RuleSetting>;
  /** `review_after` dates for rule overrides written in object form (`code: { severity, review_after }`). */
  rule_reviews: Record<string, string>;
  /** Dated temporary exemptions; `waypost-ui sync --check` fails once `review_after` has passed. */
  crutches: Crutch[];
  ignore: string[];
  css: { strict_properties: string[] };
  design_md: string;
  probe: { base_url: string; art_selectors: string[]; max_focus_steps: number; sharpness: SharpnessSettings };
}

export const DEFAULT_BUDGETS: Budgets = {
  max_rendered_colors: 32,
  max_font_sizes: 10,
  max_radii: 8,
  min_touch_target_px: 44,
  min_desktop_target_px: 24,
  max_dom_nodes: 2500,
  max_transfer_kb: 600,
};

export const DEFAULT_VIEWPORTS = ["1440x900", "390x844"];

/** A large laptop, a desk monitor and a phone: together they catch what one screen hides. */
export const DEFAULT_SCREENS = ["1728x1117@2", "2560x1440@1", "390x844@3"];

const SCREEN_RE = /^(\d{3,5})x(\d{3,5})@(\d(?:\.\d+)?)(?:\s+zoom\s+(\d{3})%)?$/;

/** `1728x1117@2`, or `1728x1117@2 zoom 150%` for a page people enlarge in the browser. */
export function parseScreen(spec: string): SharpnessScreen {
  const m = SCREEN_RE.exec(spec.trim());
  const density = Number(m?.[3]);
  const zoom = Number(m?.[4] ?? 100) / 100;
  if (!m || Number(m[1]) < 200 || Number(m[2]) < 200 || density < 1 || zoom < 1 || zoom > 5) throw new Error(`invalid screen "${spec}" (expected e.g. 1728x1117@2 or 1728x1117@2 zoom 150%)`);
  return { width: Number(m[1]), height: Number(m[2]), density, zoom, label: spec.trim().replace(/\s+/g, " ") };
}

export function defaultSharpness(): SharpnessSettings {
  return { enabled: true, screens: DEFAULT_SCREENS.map(parseScreen), max_stretch: 1.25, max_density: 2, min_size: 40, zoom: [], ignore: [] };
}

export const DEFAULT_STRICT_PROPERTIES = ["/color$/", "fill", "stroke"];

export function defaultContract(overrides: Partial<Contract> = {}): Contract {
  return {
    schema_version: "1",
    framework: "unknown",
    tokens: { sources: [], dtcg_sources: [], css_output: "" },
    art_slots: [],
    art_slot_entries: [],
    shells: [],
    budgets: { ...DEFAULT_BUDGETS },
    routes: [],
    baseline: DEFAULT_BASELINE_PATH,
    forbid_gradients: false,
    rules: {},
    rule_reviews: {},
    crutches: [],
    ignore: [],
    css: { strict_properties: [...DEFAULT_STRICT_PROPERTIES] },
    design_md: "DESIGN.md",
    probe: { base_url: "", art_selectors: [], max_focus_steps: 15, sharpness: defaultSharpness() },
    ...overrides,
  };
}

export class ContractError extends Error {
  constructor(
    message: string,
    readonly problems: string[] = [],
  ) {
    super(message);
    this.name = "ContractError";
  }
}

const TOP_LEVEL_KEYS = new Set([
  "schema_version",
  "framework",
  "tokens",
  "art_slots",
  "shells",
  "budgets",
  "routes",
  "baseline",
  "forbid_gradients",
  "rules",
  "crutches",
  "ignore",
  "css",
  "design_md",
  "probe",
]);

const VIEWPORT_RE = /^\d{2,5}x\d{2,5}$/;
const DATE_RE = /^\d{4}-\d{2}-\d{2}$/;

/** True for a real calendar date written as YYYY-MM-DD. */
export function isIsoDate(v: unknown): v is string {
  if (typeof v !== "string" || !DATE_RE.test(v)) return false;
  const d = new Date(`${v}T00:00:00Z`);
  return !Number.isNaN(d.getTime()) && d.toISOString().slice(0, 10) === v;
}

/** Today's UTC date as YYYY-MM-DD (override with $WAYPOST_UI_TODAY for reproducible runs). */
export function todayUtc(): string {
  const env = process.env.WAYPOST_UI_TODAY;
  if (env && isIsoDate(env)) return env;
  return new Date().toISOString().slice(0, 10);
}

function reviewDate(v: unknown, where: string, problems: string[]): string | undefined {
  if (v === undefined || v === null) return undefined;
  // YAML 1.1 parsers may hand back a Date for unquoted timestamps.
  const s = v instanceof Date ? v.toISOString().slice(0, 10) : v;
  if (!isIsoDate(s)) {
    problems.push(`${where} must be a date written as YYYY-MM-DD`);
    return undefined;
  }
  return s;
}

function isObj(v: unknown): v is Record<string, unknown> {
  return typeof v === "object" && v !== null && !Array.isArray(v);
}

function strArray(v: unknown, where: string, problems: string[]): string[] {
  if (v === undefined || v === null) return [];
  if (!Array.isArray(v) || v.some((x) => typeof x !== "string" || x.trim() === "")) {
    problems.push(`${where} must be a list of non-empty strings`);
    return [];
  }
  return v as string[];
}

/** `probe.sharpness`: false (or off) switches the check off; a mapping changes single settings. */
function parseSharpness(raw: unknown, problems: string[]): SharpnessSettings {
  const s = defaultSharpness();
  const at = "probe.sharpness";
  if (raw === undefined || raw === null || raw === true) return s;
  if (raw === false || raw === "off") return { ...s, enabled: false };
  if (!isObj(raw)) {
    problems.push(`${at} must be off or a mapping`);
    return s;
  }
  const number = (key: "max_stretch" | "max_density" | "min_size", min: number) => {
    const v = raw[key];
    if (v === undefined || v === null) return;
    if (typeof v !== "number" || !Number.isFinite(v) || v < min) problems.push(`${at}.${key} must be a number of at least ${min}`);
    else s[key] = v;
  };
  number("max_stretch", 1);
  number("max_density", 1);
  number("min_size", 0);
  if (raw.screens !== undefined && raw.screens !== null) {
    const specs = strArray(raw.screens, `${at}.screens`, problems);
    if (Array.isArray(raw.screens) && !raw.screens.length) problems.push(`${at}.screens needs at least one screen (or set ${at}: off)`);
    s.screens = specs.flatMap((spec) => {
      try {
        return [parseScreen(spec)];
      } catch (err) {
        problems.push(`${at}.screens: ${(err as Error).message}`);
        return [];
      }
    });
  }
  if (raw.zoom !== undefined && raw.zoom !== null) {
    if (!Array.isArray(raw.zoom)) problems.push(`${at}.zoom must be a list of { selector, factor }`);
    else
      raw.zoom.forEach((z, i) => {
        if (!isObj(z) || typeof z.selector !== "string" || !z.selector.trim() || typeof z.factor !== "number" || !(z.factor >= 1 && z.factor <= 10))
          problems.push(`${at}.zoom[${i}] needs a "selector" and a "factor" from 1 to 10`);
        else s.zoom.push({ selector: z.selector, factor: z.factor });
      });
  }
  s.ignore = strArray(raw.ignore, `${at}.ignore`, problems);
  for (const key of Object.keys(raw)) if (!["screens", "max_stretch", "max_density", "min_size", "zoom", "ignore"].includes(key)) problems.push(`${at}: unknown key "${key}"`);
  return s;
}

/** Parse + validate a contract document. Throws ContractError with every problem found. */
export function parseContract(text: string, source = DEFAULT_CONTRACT_PATH): Contract {
  let raw: unknown;
  try {
    raw = YAML.parse(text);
  } catch (err) {
    throw new ContractError(`${source}: invalid YAML: ${(err as Error).message}`);
  }
  if (!isObj(raw)) throw new ContractError(`${source}: expected a YAML mapping at the top level`);
  const problems: string[] = [];
  for (const key of Object.keys(raw)) {
    if (!TOP_LEVEL_KEYS.has(key)) problems.push(`unknown top-level key "${key}"`);
  }
  if (String(raw.schema_version) !== "1") problems.push(`schema_version must be "1" (got ${JSON.stringify(raw.schema_version)})`);

  const c = defaultContract();
  if (raw.framework !== undefined) {
    if (!FRAMEWORKS.includes(raw.framework as Framework)) problems.push(`framework must be one of ${FRAMEWORKS.join(" | ")}`);
    else c.framework = raw.framework as Framework;
  }
  if (raw.tokens !== undefined) {
    if (!isObj(raw.tokens)) problems.push("tokens must be a mapping");
    else {
      c.tokens.sources = strArray(raw.tokens.sources, "tokens.sources", problems);
      c.tokens.dtcg_sources = strArray(raw.tokens.dtcg_sources, "tokens.dtcg_sources", problems);
      if (raw.tokens.css_output !== undefined && raw.tokens.css_output !== null) {
        if (typeof raw.tokens.css_output !== "string") problems.push("tokens.css_output must be a string");
        else c.tokens.css_output = raw.tokens.css_output;
      }
    }
  }
  if (raw.art_slots !== undefined && raw.art_slots !== null) {
    if (!Array.isArray(raw.art_slots)) problems.push("art_slots must be a list of globs, component names, or { pattern, reason?, review_after? }");
    else
      raw.art_slots.forEach((a, i) => {
        if (typeof a === "string" && a.trim()) {
          c.art_slot_entries.push({ pattern: a });
          return;
        }
        if (!isObj(a) || typeof a.pattern !== "string" || !a.pattern.trim()) {
          problems.push(`art_slots[${i}] must be a non-empty string or { pattern, reason?, review_after? }`);
          return;
        }
        const entry: ArtSlotEntry = { pattern: a.pattern };
        if (a.reason !== undefined && a.reason !== null) {
          if (typeof a.reason !== "string") problems.push(`art_slots[${i}].reason must be a string`);
          else entry.reason = a.reason;
        }
        const review = reviewDate(a.review_after, `art_slots[${i}].review_after`, problems);
        if (review) entry.review_after = review;
        for (const k of Object.keys(a)) if (!["pattern", "reason", "review_after"].includes(k)) problems.push(`art_slots[${i}]: unknown key "${k}"`);
        c.art_slot_entries.push(entry);
      });
    c.art_slots = c.art_slot_entries.map((e) => e.pattern);
  }
  c.ignore = strArray(raw.ignore, "ignore", problems);

  if (raw.shells !== undefined && raw.shells !== null) {
    if (!Array.isArray(raw.shells)) problems.push("shells must be a list");
    else {
      const ids = new Set<string>();
      raw.shells.forEach((s, i) => {
        if (!isObj(s) || typeof s.id !== "string" || typeof s.file !== "string") {
          problems.push(`shells[${i}] needs string "id" and "file"`);
          return;
        }
        if (ids.has(s.id)) problems.push(`shells[${i}]: duplicate id "${s.id}"`);
        ids.add(s.id);
        c.shells.push({
          id: s.id,
          file: s.file,
          routes: strArray(s.routes, `shells[${i}].routes`, problems),
          owns_heading: s.owns_heading === true,
        });
      });
    }
  }

  if (raw.budgets !== undefined && raw.budgets !== null) {
    if (!isObj(raw.budgets)) problems.push("budgets must be a mapping");
    else {
      for (const [k, v] of Object.entries(raw.budgets)) {
        if (!(k in DEFAULT_BUDGETS)) problems.push(`unknown budget "${k}"`);
        else if (typeof v !== "number" || !Number.isFinite(v) || v < 0) problems.push(`budgets.${k} must be a non-negative number`);
        else c.budgets[k as keyof Budgets] = v;
      }
    }
  }

  if (raw.routes !== undefined && raw.routes !== null) {
    if (!Array.isArray(raw.routes)) problems.push("routes must be a list");
    else {
      raw.routes.forEach((r, i) => {
        const route = typeof r === "string" ? { path: r } : r;
        if (!isObj(route) || typeof route.path !== "string" || !route.path.startsWith("/")) {
          problems.push(`routes[${i}] needs a "path" starting with "/"`);
          return;
        }
        const viewports = strArray(route.viewports, `routes[${i}].viewports`, problems);
        for (const vp of viewports) if (!VIEWPORT_RE.test(vp)) problems.push(`routes[${i}]: viewport "${vp}" must look like 1440x900`);
        const def: RouteDef = { path: route.path };
        if (typeof route.shell === "string") def.shell = route.shell;
        if (viewports.length) def.viewports = viewports;
        if (route.custom !== undefined && route.custom !== null) {
          if (typeof route.custom !== "boolean") problems.push(`routes[${i}].custom must be true or false`);
          else if (route.custom) def.custom = true;
        }
        c.routes.push(def);
      });
    }
  }

  if (raw.baseline !== undefined) {
    if (typeof raw.baseline !== "string" || !raw.baseline) problems.push("baseline must be a file path");
    else c.baseline = raw.baseline;
  }
  if (raw.forbid_gradients !== undefined) {
    if (typeof raw.forbid_gradients !== "boolean") problems.push("forbid_gradients must be true or false");
    else c.forbid_gradients = raw.forbid_gradients;
  }
  if (raw.rules !== undefined && raw.rules !== null) {
    if (!isObj(raw.rules)) problems.push("rules must be a mapping of finding code -> error|warning|info|off");
    else
      for (const [k, v] of Object.entries(raw.rules)) {
        // Object form: `code: { severity: off, review_after: 2026-06-30, reason?: "..." }`.
        const severity = isObj(v) ? v.severity : v;
        if (!["error", "warning", "info", "off"].includes(String(severity))) {
          problems.push(`rules.${k} must be error|warning|info|off (or { severity, review_after?, reason? })`);
          continue;
        }
        c.rules[k] = severity as RuleSetting;
        if (isObj(v)) {
          const review = reviewDate(v.review_after, `rules.${k}.review_after`, problems);
          if (review) c.rule_reviews[k] = review;
          for (const key of Object.keys(v)) if (!["severity", "review_after", "reason"].includes(key)) problems.push(`rules.${k}: unknown key "${key}"`);
        }
      }
  }
  if (raw.crutches !== undefined && raw.crutches !== null) {
    if (!Array.isArray(raw.crutches)) problems.push("crutches must be a list of { id, summary, review_after }");
    else {
      const ids = new Set<string>();
      raw.crutches.forEach((x, i) => {
        if (!isObj(x) || typeof x.id !== "string" || !x.id.trim() || typeof x.summary !== "string") {
          problems.push(`crutches[${i}] needs string "id" and "summary"`);
          return;
        }
        if (ids.has(x.id)) problems.push(`crutches[${i}]: duplicate id "${x.id}"`);
        ids.add(x.id);
        const review = reviewDate(x.review_after, `crutches[${i}].review_after`, problems);
        if (x.review_after === undefined || x.review_after === null) problems.push(`crutches[${i}] needs review_after (YYYY-MM-DD)`);
        if (review) c.crutches.push({ id: x.id, summary: x.summary, review_after: review });
      });
    }
  }
  if (raw.css !== undefined && raw.css !== null) {
    if (!isObj(raw.css)) problems.push("css must be a mapping");
    else if (raw.css.strict_properties !== undefined) c.css.strict_properties = strArray(raw.css.strict_properties, "css.strict_properties", problems);
  }
  if (raw.design_md !== undefined) {
    if (typeof raw.design_md !== "string") problems.push("design_md must be a path");
    else c.design_md = raw.design_md;
  }
  if (raw.probe !== undefined && raw.probe !== null) {
    if (!isObj(raw.probe)) problems.push("probe must be a mapping");
    else {
      if (typeof raw.probe.base_url === "string") c.probe.base_url = raw.probe.base_url;
      c.probe.art_selectors = strArray(raw.probe.art_selectors, "probe.art_selectors", problems);
      if (raw.probe.max_focus_steps !== undefined) {
        const n = raw.probe.max_focus_steps;
        if (typeof n !== "number" || n < 0 || !Number.isInteger(n)) problems.push("probe.max_focus_steps must be a non-negative integer");
        else c.probe.max_focus_steps = n;
      }
      c.probe.sharpness = parseSharpness(raw.probe.sharpness, problems);
    }
  }
  for (const route of c.routes) {
    if (route.shell && !c.shells.some((s) => s.id === route.shell)) problems.push(`route "${route.path}" references unknown shell "${route.shell}"`);
  }
  if (problems.length) throw new ContractError(`${source}: ${problems.length} contract problem(s): ${problems.join("; ")}`, problems);
  return c;
}

export function loadContract(root: string, contractPath = DEFAULT_CONTRACT_PATH): Contract {
  const abs = path.resolve(root, contractPath);
  if (!fs.existsSync(abs)) throw new ContractError(`contract not found at ${contractPath} (run \`waypost-ui init\` first)`);
  return parseContract(fs.readFileSync(abs, "utf8"), contractPath);
}

/** Serialise a contract in the canonical, human-friendly field order. */
export function serializeContract(c: Contract, header?: string): string {
  const doc: Record<string, unknown> = {
    schema_version: "1",
    framework: c.framework,
    tokens: c.tokens,
    art_slots: c.art_slot_entries.length
      ? c.art_slot_entries.map((e) => (e.reason || e.review_after ? e : e.pattern))
      : c.art_slots,
    shells: c.shells,
    budgets: c.budgets,
    routes: c.routes,
    baseline: c.baseline,
  };
  if (c.forbid_gradients) doc.forbid_gradients = true;
  if (Object.keys(c.rules).length) {
    doc.rules = Object.fromEntries(
      Object.entries(c.rules).map(([k, v]) => [k, c.rule_reviews[k] ? { severity: v, review_after: c.rule_reviews[k] } : v]),
    );
  }
  if (c.crutches.length) doc.crutches = c.crutches;
  if (c.ignore.length) doc.ignore = c.ignore;
  const body = YAML.stringify(doc, { lineWidth: 0 });
  return (header ? header.trimEnd() + "\n" : "") + body;
}
