import fs from "node:fs";
import os from "node:os";
import path from "node:path";
import postcss from "postcss";
import stylelint from "stylelint";
import strictValuePlugin from "stylelint-declaration-strict-value";
import { findGradients, findRawColors, isColorProperty } from "../core/colors.js";
import type { Contract } from "../core/contract.js";
import { fingerprint } from "../core/baseline.js";
import { looksGenerated, parseSuppressions, type Scope, type Suppressions } from "../core/files.js";
import type { Finding } from "../core/types.js";

export const RAW_COLOR_RULE = "waypost-ui/no-raw-color";
const STRICT_RULE = "scale-unlimited/declaration-strict-value";

const messages = stylelint.utils.ruleMessages(RAW_COLOR_RULE, {
  raw: (value: string, prop: string) => `raw color "${value}" in "${prop}"`,
  gradient: (value: string, prop: string) => `gradient "${value}" in "${prop}"`,
});

/**
 * Stylelint rule built on postcss + postcss-value-parser: flags raw color
 * literals (hex, rgb/rgba, hsl/hsla, hwb, lab/lch, oklab/oklch, color()) in
 * every declaration, plus gradients when `forbidGradients` is set.
 * `transparent`, `currentColor`, `inherit` and `var(--*)` are always allowed.
 */
interface RawColorOptions {
  forbidGradients?: boolean;
  /** `css.strict_properties` (strings or `/regex/`): declaration-strict-value already reports top-level named colors there. */
  strictProperties?: string[];
}

/** Does declaration-strict-value cover `prop` (so a plain top-level keyword is reported there, not here)? */
export function coveredByStrict(prop: string, strictProperties: string[] = []): boolean {
  const p = prop.toLowerCase();
  return strictProperties.some((s) => {
    const m = /^\/(.+)\/([a-z]*)$/.exec(s);
    if (!m) return s.toLowerCase() === p;
    try {
      return new RegExp(m[1]!, m[2]).test(p);
    } catch {
      return false;
    }
  });
}

const ruleFunction = ((primary: unknown, secondary?: RawColorOptions) => {
  return (root: import("postcss").Root, result: stylelint.PostcssResult) => {
    if (!primary) return;
    root.walkDecls((decl) => {
      if (inTokenAtRule(decl)) return;
      const prop = decl.prop;
      const value = decl.value;
      const custom = prop.startsWith("--");
      const single = !/\s/.test(value.trim());
      const allowNamed = custom ? single : isColorProperty(prop);
      for (const hit of findRawColors(value, allowNamed)) {
        // A bare top-level keyword (`color: red`) in a strict property is reported by declaration-strict-value;
        // anything nested in a function (`color-mix()`, `var()` fallback, gradient) is skipped by that rule
        // (ignoreFunctions), so it must be reported here.
        if (hit.kind === "named" && !custom && !hit.nested && coveredByStrict(prop, secondary?.strictProperties)) continue;
        stylelint.utils.report({ ruleName: RAW_COLOR_RULE, result, node: decl, message: messages.raw(hit.value, prop), word: hit.value });
      }
      if (secondary?.forbidGradients) {
        for (const g of findGradients(value)) {
          stylelint.utils.report({ ruleName: RAW_COLOR_RULE, result, node: decl, message: messages.gradient(g, prop), word: g });
        }
      }
    });
  };
}) as unknown as stylelint.Rule;
ruleFunction.ruleName = RAW_COLOR_RULE;
ruleFunction.messages = messages;
ruleFunction.meta = { url: "https://github.com/Farzin312/waypost/tree/main/packages/ui#static" };

/**
 * Tailwind v4 token definitions: declarations inside `@theme { … }` (incl. `@theme inline`,
 * `@theme static`) ARE the token layer, so raw values there are never findings.
 */
const TOKEN_AT_RULES = new Set(["theme"]);

function inTokenAtRule(node: import("postcss").Node): boolean {
  for (let p = node.parent; p; p = p.parent) {
    if (p.type === "atrule" && TOKEN_AT_RULES.has((p as import("postcss").AtRule).name.toLowerCase())) return true;
  }
  return false;
}

type Pos = [line: number, column: number];
const before = (a: Pos, b: Pos) => a[0] < b[0] || (a[0] === b[0] && a[1] <= b[1]);

/**
 * Exact [start, end] source positions of token at-rules (`@theme { … }`), from the postcss AST.
 * Used to drop third-party rule warnings INSIDE the block without dropping findings that share
 * a line with it (`@theme { --a: #fff } .x { color: red }`).
 */
function tokenRanges(code: string, file: string): Array<[Pos, Pos]> {
  const out: Array<[Pos, Pos]> = [];
  try {
    postcss.parse(code, { from: file }).walkAtRules((at) => {
      const s = at.source?.start;
      const e = at.source?.end;
      if (TOKEN_AT_RULES.has(at.name.toLowerCase()) && s && e) out.push([[s.line, s.column], [e.line, e.column]]);
    });
  } catch {
    /* unparsable: stylelint reports CssSyntaxError */
  }
  return out;
}

export const rawColorPlugin = stylelint.createPlugin(RAW_COLOR_RULE, ruleFunction);

export function stylelintConfig(contract: Contract): stylelint.Config {
  const rules: stylelint.Config["rules"] = {
    [RAW_COLOR_RULE]: [true, { forbidGradients: contract.forbid_gradients, strictProperties: contract.css.strict_properties }],
  };
  if (contract.css.strict_properties.length) {
    rules[STRICT_RULE] = [
      contract.css.strict_properties,
      {
        ignoreVariables: true,
        ignoreFunctions: true, // raw color functions are reported by waypost-ui/no-raw-color instead
        ignoreValues: [
          "transparent",
          "currentColor",
          "currentcolor",
          "inherit",
          "initial",
          "unset",
          "revert",
          "revert-layer",
          "none",
          "auto",
          "/^#/",
          "/^-?\\d*\\.?\\d+(px|rem|em|%)?$/",
        ],
        disableFix: true,
        message: 'raw value "${value}" in "${property}" (expected ${types})',
      },
    ];
  }
  return { plugins: [rawColorPlugin, strictValuePlugin as unknown as stylelint.Plugin], rules };
}

