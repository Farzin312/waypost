import crypto from "node:crypto";
import fs from "node:fs";
import path from "node:path";
import type { Finding } from "./types.js";

export interface BaselineEntry {
  code: string;
  path: string;
  fingerprint: string;
  count: number;
}

export interface Baseline {
  schema_version: "1";
  entries: BaselineEntry[];
}

export class BaselineError extends Error {}

/** Stable fingerprint: code + path + semantic key (never a line number). */
export function fingerprint(code: string, file: string, key: string): string {
  // Cross-OS determinism: hash a repo-relative POSIX path and LF-normalised key.
  const rel = normPath(file);
  return crypto.createHash("sha256").update(`${code}\u0000${rel}\u0000${key.replace(/\r\n?/g, "\n")}`).digest("hex").slice(0, 16);
}

/** Repo-relative POSIX path (`src/a.css`), regardless of the OS that produced it. */
export function normPath(p: string): string {
  return p.replace(/\\/g, "/").replace(/^(\.\/)+/, "").replace(/\/{2,}/g, "/");
}

export function entryKey(e: { code: string; path?: string; fingerprint?: string }): string {
  return `${e.code}\u0000${e.path ?? ""}\u0000${e.fingerprint ?? ""}`;
}

/** Byte-wise (locale-independent) ordering so macOS and Linux CI write identical baselines. */
const cmp = (a: string, b: string) => (a < b ? -1 : a > b ? 1 : 0);

export function sortEntries(entries: BaselineEntry[]): BaselineEntry[] {
  return [...entries].sort((a, b) => cmp(a.path, b.path) || cmp(a.code, b.code) || cmp(a.fingerprint, b.fingerprint));
}

export function parseBaseline(text: string, source: string): Baseline {
  let raw: unknown;
  try {
    raw = JSON.parse(text);
  } catch (err) {
    throw new BaselineError(`${source}: invalid JSON: ${(err as Error).message}`);
  }
  const r = raw as Partial<Baseline>;
  if (!r || r.schema_version !== "1" || !Array.isArray(r.entries)) {
    throw new BaselineError(`${source}: expected { "schema_version": "1", "entries": [...] }`);
  }
  for (const e of r.entries) {
    if (
      !e ||
      typeof e.code !== "string" ||
      typeof e.path !== "string" ||
      typeof e.fingerprint !== "string" ||
      !Number.isInteger(e.count) ||
      e.count < 1
    ) {
      throw new BaselineError(`${source}: every entry needs code, path, fingerprint and a positive integer count`);
    }
  }
  return { schema_version: "1", entries: r.entries.map((e) => ({ ...e, path: normPath(e.path) })) };
}

export function readBaseline(root: string, rel: string): Baseline | undefined {
  const abs = path.resolve(root, rel);
  if (!fs.existsSync(abs)) return undefined;
  return parseBaseline(fs.readFileSync(abs, "utf8"), rel);
}

export function writeBaseline(root: string, rel: string, entries: BaselineEntry[]): void {
  const abs = path.resolve(root, rel);
  fs.mkdirSync(path.dirname(abs), { recursive: true });
  const doc: Baseline = { schema_version: "1", entries: sortEntries(entries) };
  fs.writeFileSync(abs, JSON.stringify(doc, null, 2) + "\n");
}

/** Group ratchetable findings into live baseline entries. */
export function liveEntries(findings: Finding[]): Map<string, { entry: BaselineEntry; findings: Finding[] }> {
  const groups = new Map<string, { entry: BaselineEntry; findings: Finding[] }>();
  for (const f of findings) {
    if (!f.ratchetable || !f.fingerprint || !f.path) continue;
    const p = normPath(f.path);
    const k = entryKey({ ...f, path: p });
    const g = groups.get(k);
    if (g) {
      g.entry.count++;
      g.findings.push(f);
    } else groups.set(k, { entry: { code: f.code, path: p, fingerprint: f.fingerprint, count: 1 }, findings: [f] });
  }
  return groups;
}

export interface RatchetResult {
  /** Findings to report (non-ratchetable + over-baseline groups). */
  findings: Finding[];
  suppressed: number;
  /** Entries whose live count dropped below the allowance (or disappeared). */
  shrinkable: BaselineEntry[];
  live: BaselineEntry[];
}

