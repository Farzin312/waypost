import fs from "node:fs";
import path from "node:path";
import fg from "fast-glob";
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

const isGlob = (s: string) => /[*?{[]/.test(s);

function isObject(v: unknown): v is Record<string, unknown> {
  return typeof v === "object" && v !== null && !Array.isArray(v);
}

/** Deep merge in source order (later files win), mirroring Style Dictionary's own source merge. */
function deepMerge(target: Record<string, unknown>, src: Record<string, unknown>): Record<string, unknown> {
  for (const [k, v] of Object.entries(src)) {
    if (k === "__proto__" || k === "constructor" || k === "prototype") continue;
    const cur = target[k];
    target[k] = isObject(cur) && isObject(v) ? deepMerge({ ...cur }, v) : v;
  }
  return target;
}

export interface DtcgLoad {
  /** Parsed token documents in deterministic source order. */
  documents: Array<{ rel: string; tokens: Record<string, unknown> }>;
  /** `dtcg_source_rejected` findings (fail closed: nothing is compiled when non-empty). */
  findings: Finding[];
  /** Literal (non-glob) entries that do not exist. */
  missing: string[];
}

/**
 * Resolve every `tokens.dtcg_sources` entry WITHOUT handing paths to Style Dictionary, whose
 * file loader `import()`s .js/.mjs/.cjs/.ts token modules (i.e. would execute repository code).
 * Every match must be a regular, repo-contained `.json` file whose text passes strict `JSON.parse`;
 * the parsed objects are then passed to Style Dictionary inline.
 */
export function loadDtcgSources(root: string, sources: string[]): DtcgLoad {
  const findings: Finding[] = [];
  const missing: string[] = [];
  const documents: DtcgLoad["documents"] = [];
  let realRoot: string;
  try {
    realRoot = fs.realpathSync(root);
  } catch {
    realRoot = path.resolve(root);
  }
  const inside = (abs: string) => {
    const r = path.relative(realRoot, abs);
    return r !== "" && !r.startsWith("..") && !path.isAbsolute(r);
  };
  const reject = (rel: string, why: string) =>
    findings.push({
      code: "dtcg_source_rejected",
      severity: "error",
      message: `tokens.dtcg_sources match ${rel} was rejected: ${why}. DTCG sources must be repo-contained regular .json files; token modules are never executed.`,
      ...(path.isAbsolute(rel) || rel.split("/").includes("..") ? {} : { path: rel }),
    });
  const seen = new Set<string>();
  for (const entry of sources) {
    const norm = entry.replace(/\\/g, "/");
    if (path.isAbsolute(norm) || /^[a-zA-Z]:\//.test(norm) || norm.split("/").includes("..")) {
      reject(norm, "the entry points outside the repository");
      continue;
    }
    let matches: string[];
    if (isGlob(norm)) {
      // Never descend through symlinked directories while expanding; every hit is validated below.
      matches = fg.sync(norm, { cwd: root, dot: true, onlyFiles: false, followSymbolicLinks: false, ignore: ["**/node_modules/**"] }).sort();
    } else {
      const clean = norm.replace(/^(\.\/)+/, "");
      try {
        fs.lstatSync(path.resolve(root, clean));
      } catch {
        missing.push(entry);
        continue;
      }
      matches = [clean];
    }
    for (const rel of matches) {
      if (seen.has(rel)) continue;
      seen.add(rel);
      const abs = path.resolve(root, rel);
      let st: fs.Stats;
      try {
        st = fs.lstatSync(abs);
      } catch (err) {
        reject(rel, `cannot stat it (${(err as Error).message})`);
        continue;
      }
      if (st.isDirectory()) {
        if (!isGlob(norm)) reject(rel, "it is a directory (list .json files or a glob such as tokens/**/*.json)");
        continue;
      }
      let real: string;
      try {
        real = fs.realpathSync(abs);
      } catch {
        reject(rel, "it is a dangling symlink");
        continue;
      }
      if (!inside(real)) {
        reject(rel, st.isSymbolicLink() ? "it is a symlink that escapes the repository" : "it resolves outside the repository");
        continue;
      }
      if (st.isSymbolicLink()) st = fs.statSync(real);
      if (!st.isFile()) {
        reject(rel, "it is not a regular file");
        continue;
      }
      if (!/\.json$/i.test(rel) || !/\.json$/i.test(real)) {
        reject(rel, `unsupported extension "${path.extname(real) || "(none)"}" (only .json token files are read)`);
        continue;
      }
      let parsed: unknown;
      try {
        parsed = JSON.parse(fs.readFileSync(real, "utf8"));
      } catch (err) {
        reject(rel, `it is not valid JSON (${(err as Error).message.split("\n")[0]})`);
        continue;
      }
      if (!isObject(parsed)) {
        reject(rel, "the JSON document is not an object of tokens");
        continue;
      }
      documents.push({ rel, tokens: parsed });
    }
  }
  return { documents, findings, missing };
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
  const load = loadDtcgSources(root, sources);
  const findings: Finding[] = [...load.findings];
  for (const m of load.missing) {
    findings.push({ code: "dtcg_source_missing", severity: "error", message: `tokens.dtcg_sources entry ${m} does not exist.`, path: m });
  }
  // Fail closed: never compile a partial token set when any source was rejected.
  if (load.findings.length) return findings;
  if (load.missing.length === sources.length) return findings;
  const firstSource = load.documents[0]?.rel ?? sources.find((s) => !load.missing.includes(s)) ?? sources[0]!;
  let generated: string;
  try {
    const tokens = load.documents.reduce<Record<string, unknown>>((acc, d) => deepMerge(acc, d.tokens), {});
    // Inline, already-parsed tokens only — no `source`/`include` — so Style Dictionary's file loader never runs.
    const sd = new StyleDictionary({
      tokens: tokens as never,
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
