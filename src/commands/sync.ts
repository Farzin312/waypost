import fs from "node:fs";
import path from "node:path";
import YAML, { isMap, isPair, isScalar, isSeq, Pair, Scalar, type Document, type YAMLMap, type YAMLSeq } from "yaml";
import {
  BaselineError,
  liveEntries,
  readBaseline,
  updatedEntries,
  writeBaseline,
  type BaselineEntry,
} from "../core/baseline.js";
import { ContractError, DEFAULT_CONTRACT_PATH, loadContract, parseContract, todayUtc, type Contract } from "../core/contract.js";
import { contractDrift, type DriftItem } from "../core/drift.js";
import type { DiscoveredRoute } from "../core/routes.js";
import { routeMatches } from "../static/tsx.js";
import { collectStaticScan } from "./static.js";

export interface SyncOptions {
  dir?: string;
  contract?: string;
  check?: boolean;
  apply?: boolean;
  format?: string;
}

export interface SyncReport {
  schema_version: "1";
  mode: "preview" | "check" | "apply";
  framework: string;
  today: string;
  discovered: DiscoveredRoute[];
  drift: DriftItem[];
  applied: string[];
  ok: boolean;
  error?: string;
}

/* ------------------------------------------------------------------ baseline drift */

export interface BaselineDrift {
  item?: DriftItem;
  /** Tightened entries (empty → graduate: remove the file). */
  next?: BaselineEntry[];
}

/** Run the static scan and compare live debt with the committed baseline. */
export async function baselineDrift(root: string, contract: Contract): Promise<BaselineDrift> {
  let existing: BaselineEntry[] | undefined;
  try {
    existing = readBaseline(root, contract.baseline)?.entries;
  } catch (err) {
    if (err instanceof BaselineError) return {};
    throw err;
  }
  if (!existing) return {};
  const scan = await collectStaticScan(root, contract);
  const live = [...liveEntries(scan.findings).values()].map((g) => g.entry);
  // Files that failed to parse keep their baseline entries: a parse error is never "fixed debt".
  const next = updatedEntries(existing, live, false, scan.unparsed);
  const sum = (xs: BaselineEntry[]) => xs.reduce((n, e) => n + e.count, 0);
  const before = sum(existing);
  const after = sum(next);
  if (after === 0) {
    return {
      next,
      item: {
        kind: "baseline_graduate",
        field: "baseline",
        target: contract.baseline,
        message: before
          ? `All ${before} baselined finding(s) are fixed: ${contract.baseline} can graduate (be removed).`
          : `${contract.baseline} is empty and can be removed.`,
        actionable: true,
        fixable: true,
      },
    };
  }
  if (after < before || next.length < existing.length) {
    return {
      next,
      item: {
        kind: "baseline_shrink",
        field: "baseline",
        target: contract.baseline,
        message: `Baseline allows ${before} finding(s) across ${existing.length} entr${existing.length === 1 ? "y" : "ies"}; only ${after} remain across ${next.length}. Tighten it to lock in the improvement.`,
        actionable: true,
        fixable: true,
      },
    };
  }
  return {};
}

/* ------------------------------------------------------------------ YAML editing */

function keyOf(p: unknown): string | undefined {
  if (!isPair(p)) return undefined;
  const k = p.key;
  if (isScalar(k)) return String(k.value);
  return typeof k === "string" ? k : undefined;
}

function findPair(map: YAMLMap, key: string): Pair | undefined {
  return map.items.find((p) => keyOf(p) === key) as Pair | undefined;
}

function scalarValue(node: unknown): unknown {
  return isScalar(node) ? node.value : node;
}

/** The pattern of an art slot node (string scalar or `{ pattern }` map). */
function artPattern(node: unknown): string | undefined {
  if (isScalar(node)) return typeof node.value === "string" ? node.value : undefined;
  if (isMap(node)) {
    const v = scalarValue(findPair(node, "pattern")?.value);
    return typeof v === "string" ? v : undefined;
  }
  return undefined;
}

