import { describeValue, type ContractChange } from "./contract.js";
import type { ApplyResult, DepUpdate, SkippedDep } from "./deps.js";

export interface DepsSection {
  package_dir: string;
  package_manager: string;
  lockfile?: string;
  /** Every lockfile snapshotted for rollback (repo-relative). */
  lockfiles?: string[];
  summary: { patch: number; minor: number; major: number; skipped: number; applicable: number };
  patch: DepUpdate[];
  minor: DepUpdate[];
  major: DepUpdate[];
  skipped: SkippedDep[];
  apply?: ApplyResult;
  error?: string;
}

export interface UpgradeReport {
  command: "upgrade";
  mode: "dry-run" | "apply";
  root: string;
  ok: boolean;
  contract?: {
    path: string;
    exists: boolean;
    up_to_date: boolean;
    changes: ContractChange[];
    valid: boolean;
    problems: string[];
    written?: boolean;
    error?: string;
  };
  deps?: DepsSection;
  self?: DepsSection & { version: string; dev_checkout: boolean };
}

function formatDeps(title: string, s: DepsSection, apply: boolean): string[] {
  const lines = [`${title}  ${s.package_dir}${s.lockfile ? ` (${s.package_manager}, ${s.lockfile})` : ` (${s.package_manager})`}`];
  if (s.error && !s.patch.length && !s.minor.length && !s.major.length) {
    lines.push(`  ERROR ${s.error}`);
    return lines;
  }
  const row = (u: DepUpdate) =>
    `  ${u.kind.padEnd(5)}  ${u.name.padEnd(28)} ${u.current} → ${u.target}${u.ui_relevant ? "  [ui]" : ""}${u.type === "devDependencies" ? "  (dev)" : ""}${
      u.kind !== "major" && !u.applicable && u.reason ? `  — skip: ${u.reason}` : ""
    }`;
  for (const u of [...s.patch, ...s.minor]) lines.push(row(u));
  for (const u of s.major) lines.push(row(u) + "  — not auto-applied");
  for (const k of s.skipped) lines.push(`  skip   ${k.name.padEnd(28)} ${k.reason}`);
  if (!s.patch.length && !s.minor.length && !s.major.length) lines.push("  ✔ all direct dependencies are up to date");
  lines.push(`  ${s.summary.patch} patch · ${s.summary.minor} minor · ${s.summary.major} major · ${s.summary.applicable} safe to apply`);
  if (s.apply) {
    const a = s.apply;
    for (const st of a.install) lines.push(`  ${st.ok ? "✔" : "✖"} ${st.name}${st.detail ? `\n      ${st.detail.split("\n").join("\n      ")}` : ""}`);
    for (const st of a.verification) lines.push(`  ${st.skipped ? "•" : st.ok ? "✔" : "✖"} ${st.name}${st.detail ? ` — ${st.detail.split("\n")[0]}` : ""}`);
    if (a.rolled_back) {
      lines.push(`  ✖ ROLLED BACK: ${a.error}`);
      lines.push(`    restored ${a.rollback?.restored.join(", ")} byte-for-byte`);
      for (const st of a.rollback?.resync ?? []) lines.push(`    ${st.ok ? "✔" : "✖"} ${st.name}${st.detail ? ` — ${st.detail.split("\n")[0]}` : ""}`);
      if (a.backup_dir) lines.push(`    backup kept at ${a.backup_dir}`);
    } else if (a.applied.length) lines.push(`  ✔ applied ${a.applied.length} update(s)`);
  } else if (s.error) lines.push(`  ERROR ${s.error}`);
  else if (!apply && s.summary.applicable) lines.push("  Re-run with --apply to install the safe updates (with verification + automatic rollback).");
  return lines;
}

export function formatUpgradeText(r: UpgradeReport): string {
  const lines = [`waypost-ui upgrade (${r.mode})`, ""];
  if (r.contract) {
    const c = r.contract;
    lines.push(`contract  ${c.path}`);
    if (c.error && !c.changes.length) lines.push(`  ERROR ${c.error}`);
    for (const ch of c.changes) {
      const sym = ch.op === "add" ? "+" : ch.op === "rename" ? "→" : "~";
      const what = ch.op === "rename" ? `${ch.from} → ${ch.path}` : ch.op === "migrate" ? `${ch.path}: ${describeValue(ch.from)} → ${describeValue(ch.value)}` : `${ch.path}: ${describeValue(ch.value)}`;
      lines.push(`  ${sym} ${what}  (${ch.reason})`);
    }
    for (const p of c.problems) lines.push(`  ! ${p}`);
    if (c.error && c.changes.length) lines.push(`  ERROR ${c.error}`);
    if (c.up_to_date) lines.push("  ✔ up to date with schema v1");
    else if (c.written) lines.push(`  ✔ wrote ${c.changes.length} change(s); contract validates`);
    else if (!c.error && c.changes.length) lines.push(`  ${c.changes.length} change(s) planned; user values are preserved. Re-run with --apply to write.`);
    lines.push("");
  }
  if (r.deps) lines.push(...formatDeps("deps", r.deps, r.mode === "apply"), "");
  if (r.self) lines.push(...formatDeps(`self  waypost-ui@${r.self.version}${r.self.dev_checkout ? " (source checkout)" : ""}`, r.self, r.mode === "apply"), "");
  lines.push(`upgrade: ${r.ok ? "OK" : "FAILED"}`);
  return lines.join("\n");
}
