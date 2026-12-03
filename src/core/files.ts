import fs from "node:fs";
import fg from "fast-glob";
import type { Contract } from "./contract.js";

export const DEFAULT_IGNORE = [
  "**/node_modules/**",
  "**/.git/**",
  "**/dist/**",
  "**/build/**",
  "**/out/**",
  "**/.next/**",
  "**/.expo/**",
  "**/.turbo/**",
  "**/.vercel/**",
  "**/coverage/**",
  "**/storybook-static/**",
  "**/.waypost-ui/**",
  "**/.waypost/**",
  "**/ios/**",
  "**/android/**",
  "**/vendor/**",
  "**/*.d.ts",
  "**/*.min.*",
];

export const TEST_IGNORE = ["**/*.test.*", "**/*.spec.*", "**/__tests__/**", "**/*.stories.*", "**/__mocks__/**"];

export const CSS_GLOB = "**/*.{css,pcss}";
export const SCRIPT_GLOB = "**/*.{ts,tsx,js,jsx,mts,cts,mjs,cjs}";

/** A glob-ish art slot entry (vs. a bare component name like `HeroArt`). */
export function isPathPattern(entry: string): boolean {
  return /[/*?{}[\]]/.test(entry) || /\.[a-z0-9]+$/i.test(entry);
}

export interface Scope {
  cssFiles: string[];
  scriptFiles: string[];
  /** Files exempt from raw-value rules: token sources + art slot globs. */
  tokenFiles: Set<string>;
  artFiles: Set<string>;
  /** Bare component/region names that are art slots (`HeroArt`, `Mascot`). */
  artComponents: Set<string>;
}

function expand(root: string, patterns: string[]): Set<string> {
  if (!patterns.length) return new Set();
  // Directory entries ("src/art/") behave like "src/art/**".
  const globs = patterns.map((p) => (p.endsWith("/") ? `${p}**` : p));
  const out = fg.sync(globs, { cwd: root, dot: true, onlyFiles: true, ignore: ["**/node_modules/**"] });
  for (const p of patterns) {
    // An entry naming a directory exactly ("src/sims") exempts its whole subtree.
    if (!/[*?{}[\]]/.test(p) && fs.existsSync(`${root}/${p}`) && fs.statSync(`${root}/${p}`).isDirectory()) {
      for (const f of fg.sync(`${p.replace(/\/$/, "")}/**`, { cwd: root, dot: true, ignore: ["**/node_modules/**"] })) out.push(f);
    }
  }
  return new Set(out.map((f) => f.replace(/^\.\//, "")));
}

export function buildScope(root: string, contract: Contract): Scope {
  const ignore = [...DEFAULT_IGNORE, ...TEST_IGNORE, ...contract.ignore];
  const opts = { cwd: root, dot: false, onlyFiles: true, ignore };
  const cssFiles = fg.sync(CSS_GLOB, opts).sort();
  const scriptFiles = fg
    .sync(SCRIPT_GLOB, opts)
    .filter((f) => !/(^|\/)[^/]*\.config\.[cm]?[jt]s$/.test(f))
    .sort();
  const artPatterns = contract.art_slots.filter(isPathPattern);
  const artComponents = new Set(contract.art_slots.filter((e) => !isPathPattern(e)));
  return {
    cssFiles,
    scriptFiles,
    tokenFiles: expand(root, [...contract.tokens.sources, ...contract.tokens.dtcg_sources, contract.tokens.css_output].filter(Boolean)),
    artFiles: expand(root, artPatterns),
    artComponents,
  };
}

/**
 * Inline escape hatches, shared by CSS and scripts:
 *   waypost-ui-ignore-file              anywhere in the file → skip the file
 *   waypost-ui-ignore-next-line [code]  → suppress findings on the following line
 *   waypost-ui-ignore-line [code]       → suppress findings on the same line
 *   waypost-ui-art:start … waypost-ui-art:end → bespoke art region (raw values allowed)
 */
export interface Suppressions {
  file: boolean;
  isSuppressed(line: number, code: string): boolean;
}

export function parseSuppressions(text: string): Suppressions {
  if (/waypost-ui-ignore-file\b/.test(text)) return { file: true, isSuppressed: () => true };
  const lineRules = new Map<number, string[] | "all">();
  const artLines = new Set<number>();
  const lines = text.split(/\r?\n/);
  let inArt = false;
  const add = (ln: number, codes: string[]) => {
    const prev = lineRules.get(ln);
    if (prev === "all") return;
    lineRules.set(ln, codes.length ? [...(prev ?? []), ...codes] : "all");
  };
  lines.forEach((l, i) => {
    const ln = i + 1;
    if (/waypost-ui-art:start\b/.test(l)) inArt = true;
    if (inArt) artLines.add(ln);
    if (/waypost-ui-art:end\b/.test(l)) inArt = false;
    const m = /waypost-ui-ignore-(next-line|line)\b([^*\n]*)/.exec(l);
    if (m) {
      const codes = (m[2] ?? "")
        .replace(/(\*\/|-->|\}|\/\/).*$/, "")
        .split(/[\s,]+/)
        .filter((c) => /^[a-z][a-z0-9_]*$/.test(c));
      add(m[1] === "line" ? ln : ln + 1, codes);
    }
  });
  return {
    file: false,
    isSuppressed(line, code) {
      if (artLines.has(line) && ART_EXEMPT_CODES.has(code)) return true;
      const r = lineRules.get(line);
      return r === "all" || (Array.isArray(r) && r.includes(code));
    },
  };
}

/** Codes that art slots / art regions are exempt from (raw visual values). */
export const ART_EXEMPT_CODES = new Set([
  "css_raw_color",
  "css_strict_value",
  "css_gradient",
  "tsx_inline_style_color",
  "rn_stylesheet_color",
  "tw_arbitrary_color",
  "tw_arbitrary_spacing",
  "tw_arbitrary_font_size",
]);
