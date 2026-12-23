import type { Severity } from "./types.js";

/**
 * Default (un-overridden) severity of every finding code waypost-ui emits. For codes whose
 * severity depends on the finding (axe impact, target size), this is the STRICTEST default.
 * The CI policy floor compares effective severities (default + `rules` override) against it.
 */
const DEFAULTS: Record<string, Severity> = {
  // static
  css_raw_color: "error",
  css_gradient: "error",
  css_strict_value: "error",
  css_parse_error: "warning",
  tsx_inline_style_color: "error",
  html_inline_style_color: "error",
  static_unsupported_files: "info",
  rn_stylesheet_color: "error",
  tw_arbitrary_color: "error",
  tw_arbitrary_font_size: "warning",
  tw_arbitrary_spacing: "warning",
  tsx_parse_error: "warning",
  shell_chrome_outside_shell: "error",
  shell_duplicate_heading: "warning",
  dtcg_source_missing: "error",
  dtcg_source_rejected: "error",
  dtcg_invalid: "error",
  dtcg_css_output_missing: "error",
  dtcg_css_stale: "error",
  design_md_parse_error: "error",
  baseline_invalid: "error",
  baseline_suppressed: "info",
  ui_unregistered_routes: "info",
  ui_baseline_shrink: "info",
  ui_crutch_expired: "warning",
  ui_sync_failed: "info",
  // runtime
  layout_horizontal_overflow: "error",
  layout_text_clipped: "warning",
  layout_control_overlap: "error",
  target_size_small: "error",
  focus_obscured: "error",
  focus_partially_obscured: "warning",
  focus_not_visible: "warning",
  census_colors_over_budget: "error",
  census_font_sizes_over_budget: "error",
  census_radii_over_budget: "error",
  dom_node_budget_exceeded: "error",
  transfer_budget_exceeded: "error",
  sharpness_image: "warning",
  sharpness_sizes: "warning",
  sharpness_video: "warning",
  sharpness_canvas: "warning",
  sharpness_unmeasured: "info",
  probe_http_error: "error",
  probe_navigation_failed: "error",
  probe_zero_coverage: "error",
  probe_failed: "error",
  route_redirected: "warning",
  color_scheme_mismatch: "warning",
  color_scheme_unresponsive: "info",
};

/** Strictest default severity for `code`, or undefined for codes this version does not know. */
export function defaultSeverity(code: string): Severity | undefined {
  if (Object.hasOwn(DEFAULTS, code)) return DEFAULTS[code];
  if (code.startsWith("a11y_")) return "error"; // axe: critical/serious → error, else warning
  if (code.startsWith("design_md_")) return "error"; // linter errors → error, else warning
  if (code.startsWith("policy_floor_")) return "error";
  return undefined;
}
