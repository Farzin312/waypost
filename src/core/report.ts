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

function cleanFinding(f: Finding): ReportFinding {
  const severity: Severity = SEVERITIES.includes(f.severity) ? f.severity : "error";
  const out: ReportFinding = { code: f.code, severity, message: f.message.replace(/\s+/g, " ").trim() };
  if (f.path) {
    const p = f.path.split(path.sep).join("/").replace(/^\.\//, "");
    if (p && !path.isAbsolute(p) && !p.startsWith("../")) out.path = p;
  }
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

export function buildReport(findings: Finding[]): WaypostReport {
  return { schema_version: "1", findings: sortFindings(findings.map(cleanFinding)) };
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
  const report = buildReport(findings);
  const reportPath = resolveReportPath(opts.report);
  if (reportPath) writeReport(reportPath, report);
  if (opts.format === "json") process.stdout.write(JSON.stringify(report, null, 2) + "\n");
  else process.stdout.write(formatText(report, opts.title) + (reportPath ? `\nreport: ${reportPath}` : "") + "\n");
  return hasErrors(report.findings) ? 1 : 0;
}