function routePath(node: unknown): string | undefined {
  if (isScalar(node)) return typeof node.value === "string" ? node.value : undefined;
  if (isMap(node)) {
    const v = scalarValue(findPair(node, "path")?.value);
    return typeof v === "string" ? v : undefined;
  }
  return undefined;
}

/** Remove seq items matching `drop`, keeping every other item (and its comments) intact. */
function pruneSeq(seq: YAMLSeq, drop: (node: unknown) => boolean): number {
  const before = seq.items.length;
  seq.items = seq.items.filter((n) => !drop(n));
  return before - seq.items.length;
}

/** Most specific shell whose `routes` globs cover `route` (longest pattern wins). */
function shellFor(contract: Contract, route: string, removedShells: Set<string>): string | undefined {
  let best: { id: string; len: number } | undefined;
  for (const s of contract.shells) {
    if (removedShells.has(s.id)) continue;
    for (const p of s.routes) {
      if (routeMatches(p, route) && (!best || p.length > best.len)) best = { id: s.id, len: p.length };
    }
  }
  return best?.id;
}

/**
 * Apply fixable drift to the contract document, preserving comments, ordering and every
 * user customisation (tokens, shells, budgets, rules, ignore, probe, crutches…).
 */
export function applyContractDrift(text: string, contract: Contract, items: DriftItem[]): { text: string; applied: string[] } {
  const doc: Document = YAML.parseDocument(text);
  if (doc.errors.length) throw new ContractError(`invalid YAML: ${doc.errors[0]!.message.split("\n")[0]}`);
  const root = doc.contents;
  if (!isMap(root)) throw new ContractError("expected a YAML mapping at the top level");
  const applied: string[] = [];

  // Shells pointing at deleted files.
  const deadShells = new Set(items.filter((i) => i.kind === "stale_shell_file").map((i) => i.target!));
  const shellsPair = findPair(root, "shells");
  if (deadShells.size && shellsPair && isSeq(shellsPair.value)) {
    pruneSeq(shellsPair.value, (n) => isMap(n) && deadShells.has(String(scalarValue(findPair(n, "id")?.value))));
    for (const id of deadShells) applied.push(`removed shell "${id}" (file no longer exists)`);
  }

  // Token entries / art slots matching nothing.
  const tokensPair = findPair(root, "tokens");
  for (const item of items.filter((i) => i.kind === "stale_token_source")) {
    if (!tokensPair || !isMap(tokensPair.value)) break;
    const key = item.field!.replace(/^tokens\./, "");
    const pair = findPair(tokensPair.value, key);
    if (!pair) continue;
    if (key === "css_output") {
      pair.value = new Scalar("");
      (pair.value as Scalar).type = Scalar.QUOTE_DOUBLE;
      applied.push(`cleared tokens.css_output "${item.target}" (no such file)`);
    } else if (isSeq(pair.value)) {
      if (pruneSeq(pair.value, (n) => scalarValue(n) === item.target)) applied.push(`removed ${item.field} "${item.target}" (matches no files)`);
    }
  }
  const emptyArt = new Set(items.filter((i) => i.kind === "empty_art_slot").map((i) => i.target!));
  const artPair = findPair(root, "art_slots");
  if (emptyArt.size && artPair && isSeq(artPair.value)) {
    pruneSeq(artPair.value, (n) => {
      const p = artPattern(n);
      return p !== undefined && emptyArt.has(p);
    });
    for (const p of emptyArt) applied.push(`removed art slot "${p}" (matches no files)`);
  }

  // Routes: prune stale, drop references to removed shells, then register new ones.
  const staleRoutes = new Set(items.filter((i) => i.kind === "stale_route").map((i) => i.target!));
  const newRoutes = items.filter((i) => i.kind === "unregistered_route").map((i) => i.target!);
  let routesPair = findPair(root, "routes");
  if (routesPair && isSeq(routesPair.value)) {
    const seq = routesPair.value;
    pruneSeq(seq, (n) => {
      const p = routePath(n);
      return p !== undefined && staleRoutes.has(p);
    });
    for (const p of staleRoutes) applied.push(`removed stale route ${p} (no backing page)`);
    if (deadShells.size) {
      for (const n of seq.items) {
        if (!isMap(n)) continue;
        const s = findPair(n, "shell");
        if (s && deadShells.has(String(scalarValue(s.value)))) n.items.splice(n.items.indexOf(s), 1);
      }
    }
  }
  if (newRoutes.length) {
    if (!routesPair || !isSeq(routesPair.value)) {
      const seq = doc.createNode([]) as YAMLSeq;
      if (routesPair) routesPair.value = seq;
      else {
        root.add(new Pair(new Scalar("routes"), seq));
        routesPair = findPair(root, "routes");
      }
    }
    const seq = routesPair!.value as YAMLSeq;
    const stringStyle = seq.items.length > 0 && seq.items.every((n) => isScalar(n));
    seq.flow = false;
    for (const route of newRoutes) {
      const shell = stringStyle ? undefined : shellFor(contract, route, deadShells);
      seq.items.push(stringStyle ? doc.createNode(route) : doc.createNode(shell ? { path: route, shell } : { path: route }));
      applied.push(`registered route ${route}${shell ? ` (shell ${shell})` : ""}`);
    }
  }

  const out = applied.length ? doc.toString({ lineWidth: 0, flowCollectionPadding: false }) : text;
  return { text: out, applied };
}

