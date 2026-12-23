import { expansions, intersectAllowances, parseBaseline, type BaselineEntry } from "../core/baseline.js";
import { defaultSeverity } from "../core/codes.js";
import { DEFAULT_VIEWPORTS, parseContract, type Budgets, type Contract } from "../core/contract.js";
import { matchCountIn } from "../core/files.js";
import { gitListFiles, gitReadFile, gitRefExists } from "../core/git.js";
import { matchDiscovered, routesFromFileList, type DiscoveredRoute } from "../core/routes.js";
import type { Finding, RuleSetting } from "../core/types.js";

export interface FloorResult {
  findings: Finding[];
  /** Effective ratchet cap (base ∩ candidate) when a base baseline floor applies. */
  allowance?: BaselineEntry[];
}

const STRICTNESS: Record<RuleSetting, number> = { error: 3, warning: 2, info: 1, off: 0 };

/** Budgets where `0` means "disabled" (no limit) rather than "nothing allowed". */
const ZERO_DISABLES = new Set<keyof Budgets>(["max_dom_nodes", "max_transfer_kb"]);

/** Effective numeric limit: `0` on a disable-able budget is +∞ (never tighter than a positive limit). */
export function effectiveBudget(key: keyof Budgets, value: number): number {
  return ZERO_DISABLES.has(key) && value === 0 ? Number.POSITIVE_INFINITY : value;
}

/** True when `cand` is looser than `base` for this budget (max_* higher, min_* lower; 0 = disabled where applicable). */
export function budgetLoosened(key: keyof Budgets, baseVal: number, cand: number): boolean {
  const b = effectiveBudget(key, baseVal);
  const c = effectiveBudget(key, cand);
  return key.startsWith("min_") ? c < b : c > b;
}

/**
 * Effective severity of `code` under `rules`. Unknown codes resolve conservatively: on the base side
 * an unknown default counts as `error` (strictest), on the candidate side as `info` (weakest), so
 * neither adding a downgrade nor deleting a stricter override can slip through unnoticed.
 */
export function effectiveSeverity(code: string, rules: Record<string, RuleSetting>, side: "base" | "candidate"): RuleSetting {
  const o = rules[code];
  if (o !== undefined) return o;
  return defaultSeverity(code) ?? (side === "base" ? "error" : "info");
}

const fmt = (v: number) => (v === Number.POSITIVE_INFINITY ? "0 (disabled)" : String(v));

/**
 * CI base-branch policy floor. Compares the candidate contract/baseline with the versions on `ref`
 * and rejects silent weakening: removed live token sources / shells / probed routes, narrowed shell
 * ownership, loosened budgets or effective rule severities, scope expansion (new ignore globs, art
 * slots, token-exempt files, art selectors) and any baseline allowance growth. Every weakening is an
 * `error` unless `--allow-floor-override` is passed (then a reviewed `warning`). Liveness is judged
 * against the BASE tree, never the candidate's (deleting a file must not turn its entry "dead").
 */
