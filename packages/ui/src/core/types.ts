export type Severity = "error" | "warning" | "info";

export const SEVERITIES: readonly Severity[] = ["error", "warning", "info"] as const;

/** A finding as emitted in the strict Waypost report (schema_version "1"). */
export interface ReportFinding {
  code: string;
  severity: Severity;
  message: string;
  path?: string;
  line?: number;
}

/**
 * Internal finding. `fingerprint` is the stable identity used by the
 * baseline ratchet (never includes line numbers, so edits elsewhere in a
 * file do not churn the baseline). `ratchetable` findings participate in the
 * baseline; everything else is reported as-is.
 */
export interface Finding extends ReportFinding {
  fingerprint?: string;
  ratchetable?: boolean;
}

export interface WaypostReport {
  schema_version: "1";
  findings: ReportFinding[];
}

export type RuleSetting = Severity | "off";