/** Write via temp file + rename so a crash never leaves a half-written contract. */
function atomicWrite(abs: string, text: string, validate?: (t: string) => void): void {
  const tmp = `${abs}.waypost-ui-${process.pid}.tmp`;
  fs.writeFileSync(tmp, text);
  try {
    validate?.(fs.readFileSync(tmp, "utf8"));
    fs.renameSync(tmp, abs);
  } catch (err) {
    fs.rmSync(tmp, { force: true });
    throw err;
  }
}

/* ------------------------------------------------------------------ command */

const ACTIONABLE_LABEL: Record<DriftItem["kind"], string> = {
  unregistered_route: "unregistered route",
  stale_route: "stale route",
  stale_token_source: "stale token source",
  stale_shell_file: "stale shell file",
  empty_art_slot: "empty art slot",
  expired_ui_crutch: "expired UI crutch",
  baseline_shrink: "baseline shrink",
  baseline_graduate: "baseline graduate",
};

function formatText(r: SyncReport, contractPath: string): string {
  const lines: string[] = [];
  const statics = r.discovered.filter((d) => !d.dynamic);
  const dyn = r.discovered.filter((d) => d.dynamic);
  lines.push(`waypost-ui sync (${r.mode}) · framework ${r.framework} · today ${r.today}`);
  lines.push(`discovered ${statics.length} static + ${dyn.length} dynamic route(s)${dyn.length ? ` (dynamic: ${dyn.map((d) => d.route).slice(0, 6).join(", ")}${dyn.length > 6 ? ", …" : ""})` : ""}`);
  if (!r.drift.length) lines.push(`\n✔ ${contractPath} and the baseline are in sync.`);
  for (const d of r.drift) {
    const tag = d.fixable ? (r.mode === "apply" ? "FIXED" : "FIX  ") : "TODO ";
    lines.push(`${tag} ${d.kind}${d.target ? `  ${d.target}` : ""}\n      ${d.message}`);
  }
  if (r.applied.length) {
    lines.push("");
    for (const a of r.applied) lines.push(`✔ ${a}`);
  }
  if (r.error) lines.push(`\nerror: ${r.error}`);
  const counts = new Map<string, number>();
  for (const d of r.drift) counts.set(ACTIONABLE_LABEL[d.kind], (counts.get(ACTIONABLE_LABEL[d.kind]) ?? 0) + 1);
  const summary = [...counts].map(([k, n]) => `${n} ${k}${n === 1 ? "" : "s"}`).join(", ") || "no drift";
  const verb = r.mode === "apply" && r.applied.length ? `applied ${r.applied.length} change(s); drift found: ` : "";
  lines.push(`\nwaypost-ui sync: ${r.ok ? "OK" : "DRIFT"} — ${verb}${summary}`);
  if (r.mode === "preview" && r.drift.some((d) => d.fixable)) lines.push("Re-run with --apply to update the contract/baseline, or --check to gate CI.");
  return lines.join("\n");
}