export function checkPolicyFloor(opts: {
  root: string;
  ref: string;
  contractPath: string;
  contract: Contract;
  candidateBaseline: BaselineEntry[] | undefined;
  allowOverride: boolean;
}): FloorResult {
  const { root, ref, contractPath, contract } = opts;
  const findings: Finding[] = [];
  const sev = (s: "error" | "warning"): "error" | "warning" => (s === "error" && opts.allowOverride ? "warning" : s);
  const suffix = opts.allowOverride ? " (allowed by --allow-floor-override; make sure this was reviewed)" : " Pass --allow-floor-override only after review.";
  const f = (code: string, severity: "error" | "info", message: string, path = contractPath) =>
    findings.push({ code, severity: severity === "info" ? "info" : sev(severity), message: severity === "info" ? message : message + suffix, path });

  let refOk = false;
  try {
    refOk = gitRefExists(root, ref);
  } catch (err) {
    findings.push({ code: "policy_floor_ref_missing", severity: "error", message: `Base ref is unusable: ${(err as Error).message}` });
    return { findings };
  }
  if (!refOk) {
    findings.push({
      code: "policy_floor_ref_missing",
      severity: "error",
      message: `Base ref "${ref}" is not available. Fetch it (e.g. git fetch origin ${ref}) so the policy floor can be enforced.`,
    });
    return { findings };
  }
  const baseFile = gitReadFile(root, ref, contractPath);
  if (baseFile.kind === "absent") {
    findings.push({ code: "policy_floor_no_base_contract", severity: "info", message: `No ${contractPath} on ${ref}; policy floor starts with this change.`, path: contractPath });
    return { findings };
  }
  if (baseFile.kind === "error") {
    // Unreadable is NOT "absent": fail closed instead of silently skipping the floor.
    f("policy_floor_base_unreadable", "error", `Could not read ${contractPath} on ${ref} (${baseFile.message}); the policy floor cannot be evaluated.`);
    return { findings, allowance: opts.allowOverride ? opts.candidateBaseline : [] };
  }
  let base: Contract;
  try {
    base = parseContract(baseFile.text, `${ref}:${contractPath}`);
  } catch (err) {
    f("policy_floor_base_invalid", "error", `Base contract on ${ref} is invalid, so the policy floor cannot be evaluated: ${(err as Error).message}`);
    return { findings, allowance: opts.allowOverride ? opts.candidateBaseline : [] };
  }

  // The base tree decides liveness. If it cannot be listed, every removed entry counts as live (fail closed).
  let baseFilesCache: string[] | null | undefined;
  const baseFiles = (): string[] | null => {
    if (baseFilesCache === undefined) baseFilesCache = gitListFiles(root, ref) ?? null;
    return baseFilesCache;
  };
  const liveOnBase = (pattern: string): boolean => {
    const files = baseFiles();
    return files === null || matchCountIn(files, pattern) > 0;
  };

  // --- token layer ---------------------------------------------------------------------------
  for (const [field, baseList, candList] of [
    ["tokens.sources", base.tokens.sources, contract.tokens.sources],
    ["tokens.dtcg_sources", base.tokens.dtcg_sources, contract.tokens.dtcg_sources],
  ] as const) {
    for (const s of baseList) {
      if (candList.includes(s)) continue;
      if (!liveOnBase(s)) f("policy_floor_token_source_removed", "info", `${field} entry ${s} was removed; it matched no files on ${ref} either (pruned dead entry).`);
      else f("policy_floor_token_source_removed", "error", `${field} entry ${s} matches files on ${ref} but was removed. Keep it (or replace it in the same reviewed change).`);
    }
    for (const s of candList) {
      if (!baseList.includes(s)) f("policy_floor_token_source_added", "error", `New ${field} entry ${s}: token files are exempt from raw-value rules, so this widens the exempt scope.`);
    }
  }
  if (contract.tokens.css_output !== base.tokens.css_output) {
    if (contract.tokens.css_output)
      f("policy_floor_token_source_added", "error", `tokens.css_output changed from "${base.tokens.css_output}" to "${contract.tokens.css_output}" (the output file is exempt from raw-value rules).`);
    else if (base.tokens.css_output && liveOnBase(base.tokens.css_output))
      f("policy_floor_token_source_removed", "error", `tokens.css_output ${base.tokens.css_output} exists on ${ref} but was cleared (disables DTCG parity checks).`);
  }

  // --- shells ------------------------------------------------------------------------------------
  for (const shell of base.shells) {
    const cand = contract.shells.find((s) => s.id === shell.id);
    if (!cand) {
      if (!liveOnBase(shell.file)) f("policy_floor_shell_removed", "info", `Shell "${shell.id}" was removed; ${shell.file} did not exist on ${ref} either (pruned dead entry).`);
      else f("policy_floor_shell_removed", "error", `Shell "${shell.id}" (${shell.file}) exists on ${ref} but was dropped from shells.`);
      continue;
    }
    if (cand.file !== shell.file) f("policy_floor_shell_changed", "error", `Shell "${shell.id}" moved from ${shell.file} to ${cand.file} vs ${ref}; confirm the new file really owns the chrome.`);
    const lost = shell.routes.filter((r) => !cand.routes.includes(r));
    if (lost.length) f("policy_floor_shell_changed", "error", `Shell "${shell.id}" no longer owns route(s) ${lost.join(", ")} vs ${ref} (narrows shell ownership).`);
    if (shell.owns_heading && !cand.owns_heading) f("policy_floor_shell_changed", "error", `Shell "${shell.id}" stopped owning the page heading (owns_heading true → false) vs ${ref}.`);
  }

  // --- probe route coverage ----------------------------------------------------------------------
  const fsRouting = base.framework !== "html" && base.framework !== "vite";
  let baseRoutes: DiscoveredRoute[] | undefined;
  const routeLiveOnBase = (p: string): boolean => {
    if (!fsRouting) return true; // no file-system routing: every declared route is real
    const files = baseFiles();
    if (files === null) return true;
    if (baseRoutes === undefined) baseRoutes = routesFromFileList(root, files, base.framework);
    return !baseRoutes.length || matchDiscovered(baseRoutes, p) !== undefined;
  };
  for (const r of base.routes) {
    const cand = contract.routes.find((c) => c.path === r.path);
    if (!cand) {
      if (r.custom || routeLiveOnBase(r.path)) f("policy_floor_route_removed", "error", `Probed route ${r.path} (live on ${ref}) was removed from routes[]; probe would stop auditing it.`);
      else f("policy_floor_route_removed", "info", `Route ${r.path} was removed; it had no backing page on ${ref} either (pruned dead entry).`);
      continue;
    }
    const baseVps = r.viewports?.length ? r.viewports : DEFAULT_VIEWPORTS;
    const candVps = cand.viewports?.length ? cand.viewports : DEFAULT_VIEWPORTS;
    const lostVps = baseVps.filter((v) => !candVps.includes(v));
    if (lostVps.length) f("policy_floor_route_removed", "error", `Route ${r.path} is no longer probed at ${lostVps.join(", ")} vs ${ref}.`);
  }
  for (const sel of contract.probe.art_selectors) {
    if (!base.probe.art_selectors.includes(sel)) f("policy_floor_art_slot_added", "error", `New probe.art_selectors entry "${sel}" exempts matching elements from runtime audits.`);
  }
  if (contract.probe.max_focus_steps < base.probe.max_focus_steps)
    f("policy_floor_budget_loosened", "error", `probe.max_focus_steps lowered from ${base.probe.max_focus_steps} to ${contract.probe.max_focus_steps} vs ${ref}.`);

  const was = base.probe.sharpness;
  const now = contract.probe.sharpness;
  const softer = (what: string) => f("policy_floor_budget_loosened", "error", `probe.sharpness ${what} vs ${ref}, so blurry pictures can pass.`);
  if (was.enabled && !now.enabled) softer("was switched off");
  else if (was.enabled) {
    if (now.max_stretch > was.max_stretch) softer(`max_stretch rose from ${was.max_stretch} to ${now.max_stretch}`);
    if (now.max_density < was.max_density) softer(`max_density fell from ${was.max_density} to ${now.max_density}`);
    if (now.min_size > was.min_size) softer(`min_size rose from ${was.min_size} to ${now.min_size}`);
    const lost = was.screens.filter((s) => !now.screens.some((n) => n.width === s.width && n.height === s.height && n.density === s.density && n.zoom === s.zoom));
    if (lost.length) softer(`no longer measures ${lost.map((s) => s.label).join(", ")}`);
    for (const z of was.zoom) {
      const factor = now.zoom.find((n) => n.selector === z.selector)?.factor ?? 1;
      if (factor < z.factor) softer(`zoom for "${z.selector}" fell from ${z.factor} to ${factor}`);
    }
    for (const s of now.ignore) if (!was.ignore.includes(s)) softer(`now ignores "${s}"`);
  }

  // --- scope expansion ---------------------------------------------------------------------------
  for (const slot of contract.art_slots) {
    if (!base.art_slots.includes(slot)) f("policy_floor_art_slot_added", "error", `New art slot "${slot}" (raw visuals allowed there) widens the exempt scope. Reviewers: confirm it is bespoke art.`);
  }
  for (const g of contract.ignore) {
    if (!base.ignore.includes(g)) f("policy_floor_ignore_added", "error", `New ignore glob "${g}" removes files from UI checks.`);
  }
  if (contract.framework !== base.framework)
    f("policy_floor_framework_changed", "error", `framework changed from ${base.framework} to ${contract.framework} vs ${ref} (changes which checks run).`);
  if (contract.design_md !== base.design_md && liveOnBase(base.design_md))
    f("policy_floor_design_md_changed", "error", `design_md moved from ${base.design_md} to ${contract.design_md} vs ${ref}; DESIGN.md linting would stop covering ${base.design_md}.`);

  // --- budgets & switches ------------------------------------------------------------------------
  for (const [k, baseVal] of Object.entries(base.budgets) as Array<[keyof Budgets, number]>) {
    const cand = contract.budgets[k];
    if (budgetLoosened(k, baseVal, cand))
      f("policy_floor_budget_loosened", "error", `budgets.${k} loosened from ${fmt(effectiveBudget(k, baseVal))} to ${fmt(effectiveBudget(k, cand))} vs ${ref}.`);
  }
  if (base.forbid_gradients && !contract.forbid_gradients) f("policy_floor_gradients_allowed", "error", `forbid_gradients was true on ${ref} and is now off.`);
  for (const p of base.css.strict_properties) {
    if (!contract.css.strict_properties.includes(p)) f("policy_floor_strict_property_removed", "error", `css.strict_properties entry ${p} was removed vs ${ref}.`);
  }

  // --- rules: compare EFFECTIVE severities (default + override) ----------------------------------
  const allCodes = [...new Set([...Object.keys(base.rules), ...Object.keys(contract.rules)])].sort();
  for (const code of allCodes) {
    const b = effectiveSeverity(code, base.rules, "base");
    const c = effectiveSeverity(code, contract.rules, "candidate");
    if (STRICTNESS[c] >= STRICTNESS[b]) continue;
    const how =
      contract.rules[code] === undefined
        ? `override removed (${base.rules[code]} → default ${defaultSeverity(code) ?? "unknown"})`
        : base.rules[code] === undefined
          ? `newly set to ${c} (default ${defaultSeverity(code) ?? "unknown"})`
          : `${b} → ${c}`;
    f("policy_floor_rule_relaxed", "error", `rules.${code} effectively relaxed from ${b} to ${c} vs ${ref}: ${how}.`);
  }

  // --- baseline floor: the base allowances are the ratchet cap ------------------------------------
  const baseBaseline = gitReadFile(root, ref, base.baseline);
  let baseEntries: BaselineEntry[] = [];
  if (baseBaseline.kind === "error") {
    f("policy_floor_base_invalid", "error", `Base baseline ${base.baseline} on ${ref} could not be read (${baseBaseline.message}); treating the base allowance as empty.`, base.baseline);
  } else if (baseBaseline.kind === "found") {
    try {
      baseEntries = parseBaseline(baseBaseline.text, `${ref}:${base.baseline}`).entries;
    } catch (err) {
      f("policy_floor_base_invalid", "error", `Base baseline on ${ref} is invalid (${(err as Error).message}); treating the base allowance as empty.`, base.baseline);
    }
  }
  const candidate = opts.candidateBaseline ?? [];
  for (const e of expansions(baseEntries, candidate)) {
    findings.push({
      code: "policy_floor_baseline_expanded",
      severity: sev("error"),
      message: `Baseline allowance for ${e.code} grew from ${e.baseCount} to ${e.count} vs ${ref}. Fix the new findings instead of baselining them.${suffix}`,
      path: e.path,
    });
  }
  return { findings, allowance: opts.allowOverride ? candidate : intersectAllowances(baseEntries, candidate) };
}
