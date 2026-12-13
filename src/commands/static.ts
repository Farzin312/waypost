import path from "node:path";
import {
  applyRatchet,
  BaselineError,
  liveEntries,
  readBaseline,
  unparsedPaths,
  updatedEntries,
  writeBaseline,
  type BaselineEntry,
} from "../core/baseline.js";
import { ContractError, DEFAULT_CONTRACT_PATH, loadContract, todayUtc, type Contract } from "../core/contract.js";
import { contractDrift } from "../core/drift.js";
import { buildScope } from "../core/files.js";
import { applyRuleOverrides, emit } from "../core/report.js";
import type { Finding } from "../core/types.js";
import { checkCss } from "../static/css.js";
import { checkDesignMd } from "../static/designmd.js";
import { checkDtcg } from "../static/dtcg.js";
import { checkHtml, unsupportedFiles } from "../static/html.js";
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
  /** Escalate the gentle sync advisories (`ui_unregistered_routes`, `ui_baseline_shrink`) from info to warning. */
  strictSync?: boolean;
}

/**
 * Non-blocking growth advisories surfaced in every `static` report so Waypost receipts show
 * UI drift to agents: unregistered routes, expired crutches, and a shrinkable baseline.
 * Never `error` by default — valid changes must not fail because the contract lags behind.
 */
export function syncAdvisories(
  root: string,
  contract: Contract,
  contractPath: string,
  opts: { strictSync?: boolean; candidate?: BaselineEntry[]; live?: BaselineEntry[]; preserve?: ReadonlySet<string> },
): Finding[] {
  const gentle = opts.strictSync ? "warning" : "info";
  const out: Finding[] = [];
  let drift;
  try {
    drift = contractDrift(root, contract, todayUtc());
  } catch (err) {
    return [{ code: "ui_sync_failed", severity: "info", message: `Could not compute contract drift: ${(err as Error).message}`, path: contractPath }];
  }
  const unregistered = drift.items.filter((i) => i.kind === "unregistered_route");
  if (unregistered.length) {
    const list = unregistered.map((i) => i.target!);
    out.push({
      code: "ui_unregistered_routes",
      severity: gentle,
      message: `${list.length} page route(s) are not registered in routes[] (never probed): ${list.slice(0, 8).join(", ")}${list.length > 8 ? `, +${list.length - 8} more` : ""}. Run \`waypost-ui sync --apply\` to register them.`,
      path: contractPath,
    });
  }
  for (const c of drift.items.filter((i) => i.kind === "expired_ui_crutch")) {
    out.push({ code: "ui_crutch_expired", severity: "warning", message: c.message, path: contractPath });
  }
  if (opts.candidate && opts.live) {
    const next = updatedEntries(opts.candidate, opts.live, false, opts.preserve);
    const sum = (xs: BaselineEntry[]) => xs.reduce((n, e) => n + e.count, 0);
    const before = sum(opts.candidate);
    const after = sum(next);
    if (opts.candidate.length && after === 0) {
      out.push({
        code: "ui_baseline_shrink",
        severity: gentle,
        message: `All ${before} baselined finding(s) are fixed — the baseline can graduate. Run \`waypost-ui sync --apply\` to remove ${contract.baseline}.`,
        path: contract.baseline,
      });
    } else if (after < before) {
      out.push({
        code: "ui_baseline_shrink",
        severity: gentle,
        message: `Baseline allows ${before} finding(s) but only ${after} remain (${before - after} fixed). Run \`waypost-ui sync --apply\` (or \`static --update-baseline\`) to lock in the improvement.`,
        path: contract.baseline,
      });
    }
  }
  return applyRuleOverrides(out, contract.rules);
}

export interface StaticScan {
  /** Pre-baseline findings with contract `rules` overrides applied. */
  findings: Finding[];
  /** Files that failed to read/parse (judged BEFORE rule overrides, so `css_parse_error: off` cannot hide them). */
  unparsed: Set<string>;
}

/** Run every static check once. */
export async function collectStaticScan(root: string, contract: Contract): Promise<StaticScan> {
  const scope = buildScope(root, contract);
  const findings: Finding[] = [];
  findings.push(...(await checkCss(root, scope, contract)));
  findings.push(...(await checkHtml(root, scope, contract)));
  findings.push(...checkScripts(root, scope, contract));
  findings.push(...unsupportedFiles(scope));
  findings.push(...checkDesignMd(root, contract.design_md));
  findings.push(...(await checkDtcg(root, contract)));
  return { findings: applyRuleOverrides(findings, contract.rules), unparsed: unparsedPaths(findings) };
}

/** Collect raw (pre-baseline) findings for a contract. Exported for programmatic use. */
export async function collectStaticFindings(root: string, contract: Contract): Promise<Finding[]> {
  return (await collectStaticScan(root, contract)).findings;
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

  const scan = await collectStaticScan(root, contract);
  const raw = scan.findings;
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
    const next = updatedEntries(candidate, live, Boolean(opts.acceptNew), scan.unparsed);
    writeBaseline(root, contract.baseline, next);
    log(
      `${candidate ? (opts.acceptNew ? "rewrote" : "shrank") : "wrote"} baseline ${contract.baseline} (${next.length} entr${next.length === 1 ? "y" : "ies"})`,
    );
    candidate = next;
  }

  let allowance = candidate;
  // Waypost CI exports the merge-base commit as WAYPOST_BASE_SHA; WAYPOST_BASE_REF is the legacy/manual spelling.
  const baseRef = opts.baseRef || process.env.WAYPOST_BASE_SHA || process.env.WAYPOST_BASE_REF;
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
  findings.push(
    ...syncAdvisories(root, contract, contractPath, {
      strictSync: opts.strictSync,
      // After --update-baseline the file already reflects live counts.
      candidate: opts.updateBaseline ? undefined : candidate,
      live: ratchet.live,
      preserve: scan.unparsed,
    }),
  );
  const code = emit(findings, out);
  return code;
}
