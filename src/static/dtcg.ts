import fs from "node:fs";
import path from "node:path";
import postcss from "postcss";
import StyleDictionary from "style-dictionary";
import type { Contract } from "../core/contract.js";
import type { Finding } from "../core/types.js";

function customProps(css: string): Map<string, string> {
  const out = new Map<string, string>();
  const root = postcss.parse(css);
  root.walkDecls((d) => {
    if (d.prop.startsWith("--")) out.set(d.prop, d.value.replace(/\s+/g, " ").trim().toLowerCase());
  });
  return out;
}

/**
 * Compile W3C DTCG sources with Style Dictionary (css/variables) and, when
 * `tokens.css_output` is configured, verify every generated custom property
 * exists in that file with the same value (format-agnostic parity, so a
 * Tailwind `@theme` block or a plain `:root` both work).
 */
export async function checkDtcg(root: string, contract: Contract): Promise<Finding[]> {
  const sources = contract.tokens.dtcg_sources;
  if (!sources.length) return [];
  const findings: Finding[] = [];
  const missing = sources.filter((s) => !/[*?{]/.test(s) && !fs.existsSync(path.resolve(root, s)));
  for (const m of missing) {
    findings.push({ code: "dtcg_source_missing", severity: "error", message: `tokens.dtcg_sources entry ${m} does not exist.`, path: m });
  }
  if (missing.length === sources.length) return findings;
  const firstSource = sources.find((s) => !missing.includes(s)) ?? sources[0]!;
  let generated: string;
  try {
    const sd = new StyleDictionary({
      source: sources.map((s) => path.resolve(root, s).split(path.sep).join("/")),
      log: { verbosity: "silent", warnings: "disabled", errors: { brokenReferences: "throw" } },
      platforms: { css: { transformGroup: "css", files: [{ destination: "tokens.css", format: "css/variables" }] } },
    });
    await sd.hasInitialized;
    const out = await sd.formatPlatform("css");
    generated = out.map((o) => String(o.output ?? "")).join("\n");
  } catch (err) {
    findings.push({
      code: "dtcg_invalid",
      severity: "error",
      message: `Style Dictionary could not compile the DTCG tokens: ${(err as Error).message.replace(/\s+/g, " ").trim()}`,
      path: firstSource,
    });
    return findings;
  }
  const outRel = contract.tokens.css_output;
  if (!outRel) return findings;
  const outAbs = path.resolve(root, outRel);
  if (!fs.existsSync(outAbs)) {
    findings.push({
      code: "dtcg_css_output_missing",
      severity: "error",
      message: `tokens.css_output ${outRel} does not exist. Regenerate it from the DTCG sources with Style Dictionary.`,
      path: outRel,
    });
    return findings;
  }
  const want = customProps(generated);
  const have = customProps(fs.readFileSync(outAbs, "utf8"));
  const stale: string[] = [];
  for (const [name, value] of want) {
    const got = have.get(name);
    if (got === undefined) stale.push(`${name} missing`);
    else if (got !== value) stale.push(`${name} is ${got}, tokens say ${value}`);
  }
  if (stale.length) {
    findings.push({
      code: "dtcg_css_stale",
      severity: "error",
      message: `Generated token CSS ${outRel} is stale vs DTCG sources (${stale.length} difference(s): ${stale.slice(0, 5).join("; ")}${
        stale.length > 5 ? "; …" : ""
      }). Rebuild it with Style Dictionary.`,
      path: outRel,
    });
  }
  return findings;
}