/** An always-empty ignore file: stylelint otherwise reads `.stylelintignore` from the process cwd. */
const EMPTY_IGNORE = os.devNull;

const RAW_RE = /raw color "(.+?)" in "(.+?)"/;
const GRAD_RE = /gradient "(.+?)" in "(.+?)"/;
const STRICT_RE = /raw value "(.+?)" in "(.+?)"/;

export async function checkCss(root: string, scope: Scope, contract: Contract): Promise<Finding[]> {
  const config = stylelintConfig(contract);
  const findings: Finding[] = [];
  const targets = scope.cssFiles.filter((f) => !scope.tokenFiles.has(f) && !scope.artFiles.has(f));
  for (const rel of targets) {
    let code: string;
    try {
      code = fs.readFileSync(path.join(root, rel), "utf8");
    } catch (err) {
      findings.push({ code: "css_parse_error", severity: "warning", message: `Could not read CSS: ${(err as Error).message}`, path: rel });
      continue;
    }
    if (looksGenerated(code)) continue; // minified / generated output is never hand-authored UI
    const sup = parseSuppressions(code);
    if (sup.file) continue;
    findings.push(...(await lintCss(root, rel, code, config, sup)));
  }
  return findings;
}

/**
 * Lint one CSS source belonging to `rel`. `code` must be positioned like the file itself (callers
 * extracting a `<style>` block pad it), so reported lines are file lines. `sup` covers the whole file.
 */
export async function lintCss(root: string, rel: string, code: string, config: stylelint.Config, sup: Suppressions): Promise<Finding[]> {
  const abs = path.join(root, rel);
  const findings: Finding[] = [];
  let results: stylelint.LintResult[];
  try {
    ({ results } = await stylelint.lint({
      code,
      codeFilename: abs,
      config,
      configBasedir: root,
      quietDeprecationWarnings: true,
      // Repository files must not be able to switch the gate off: no ambient `.stylelintignore`
      // (an empty ignore file is used instead of the cwd default), no default ignores, and
      // `/* stylelint-disable */` comments are ignored (waypost-ui has its own audited suppressions).
      ignorePath: EMPTY_IGNORE,
      disableDefaultIgnores: true,
      ignoreDisables: true,
      allowEmptyInput: true,
    }));
  } catch (err) {
    findings.push({
      code: "css_parse_error",
      severity: "warning",
      message: `Could not lint CSS (skipped): ${(err as Error).message.split("\n")[0]}`,
      path: rel,
    });
    return findings;
  }
  const themed = tokenRanges(code, abs);
  const inTheme = (line: number, column: number) => themed.some(([a, b]) => before(a, [line, column]) && before([line, column], b));
  for (const result of results) {
    if ((result as { ignored?: boolean }).ignored) {
      findings.push({ code: "css_parse_error", severity: "warning", message: "stylelint reported this file as ignored; it was NOT checked.", path: rel });
      continue;
    }
    if (result.parseErrors?.length && !result.warnings.some((w) => w.rule === "CssSyntaxError")) {
      for (const e of result.parseErrors) {
        findings.push({ code: "css_parse_error", severity: "warning", message: `Could not parse CSS: ${e.text}`, path: rel, ...(e.line ? { line: e.line } : {}) });
      }
    }
    for (const w of result.warnings) {
      const line = w.line;
      // Our own rule skips @theme via the AST already; third-party warnings are filtered by exact position.
      if (w.rule === STRICT_RULE && inTheme(line, w.column)) continue;
      let m: RegExpExecArray | null;
      let f: Finding | undefined;
      if (w.rule === RAW_COLOR_RULE && (m = RAW_RE.exec(w.text))) {
        const [, value, prop] = m;
        f = {
          code: "css_raw_color",
          severity: "error",
          message: `Raw color ${value} in \`${prop}\`. Use a token (var(--…)) from tokens.sources, or list this file/region in art_slots if it is bespoke art.`,
          fingerprint: fingerprint("css_raw_color", rel, `${prop}:${value}`),
        };
      } else if (w.rule === RAW_COLOR_RULE && (m = GRAD_RE.exec(w.text))) {
        const [, value, prop] = m;
        f = {
          code: "css_gradient",
          severity: "error",
          message: `Gradient ${value}() in \`${prop}\` while the contract sets forbid_gradients: true. Move it to a token or an art slot.`,
          fingerprint: fingerprint("css_gradient", rel, `${prop}:${value}`),
        };
      } else if (w.rule === STRICT_RULE && (m = STRICT_RE.exec(w.text))) {
        const [, value, prop] = m;
        f = {
          code: "css_strict_value",
          severity: "error",
          message: `Hard-coded value "${value}" in \`${prop}\` (css.strict_properties). Use a token variable instead.`,
          fingerprint: fingerprint("css_strict_value", rel, `${prop}:${value}`),
        };
      } else if (w.rule === "CssSyntaxError") {
        f = { code: "css_parse_error", severity: "warning", message: `Could not parse CSS: ${w.text}` };
      }
      if (!f) continue;
      if (sup.isSuppressed(line, f.code)) continue;
      findings.push({ ...f, path: rel, line, ratchetable: f.code !== "css_parse_error" });
    }
  }
  return findings;
}
