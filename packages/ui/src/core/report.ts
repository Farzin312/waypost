import fs from "node:fs";
import path from "node:path";
import type { Finding, ReportFinding, RuleSetting, Severity, WaypostReport } from "./types.js";
import { SEVERITIES } from "./types.js";

/** Apply contract `rules` overrides (severity changes or `off`). */
export function applyRuleOverrides(findings: Finding[], rules: Record<string, RuleSetting>): Finding[] {
  if (!Object.keys(rules).length) return findings;
  const out: Finding[] = [];
  for (const f of findings) {
    const setting = rules[f.code];
    if (setting === "off") continue;
    out.push(setting ? { ...f, severity: setting } : f);
  }
  return out;
}

/**
 * Normalise a finding path to Waypost's rules: repo-relative POSIX, no `.`/`..` segments, never absolute.
 * Absolute paths inside `root` are relativised; anything else that cannot be made safe yields undefined.
 */
export function normalizeReportPath(p: string | undefined, root?: string): string | undefined {
  if (typeof p !== "string" || !p || /[\u0000-\u001f]/.test(p)) return undefined;
  let s = p.replace(/\\/g, "/");
  const absolute = s.startsWith("/") || /^[a-zA-Z]:\//.test(s);
  if (absolute) {
    if (!root) return undefined;
    const rel = path.relative(path.resolve(root), path.resolve(p));
    if (!rel || path.isAbsolute(rel)) return undefined;
    s = rel.split(path.sep).join("/");
  }
  const segs: string[] = [];
  for (const seg of s.split("/")) {
    if (seg === "" || seg === ".") continue;
    if (seg === "..") return undefined; // never resolve traversal, even when it would stay inside
    segs.push(seg);
  }
  return segs.length ? segs.join("/") : undefined;
}

const MAX_MESSAGE_CHARS = 4000;

function cleanFinding(f: Finding, root?: string): ReportFinding {
  const severity: Severity = SEVERITIES.includes(f.severity) ? f.severity : "error";
  let message = String(f.message ?? "").replace(/\s+/g, " ").trim() || f.code;
  if (message.length > MAX_MESSAGE_CHARS) message = `${message.slice(0, MAX_MESSAGE_CHARS - 1)}…`;
  const code = /^[a-z0-9_]+$/i.test(f.code) ? f.code : String(f.code).replace(/[^a-z0-9_]+/gi, "_") || "unknown";
  const out: ReportFinding = { code, severity, message };
  const p = normalizeReportPath(f.path, root);
  if (p) out.path = p;
  if (typeof f.line === "number" && Number.isInteger(f.line) && f.line > 0) out.line = f.line;
  return out;
}

const SEVERITY_ORDER: Record<Severity, number> = { error: 0, warning: 1, info: 2 };

export function sortFindings<T extends ReportFinding>(findings: T[]): T[] {
  return [...findings].sort(
    (a, b) =>
      SEVERITY_ORDER[a.severity] - SEVERITY_ORDER[b.severity] ||
      (a.path ?? "").localeCompare(b.path ?? "") ||
      (a.line ?? 0) - (b.line ?? 0) ||
      a.code.localeCompare(b.code) ||
      a.message.localeCompare(b.message),
  );
}

/** Waypost report limits. */
export const MAX_REPORT_FINDINGS = 1000;
export const MAX_REPORT_BYTES = 256 * 1024;

const serialized = (findings: ReportFinding[]) => JSON.stringify({ schema_version: "1", findings }, null, 2) + "\n";

/**
 * Bound a sorted (errors first) finding list to Waypost's limits: at most 1000 findings and
 * 256 KiB of serialized JSON. Info is dropped before warnings, warnings before errors; when anything
 * is dropped a `report_truncated` summary is appended — with `error` severity whenever an error was
 * among the dropped findings, so truncation can never turn a failing report into a passing one.
 */
export function boundFindings(sorted: ReportFinding[]): ReportFinding[] {
  if (sorted.length <= MAX_REPORT_FINDINGS && Buffer.byteLength(serialized(sorted)) <= MAX_REPORT_BYTES) return sorted;
  const summary = (kept: number): ReportFinding => {
    const dropped = sorted.slice(kept);
    const n = (sev: Severity) => dropped.filter((f) => f.severity === sev).length;
    return {
      code: "report_truncated",
      severity: n("error") ? "error" : "warning",
      message: `${dropped.length} more finding(s) omitted to stay within the Waypost report limits (${MAX_REPORT_FINDINGS} findings / ${MAX_REPORT_BYTES / 1024} KiB): ${n("error")} error(s), ${n("warning")} warning(s), ${n("info")} info.`,
    };
  };
  const fits = (k: number) => Buffer.byteLength(serialized([...sorted.slice(0, k), summary(k)])) <= MAX_REPORT_BYTES;
  let lo = 0;
  let hi = Math.min(sorted.length, MAX_REPORT_FINDINGS - 1);
  while (lo < hi) {
    const mid = Math.ceil((lo + hi) / 2);
    if (fits(mid)) lo = mid;
    else hi = mid - 1;
  }
  return [...sorted.slice(0, lo), summary(lo)];
}

export function buildReport(findings: Finding[], root?: string): WaypostReport {
  return { schema_version: "1", findings: boundFindings(sortFindings(findings.map((f) => cleanFinding(f, root)))) };
}

/** Resolve the report destination: explicit --report wins, then WAYPOST_REPORT_PATH. */
export function resolveReportPath(cliReport: string | undefined): string | undefined {
  const target = cliReport || process.env.WAYPOST_REPORT_PATH;
  if (!target) return undefined;
  return path.isAbsolute(target) ? target : path.resolve(process.cwd(), target);
}

export function writeReport(file: string, report: WaypostReport): void {
  fs.mkdirSync(path.dirname(file), { recursive: true });
  fs.writeFileSync(file, JSON.stringify(report, null, 2) + "\n");
}

export function hasErrors(findings: ReportFinding[]): boolean {
  return findings.some((f) => f.severity === "error");
}

export function formatText(report: WaypostReport, title: string): string {
  const lines: string[] = [];
  const counts = { error: 0, warning: 0, info: 0 };
  for (const f of report.findings) {
    counts[f.severity]++;
    const loc = f.path ? `${f.path}${f.line ? `:${f.line}` : ""}` : "";
    const tag = f.severity === "error" ? "ERROR" : f.severity === "warning" ? "WARN " : "INFO ";
    lines.push(`${tag} ${f.code}${loc ? `  ${loc}` : ""}\n      ${f.message}`);
  }
  const status = counts.error ? "FAIL" : "PASS";
  lines.push(`\n${title}: ${status} — ${counts.error} error(s), ${counts.warning} warning(s), ${counts.info} info`);
  return lines.join("\n");
}

/** Emit the report to stdout (text/json) and to the report file if requested. Returns exit code. */
export function emit(
  findings: Finding[],
  opts: { format?: string; report?: string; root: string; title: string },
): number {
  const report = buildReport(findings, opts.root);
  const reportPath = resolveReportPath(opts.report);
  if (reportPath) writeReport(reportPath, report);
  if (opts.format === "json") process.stdout.write(JSON.stringify(report, null, 2) + "\n");
  else process.stdout.write(formatText(report, opts.title) + (reportPath ? `\nreport: ${reportPath}` : "") + "\n");
  return hasErrors(report.findings) ? 1 : 0;
}
