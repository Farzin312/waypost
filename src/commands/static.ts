import path from "node:path";
import {
  applyRatchet,
  BaselineError,
  liveEntries,
  readBaseline,
  updatedEntries,
  writeBaseline,
  type BaselineEntry,
} from "../core/baseline.js";
import { ContractError, DEFAULT_CONTRACT_PATH, loadContract, type Contract } from "../core/contract.js";
import { buildScope } from "../core/files.js";
import { applyRuleOverrides, emit } from "../core/report.js";
import type { Finding } from "../core/types.js";
import { checkCss } from "../static/css.js";
import { checkDesignMd } from "../static/designmd.js";
import { checkDtcg } from "../static/dtcg.js";
import { checkPolicyFloor } from "../static/policy.js";
import { checkScripts } from "../static/tsx.js";

export interface StaticOptions {
  dir?: string;
  contract?: string;
  baseRef?: string;
  updateBaseline?: boolean;
  acceptNew?: boolean;
  allowFloorOverride?: boolean;
  report?: string;
  format?: string;
}

/** Collect raw (pre-baseline) findings for a contract. Exported for programmatic use. */
export async function collectStaticFindings(root: string, contract: Contract): Promise<Finding[]> {
  const scope = buildScope(root, contract);
  const findings: Finding[] = [];
  findings.push(...(await checkCss(root, scope, contract)));
  findings.push(...checkScripts(root, scope, contract));
  findings.push(...checkDesignMd(root, contract.design_md));
  findings.push(...(await checkDtcg(root, contract)));
  return applyRuleOverrides(findings, contract.rules);
}

export async function runStatic(opts: StaticOptions): Promise<number> {
  const root = path.resolve(opts.dir ?? ".");
  const contractPath = opts.contract ?? DEFAULT_CONTRACT_PATH;
  const out = { format: opts.format, report: opts.report, root, title: "waypost-ui static" };

  let contract: Contract;
  try {
    contract = loadContract(root, contractPath);
  } catch (err) {
    if (!(err instanceof ContractError)) throw err;
    const missing = /not found/.test(err.message);
    emit([{ code: missing ? "contract_missing" : "contract_invalid", severity: "error", message: err.message, path: contractPath }], out);
    return 2;
  }

  const raw = await collectStaticFindings(root, contract);
  const findings: Finding[] = [];
  const log = (msg: string) => process.stderr.write(msg + "\n");

  let candidate: BaselineEntry[] | undefined;
  try {
    candidate = readBaseline(root, contract.baseline)?.entries;
  } catch (err) {
    if (!(err instanceof BaselineError)) throw err;
    findings.push({ code: "baseline_invalid", severity: "error", message: err.message, path: contract.baseline });
  }

  if (opts.updateBaseline) {
    const live = [...liveEntries(raw).values()].map((g) => g.entry);
    const next = updatedEntries(candidate, live, Boolean(opts.acceptNew));
    writeBaseline(root, contract.baseline, next);
    log(
      `${candidate ? (opts.acceptNew ? "rewrote" : "shrank") : "wrote"} baseline ${contract.baseline} (${next.length} entr${next.length === 1 ? "y" : "ies"})`,
    );
    candidate = next;
  }

  let allowance = candidate;
  const baseRef = opts.baseRef || process.env.WAYPOST_BASE_REF;
  if (baseRef) {
    const floor = checkPolicyFloor({
      root,
      ref: baseRef,
      contractPath,
      contract,
      candidateBaseline: candidate,
      allowOverride: Boolean(opts.allowFloorOverride),
    });
    findings.push(...floor.findings);
    if (floor.allowance) allowance = floor.allowance;
  }

  const ratchet = applyRatchet(raw, allowance);
  findings.push(...ratchet.findings);
  if (ratchet.suppressed > 0) {
    findings.push({
      code: "baseline_suppressed",
      severity: "info",
      message: `${ratchet.suppressed} existing finding(s) are allowed by the baseline ratchet.`,
      path: contract.baseline,
    });
  }
  if (ratchet.shrinkable.length && !opts.updateBaseline) {
    const total = ratchet.shrinkable.length;
    findings.push({
      code: "baseline_shrinkable",
      severity: "warning",
      message: `${total} baseline entr${total === 1 ? "y has" : "ies have"} fewer live findings than allowed. Run \`waypost-ui static --update-baseline\` to lock in the improvement.`,
      path: contract.baseline,
    });
  }
  const code = emit(findings, out);
  return code;
}
