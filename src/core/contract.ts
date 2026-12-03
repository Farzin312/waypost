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
}

export interface Budgets {
  max_rendered_colors: number;
  max_font_sizes: number;
  max_radii: number;
  min_touch_target_px: number;
  min_desktop_target_px: number;
}

export interface Contract {
  schema_version: "1";
  framework: Framework;
  tokens: { sources: string[]; dtcg_sources: string[]; css_output: string };
  art_slots: string[];
  shells: ShellDef[];
  budgets: Budgets;
  routes: RouteDef[];
  baseline: string;
  /** Optional extensions (all have permissive defaults). */
  forbid_gradients: boolean;
  rules: Record<string, RuleSetting>;
  ignore: string[];
  css: { strict_properties: string[] };
  design_md: string;
  probe: { base_url: string; art_selectors: string[]; max_focus_steps: number };
}

export const DEFAULT_BUDGETS: Budgets = {
  max_rendered_colors: 32,
  max_font_sizes: 10,
  max_radii: 8,
  min_touch_target_px: 44,
  min_desktop_target_px: 24,
};

export const DEFAULT_VIEWPORTS = ["1440x900", "390x844"];

export const DEFAULT_STRICT_PROPERTIES = ["/color$/", "fill", "stroke"];

export function defaultContract(overrides: Partial<Contract> = {}): Contract {
  return {
    schema_version: "1",
    framework: "unknown",
    tokens: { sources: [], dtcg_sources: [], css_output: "" },
    art_slots: [],
    shells: [],
    budgets: { ...DEFAULT_BUDGETS },
    routes: [],
    baseline: DEFAULT_BASELINE_PATH,
    forbid_gradients: false,
    rules: {},
    ignore: [],
    css: { strict_properties: [...DEFAULT_STRICT_PROPERTIES] },
    design_md: "DESIGN.md",
    probe: { base_url: "", art_selectors: [], max_focus_steps: 15 },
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
  "ignore",
  "css",
  "design_md",
  "probe",
]);

const VIEWPORT_RE = /^\d{2,5}x\d{2,5}$/;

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
  c.art_slots = strArray(raw.art_slots, "art_slots", problems);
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
        if (!["error", "warning", "info", "off"].includes(String(v))) problems.push(`rules.${k} must be error|warning|info|off`);
        else c.rules[k] = v as RuleSetting;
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
    art_slots: c.art_slots,
    shells: c.shells,
    budgets: c.budgets,
    routes: c.routes,
    baseline: c.baseline,
  };
  if (c.forbid_gradients) doc.forbid_gradients = true;
  if (Object.keys(c.rules).length) doc.rules = c.rules;
  if (c.ignore.length) doc.ignore = c.ignore;
  const body = YAML.stringify(doc, { lineWidth: 0 });
  return (header ? header.trimEnd() + "\n" : "") + body;
}