/**
 * Compare findings with the effective allowance map. A group fails when its
 * live count exceeds the allowance; all of its occurrences are reported so the
 * author sees every candidate, with the allowance stated in the message.
 */
export function applyRatchet(findings: Finding[], allowance: BaselineEntry[] | undefined): RatchetResult {
  const allow = new Map((allowance ?? []).map((e) => [entryKey(e), e.count]));
  const groups = liveEntries(findings);
  const out: Finding[] = findings.filter((f) => !(f.ratchetable && f.fingerprint && f.path));
  let suppressed = 0;
  for (const [k, g] of groups) {
    const allowed = allow.get(k) ?? 0;
    if (g.entry.count <= allowed) {
      suppressed += g.entry.count;
      continue;
    }
    for (const f of g.findings) {
      out.push(allowed > 0 ? { ...f, message: `${f.message} (${g.entry.count} live, baseline allows ${allowed})` } : f);
    }
  }
  const shrinkable: BaselineEntry[] = [];
  for (const e of allowance ?? []) {
    const live = groups.get(entryKey(e))?.entry.count ?? 0;
    if (live < e.count) shrinkable.push({ ...e, count: live });
  }
  return { findings: out, suppressed, shrinkable, live: [...groups.values()].map((g) => g.entry) };
}

/** Codes meaning "this file was not (fully) analysed" — its baseline debt must never be retired. */
export const UNPARSED_CODES = new Set(["css_parse_error", "tsx_parse_error"]);

/** Repo-relative paths that failed to read/parse/lint (from RAW findings, before rule overrides). */
export function unparsedPaths(findings: Finding[]): Set<string> {
  const out = new Set<string>();
  for (const f of findings) if (UNPARSED_CODES.has(f.code) && f.path) out.add(normPath(f.path));
  return out;
}

/**
 * `--update-baseline`: write the initial baseline, or shrink existing entries
 * to min(allowed, live). New debt is only added with `acceptNew` (an explicit,
 * reviewable expansion that the CI policy floor will still flag).
 * Entries for `preserve` paths (files that failed to parse this run) are kept
 * unchanged: a parse error hides findings, it never proves they were fixed.
 */
export function updatedEntries(
  existing: BaselineEntry[] | undefined,
  live: BaselineEntry[],
  acceptNew: boolean,
  preserve: ReadonlySet<string> = new Set(),
): BaselineEntry[] {
  const kept = (existing ?? []).filter((e) => preserve.has(normPath(e.path)));
  if (!existing || acceptNew) {
    const out = new Map(live.map((e) => [entryKey(e), { ...e }]));
    for (const e of kept) {
      const cur = out.get(entryKey(e));
      if (!cur || cur.count < e.count) out.set(entryKey(e), { ...e });
    }
    return [...out.values()];
  }
  const liveMap = new Map(live.map((e) => [entryKey(e), e.count]));
  const out: BaselineEntry[] = [];
  for (const e of existing) {
    if (preserve.has(normPath(e.path))) {
      out.push({ ...e });
      continue;
    }
    const n = Math.min(e.count, liveMap.get(entryKey(e)) ?? 0);
    if (n > 0) out.push({ ...e, count: n });
  }
  return out;
}

/** Entries in `candidate` that exceed `base` (new entries or raised counts). */
export function expansions(base: BaselineEntry[], candidate: BaselineEntry[]): Array<BaselineEntry & { baseCount: number }> {
  const baseMap = new Map(base.map((e) => [entryKey(e), e.count]));
  return candidate
    .filter((e) => e.count > (baseMap.get(entryKey(e)) ?? 0))
    .map((e) => ({ ...e, baseCount: baseMap.get(entryKey(e)) ?? 0 }));
}

/** Effective cap: per-entry minimum of candidate and base allowances. */
export function intersectAllowances(base: BaselineEntry[], candidate: BaselineEntry[]): BaselineEntry[] {
  const baseMap = new Map(base.map((e) => [entryKey(e), e.count]));
  const out: BaselineEntry[] = [];
  for (const e of candidate) {
    const b = baseMap.get(entryKey(e));
    if (b === undefined) continue;
    out.push({ ...e, count: Math.min(b, e.count) });
  }
  return out;
}
