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
