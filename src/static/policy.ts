import { expansions, intersectAllowances, parseBaseline, type BaselineEntry } from "../core/baseline.js";
import { parseContract, type Contract } from "../core/contract.js";
import { gitRefExists, gitShow } from "../core/git.js";
import type { Finding, RuleSetting } from "../core/types.js";

export interface FloorResult {
  findings: Finding[];
  /** Effective ratchet cap (base ∩ candidate) when a base baseline floor applies. */
  allowance?: BaselineEntry[];
}

const STRICTNESS: Record<RuleSetting, number> = { error: 3, warning: 2, info: 1, off: 0 };

/**
 * CI base-branch policy floor. Compares the candidate contract/baseline with
 * the versions on `ref` and rejects silent weakening: deleted token sources or
 * shells, loosened budgets/rules, and any baseline allowance growth. Adding art
 * slots is legitimate (new features) and is surfaced as `info` for reviewers.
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
  const suffix = opts.allowOverride ? " (allowed by --allow-floor-override; make sure this was reviewed)" : "";

  if (!gitRefExists(root, ref)) {
    findings.push({
      code: "policy_floor_ref_missing",
      severity: "error",
      message: `Base ref "${ref}" is not available. Fetch it (e.g. git fetch origin ${ref}) so the policy floor can be enforced.`,
    });
    return { findings };
  }
  const baseText = gitShow(root, ref, contractPath);
  if (baseText === undefined) {
    findings.push({ code: "policy_floor_no_base_contract", severity: "info", message: `No ${contractPath} on ${ref}; policy floor starts with this change.`, path: contractPath });
    return { findings };
  }
  let base: Contract;
  try {
    base = parseContract(baseText, `${ref}:${contractPath}`);
  } catch (err) {
    findings.push({ code: "policy_floor_base_invalid", severity: "warning", message: `Base contract on ${ref} is invalid, floor skipped: ${(err as Error).message}`, path: contractPath });
    return { findings };
  }

  const f = (code: string, severity: "error" | "warning" | "info", message: string, path = contractPath) =>
    findings.push({ code, severity: severity === "info" ? "info" : sev(severity), message: severity === "info" ? message : message + suffix, path });

  for (const s of base.tokens.sources) {
    if (!contract.tokens.sources.includes(s)) f("policy_floor_token_source_removed", "error", `tokens.sources entry ${s} exists on ${ref} but was removed. Keep it (or replace it in the same reviewed change).`);
  }
  for (const s of base.tokens.dtcg_sources) {
    if (!contract.tokens.dtcg_sources.includes(s)) f("policy_floor_token_source_removed", "error", `tokens.dtcg_sources entry ${s} exists on ${ref} but was removed.`);
  }
  for (const shell of base.shells) {
    if (!contract.shells.some((s) => s.id === shell.id)) f("policy_floor_shell_removed", "error", `Shell "${shell.id}" (${shell.file}) exists on ${ref} but was dropped from shells.`);
  }
  for (const slot of contract.art_slots) {
    if (!base.art_slots.includes(slot)) f("policy_floor_art_slot_added", "info", `New art slot "${slot}" (raw visuals allowed there). Reviewers: confirm it is bespoke art.`);
  }
  for (const g of contract.ignore) {
    if (!base.ignore.includes(g)) f("policy_floor_ignore_added", "warning", `New ignore glob "${g}" removes files from UI checks.`);
  }
  for (const [k, baseVal] of Object.entries(base.budgets) as Array<[keyof Contract["budgets"], number]>) {
    const cand = contract.budgets[k];
    const loosened = k.startsWith("max_") ? cand > baseVal : cand < baseVal;
    if (loosened) f("policy_floor_budget_loosened", "error", `budgets.${k} loosened from ${baseVal} to ${cand} vs ${ref}.`);
  }
  if (base.forbid_gradients && !contract.forbid_gradients) f("policy_floor_gradients_allowed", "error", `forbid_gradients was true on ${ref} and is now off.`);
  for (const p of base.css.strict_properties) {
    if (!contract.css.strict_properties.includes(p)) f("policy_floor_strict_property_removed", "error", `css.strict_properties entry ${p} was removed vs ${ref}.`);
  }
  const allCodes = new Set([...Object.keys(base.rules), ...Object.keys(contract.rules)]);
  for (const code of allCodes) {
    const b = base.rules[code];
    const c = contract.rules[code];
    if (b !== undefined && (c === undefined ? false : STRICTNESS[c] < STRICTNESS[b])) f("policy_floor_rule_relaxed", "error", `rules.${code} relaxed from ${b} to ${c} vs ${ref}.`);
    if (b === undefined && c !== undefined && c !== "error") f("policy_floor_rule_relaxed", "warning", `rules.${code} newly set to ${c}; confirm this downgrade is intended.`);
  }

  // Baseline floor: the base allowances are the ratchet cap.
  const baseBaselineText = gitShow(root, ref, base.baseline);
  let baseEntries: BaselineEntry[] = [];
  if (baseBaselineText !== undefined) {
    try {
      baseEntries = parseBaseline(baseBaselineText, `${ref}:${base.baseline}`).entries;
    } catch (err) {
      f("policy_floor_base_invalid", "warning", `Base baseline on ${ref} is invalid: ${(err as Error).message}`, base.baseline);
    }
  }
  const candidate = opts.candidateBaseline ?? [];
  for (const e of expansions(baseEntries, candidate)) {
    findings.push({
      code: "policy_floor_baseline_expanded",
      severity: sev("error"),
      message: `Baseline allowance for ${e.code} grew from ${e.baseCount} to ${e.count} vs ${ref}. Fix the new findings instead of baselining them${suffix}.`,
      path: e.path,
    });
  }
  return { findings, allowance: opts.allowOverride ? candidate : intersectAllowances(baseEntries, candidate) };
}
