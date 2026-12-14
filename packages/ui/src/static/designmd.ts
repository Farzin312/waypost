import fs from "node:fs";
import path from "node:path";
import { lint } from "@google/design.md/linter";
import type { Finding } from "../core/types.js";

/** Lint DESIGN.md with Google's official @google/design.md linter and map its findings. */
export function checkDesignMd(root: string, rel: string): Finding[] {
  const abs = path.resolve(root, rel);
  if (!fs.existsSync(abs)) return [];
  const content = fs.readFileSync(abs, "utf8");
  try {
    const report = lint(content);
    const findings: Finding[] = [];
    for (const f of report.findings) {
      if (f.severity === "info") continue; // token summaries / optional sections are noise in a gate
      const rule = (f.rule ?? "lint").replace(/[^a-z0-9]+/gi, "_").toLowerCase();
      findings.push({
        code: `design_md_${rule}`,
        severity: f.severity === "error" ? "error" : "warning",
        message: `${f.path ? `${f.path}: ` : ""}${f.message}`,
        path: rel,
      });
    }
    return findings;
  } catch (err) {
    return [{ code: "design_md_parse_error", severity: "error", message: `DESIGN.md could not be parsed: ${(err as Error).message}`, path: rel }];
  }
}
