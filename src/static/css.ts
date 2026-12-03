import fs from "node:fs";
import path from "node:path";
import stylelint from "stylelint";
import strictValuePlugin from "stylelint-declaration-strict-value";
import { findGradients, findRawColors, isColorProperty } from "../core/colors.js";
import type { Contract } from "../core/contract.js";
import { fingerprint } from "../core/baseline.js";
import { parseSuppressions, type Scope } from "../core/files.js";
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
const ruleFunction = ((primary: unknown, secondary?: { forbidGradients?: boolean }) => {
  return (root: import("postcss").Root, result: stylelint.PostcssResult) => {
    if (!primary) return;
    root.walkDecls((decl) => {
      const prop = decl.prop;
      const value = decl.value;
      const single = !/\s/.test(value.trim());
      const allowNamed = prop.startsWith("--") ? single : isColorProperty(prop);
      for (const hit of findRawColors(value, allowNamed)) {
        // Named keywords in standard color properties are left to declaration-strict-value.
        if (hit.kind === "named" && !prop.startsWith("--")) continue;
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
ruleFunction.meta = { url: "https://github.com/Farzin312/waypost-ui#static" };

export const rawColorPlugin = stylelint.createPlugin(RAW_COLOR_RULE, ruleFunction);

export function stylelintConfig(contract: Contract): stylelint.Config {
  const rules: stylelint.Config["rules"] = { [RAW_COLOR_RULE]: [true, { forbidGradients: contract.forbid_gradients }] };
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

const RAW_RE = /raw color "(.+?)" in "(.+?)"/;
const GRAD_RE = /gradient "(.+?)" in "(.+?)"/;
const STRICT_RE = /raw value "(.+?)" in "(.+?)"/;

export async function checkCss(root: string, scope: Scope, contract: Contract): Promise<Finding[]> {
  const config = stylelintConfig(contract);
  const findings: Finding[] = [];
  const targets = scope.cssFiles.filter((f) => !scope.tokenFiles.has(f) && !scope.artFiles.has(f));
  for (const rel of targets) {
    const abs = path.join(root, rel);
    const code = fs.readFileSync(abs, "utf8");
    const sup = parseSuppressions(code);
    if (sup.file) continue;
    const { results } = await stylelint.lint({ code, codeFilename: abs, config, configBasedir: root, quietDeprecationWarnings: true });
    for (const result of results) {
      for (const w of result.warnings) {
        const line = w.line;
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
  }
  return findings;
}