export async function runSync(opts: SyncOptions): Promise<number> {
  const root = path.resolve(opts.dir ?? ".");
  const contractPath = opts.contract ?? DEFAULT_CONTRACT_PATH;
  const mode: SyncReport["mode"] = opts.apply ? "apply" : opts.check ? "check" : "preview";
  const today = todayUtc();
  const print = (r: SyncReport) =>
    process.stdout.write((opts.format === "json" ? JSON.stringify(r, null, 2) : formatText(r, contractPath)) + "\n");

  let contract: Contract;
  try {
    contract = loadContract(root, contractPath);
  } catch (err) {
    if (!(err instanceof ContractError)) throw err;
    print({ schema_version: "1", mode, framework: "unknown", today, discovered: [], drift: [], applied: [], ok: false, error: err.message });
    return 2;
  }

  const { discovered, items } = contractDrift(root, contract, today);
  const base = await baselineDrift(root, contract);
  if (base.item) items.push(base.item);

  const report: SyncReport = { schema_version: "1", mode, framework: contract.framework, today, discovered, drift: items, applied: [], ok: true };

  if (mode === "apply") {
    const abs = path.resolve(root, contractPath);
    try {
      const fixable = items.filter((i) => i.fixable && !i.kind.startsWith("baseline_"));
      if (fixable.length) {
        const { text, applied } = applyContractDrift(fs.readFileSync(abs, "utf8"), contract, fixable);
        if (applied.length) {
          atomicWrite(abs, text, (t) => parseContract(t, contractPath));
          report.applied.push(...applied.map((a) => `${contractPath}: ${a}`));
        }
      }
      if (base.item && base.next) {
        if (base.next.length === 0) {
          fs.rmSync(path.resolve(root, contract.baseline), { force: true });
          report.applied.push(`graduated baseline: removed ${contract.baseline}`);
        } else {
          writeBaseline(root, contract.baseline, base.next);
          report.applied.push(`tightened ${contract.baseline} (${base.next.length} entr${base.next.length === 1 ? "y" : "ies"})`);
        }
      }
    } catch (err) {
      report.ok = false;
      report.error = `refusing to write: ${(err as Error).message}`;
      print(report);
      return 2;
    }
    // Post-check: re-derive drift from what is now on disk. Anything still fixable means the write
    // did not converge (or the contract changed underneath us) — never report success in that case.
    if (report.applied.length) {
      try {
        const reloaded = loadContract(root, contractPath);
        const again = contractDrift(root, reloaded, today).items.filter((i) => i.fixable);
        const baseAgain = await baselineDrift(root, reloaded);
        if (baseAgain.item) again.push(baseAgain.item);
        if (again.length) {
          report.ok = false;
          report.error = `post-check failed: ${again.length} fixable drift item(s) remain after --apply (${again
            .slice(0, 5)
            .map((i) => `${i.kind}${i.target ? ` ${i.target}` : ""}`)
            .join(", ")})`;
          print(report);
          return 2;
        }
      } catch (err) {
        report.ok = false;
        report.error = `post-check failed: ${(err as Error).message}`;
        print(report);
        return 2;
      }
    }
    // Remaining actionable drift after apply = items --apply cannot fix (expired crutches, custom routes need a human).
    report.ok = !items.some((i) => i.actionable && !i.fixable);
    print(report);
    return report.ok ? 0 : 1;
  }

  report.ok = !items.some((i) => i.actionable);
  print(report);
  if (mode === "check") return report.ok ? 0 : 1;
  return 0;
}
