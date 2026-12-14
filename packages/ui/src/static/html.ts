import fs from "node:fs";
import path from "node:path";
import postcss from "postcss";
import { fingerprint } from "../core/baseline.js";
import { findRawColors } from "../core/colors.js";
import type { Contract } from "../core/contract.js";
import { hasGeneratedMarker, looksGenerated, parseSuppressions, type Scope } from "../core/files.js";
import type { Finding } from "../core/types.js";
import { lintCss, stylelintConfig } from "./css.js";

/** Inline `style="…"` properties checked for raw colors. */
export const INLINE_COLOR_PROPERTIES = new Set(["color", "background", "background-color", "border-color", "fill", "stroke"]);

/** Elements whose content is text, never markup. */
const RAW_TEXT = new Set(["script", "style", "textarea", "title", "iframe", "xmp", "noembed", "noframes"]);
const VOID = new Set(["area", "base", "br", "col", "embed", "hr", "img", "input", "link", "meta", "source", "track", "wbr"]);

const TAG_NAME_RE = /[a-z][^\s/>]*/iy;
const ATTR_RE = /[\s/]*([^\s/>=]+)(?:\s*=\s*(?:"([^"]*)"|'([^']*)'|([^\s>]+)))?/y;
/** `{{ … }}`, `{% … %}` and `<% … %>` (never spanning a closing tag, so a stray `{{` cannot swallow markup). */
const TEMPLATE_RE = /\{\{(?:(?!<\/|\{\{)[\s\S])*?\}\}|\{%(?:(?!<\/|\{%)[\s\S])*?%\}|<%(?:(?!<\/|<%)[\s\S])*?%>/g;

const blank = (s: string) => s.replace(/[^\r\n]/g, " ");

interface Span {
  start: number;
  end: number;
}

interface InlineStyle extends Span {
  tagStart: number;
}

export interface HtmlScan {
  /** Contents of each `<style>` element. */
  styles: Span[];
  /** Value of each `style` attribute. */
  inline: InlineStyle[];
  /** `<script>` bodies (never analysed). */
  scripts: Span[];
  /** Regions marked as art by `data-waypost-art` or an art-slot element name. */
  art: Span[];
}

/**
 * Minimal HTML tokenizer: just enough to locate `<style>` bodies, `style` attributes and art regions
 * without mistaking comments, scripts or attribute text for markup. An art element covers its subtree
 * only when it is explicitly closed; an omitted or mismatched end tag exempts nothing but the tag itself.
 */
export function scanHtml(text: string, artNames: ReadonlySet<string> = new Set()): HtmlScan {
  const scan: HtmlScan = { styles: [], inline: [], scripts: [], art: [] };
  const open: Array<{ name: string; start: number; art: boolean }> = [];
  let i = 0;
  while ((i = text.indexOf("<", i)) !== -1) {
    const start = i;
    if (text.startsWith("<!--", start)) {
      const end = text.indexOf("-->", start + 2);
      if (end === -1) break;
      i = end + 3;
      continue;
    }
    const closing = text[start + 1] === "/";
    TAG_NAME_RE.lastIndex = start + (closing ? 2 : 1);
    const rawName = TAG_NAME_RE.exec(text)?.[0];
    if (!rawName) {
      i = start + 1; // a bare `<`, doctype or processing instruction
      continue;
    }
    const name = rawName.toLowerCase();
    let pos = TAG_NAME_RE.lastIndex;
    let art = artNames.has(rawName);
    let style: Span | undefined;
    for (;;) {
      ATTR_RE.lastIndex = pos;
      const m = ATTR_RE.exec(text);
      if (!m) {
        const c = /[^\s/]/g;
        c.lastIndex = pos;
        const at = c.exec(text)?.index ?? text.length;
        if (text[at] !== "=") {
          pos = at; // `>` or end of file
          break;
        }
        pos = at + 1; // stray `=`
        continue;
      }
      pos = ATTR_RE.lastIndex;
      const attr = m[1]!.toLowerCase();
      if (attr === "data-waypost-art") art = true;
      const value = m[2] ?? m[3] ?? m[4];
      if (attr === "style" && value !== undefined && !style) {
        const end = pos - (m[4] === undefined ? 1 : 0);
        style = { start: end - value.length, end };
      }
    }
    if (pos >= text.length) break; // unterminated tag: not an element
    const selfClosing = text[pos - 1] === "/";
    i = pos + 1;

    if (closing) {
      const at = open.findLastIndex((e) => e.name === name);
      if (at === -1) continue;
      if (open[at]!.art) scan.art.push({ start: open[at]!.start, end: i });
      open.length = at;
      continue;
    }
    if (style) scan.inline.push({ ...style, tagStart: start });
    if (RAW_TEXT.has(name) && !selfClosing) {
      const close = new RegExp(`</${name}(?=[\\s/>])`, "gi");
      close.lastIndex = i;
      const body = { start: i, end: close.exec(text)?.index ?? text.length };
      if (name === "style") scan.styles.push(body);
      else if (name === "script") scan.scripts.push(body);
      i = body.end;
    } else if (!selfClosing && !VOID.has(name)) open.push({ name, start, art });
    if (art) scan.art.push({ start, end: i });
  }
  return scan;
}

const ENTITIES: Record<string, string> = { quot: '"', apos: "'", amp: "&", lt: "<", gt: ">", num: "#", nbsp: " " };

/** Decode the character references that matter in a `style` attribute; never adds or removes a newline. */
function decodeEntities(value: string): string {
  return value.replace(/&(?:#x([0-9a-f]{1,6})|#(\d{1,7})|([a-z]+));/gi, (all, hex?: string, dec?: string, named?: string) => {
    if (named) return Object.hasOwn(ENTITIES, named) ? ENTITIES[named]! : all;
    const cp = hex ? parseInt(hex, 16) : Number(dec);
    if (cp > 0x10ffff) return all;
    return cp < 32 ? " " : String.fromCodePoint(cp);
  });
}

/** `<style>` blocks (through the CSS checker) and inline `style` colors of every in-scope HTML file. */
export async function checkHtml(root: string, scope: Scope, contract: Contract): Promise<Finding[]> {
  const config = stylelintConfig(contract);
  const findings: Finding[] = [];
  for (const rel of scope.htmlFiles) {
    if (scope.tokenFiles.has(rel) || scope.artFiles.has(rel)) continue;
    let source: string;
    try {
      source = fs.readFileSync(path.join(root, rel), "utf8");
    } catch (err) {
      findings.push({ code: "css_parse_error", severity: "warning", message: `Could not read HTML: ${(err as Error).message}`, path: rel });
      continue;
    }
    if (hasGeneratedMarker(source)) continue;
    const sup = parseSuppressions(source);
    if (sup.file) continue;
    // Template expressions become same-length blanks: offsets and lines stay true to the file.
    const text = source.replace(TEMPLATE_RE, blank);
    const { styles, inline, scripts, art } = scanHtml(text, scope.artComponents);
    if (minifiedMarkup(text, [...styles, ...scripts])) continue;
    const inArt = (offset: number) => art.some((a) => offset >= a.start && offset < a.end);
    const lineAt = (offset: number) => text.slice(0, offset).split("\n").length;

    for (const s of styles) {
      if (inArt(s.start)) continue;
      const css = text.slice(s.start, s.end).replace(/<!--|-->|<!\[CDATA\[|\]\]>/g, blank); // legacy wrappers
      if (!css.trim() || looksGenerated(withoutDataUris(css))) continue;
      findings.push(...(await lintCss(root, rel, blank(text.slice(0, s.start)) + css, config, sup)));
    }

    for (const s of inline) {
      if (inArt(s.tagStart)) continue;
      const tagLine = lineAt(s.tagStart);
      const firstLine = lineAt(s.start);
      let decls: postcss.Root;
      try {
        decls = postcss.parse(decodeEntities(text.slice(s.start, s.end)));
      } catch (err) {
        const reason = (err as postcss.CssSyntaxError).reason ?? (err as Error).message;
        findings.push({ code: "css_parse_error", severity: "warning", message: `Could not parse inline style: ${reason}`, path: rel, line: firstLine });
        continue;
      }
      decls.walkDecls((decl) => {
        const prop = decl.prop.toLowerCase();
        if (!INLINE_COLOR_PROPERTIES.has(prop)) return;
        const line = firstLine + (decl.source?.start?.line ?? 1) - 1;
        // HTML has no comments inside a tag, so a suppression above a multi-line tag covers its attributes.
        const code = "html_inline_style_color";
        if (sup.isSuppressed(line, code) || sup.isSuppressed(tagLine, code)) return;
        for (const hit of findRawColors(decl.value, true)) {
          findings.push({
            code,
            severity: "error",
            ratchetable: true,
            message: `Hard-coded color ${hit.value} in style="${prop}". Use a token (var(--…)) from tokens.sources, or mark the element with data-waypost-art if it is bespoke art.`,
            path: rel,
            line,
            fingerprint: fingerprint(code, rel, `${prop}:${hit.value}`),
          });
        }
      });
    }
  }
  return findings;
}

/** Embedded fonts and images make hand-written pages look minified. */
const withoutDataUris = (s: string) => s.replace(/\bdata:[^"')\s]+/g, "data:");

/** Minified page? Judged on markup alone: an inlined library must not hide a hand-written page. */
function minifiedMarkup(text: string, bodies: Span[]): boolean {
  let markup = "";
  let at = 0;
  for (const b of bodies.sort((x, y) => x.start - y.start)) {
    markup += text.slice(at, b.start);
    at = b.end;
  }
  markup += text.slice(at);
  return looksGenerated(withoutDataUris(markup));
}

const SAMPLE = 5;

/** One bounded, informational notice for UI files `static` cannot read, so a pass is never mistaken for coverage. */
export function unsupportedFiles(scope: Scope): Finding[] {
  const files = scope.unsupportedFiles.filter((f) => !scope.tokenFiles.has(f) && !scope.artFiles.has(f));
  if (!files.length) return [];
  const more = files.length > SAMPLE ? `, +${files.length - SAMPLE} more` : "";
  return [
    {
      code: "static_unsupported_files",
      severity: "info",
      message: `${files.length} .vue/.svelte file(s) were NOT checked (unsupported by static): ${files.slice(0, SAMPLE).join(", ")}${more}. Cover them with \`waypost-ui probe\` and a framework linter.`,
    },
  ];
}
