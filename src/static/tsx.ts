import fs from "node:fs";
import path from "node:path";
import { Node, Project, ScriptKind, SyntaxKind, type SourceFile } from "ts-morph";
import { fingerprint } from "../core/baseline.js";
import { findRawColors, isArbitraryColorValue, isColorProperty } from "../core/colors.js";
import type { Contract } from "../core/contract.js";
import { parseSuppressions, type Scope, type Suppressions } from "../core/files.js";
import type { Finding } from "../core/types.js";

const COLOR_UTILS = new Set([
  "bg", "text", "border", "border-t", "border-r", "border-b", "border-l", "border-x", "border-y", "border-s", "border-e",
  "fill", "stroke", "from", "via", "to", "ring", "ring-offset", "outline", "decoration", "shadow", "accent", "caret",
  "divide", "placeholder",
]);
const SPACING_UTILS = new Set([
  "p", "px", "py", "pt", "pr", "pb", "pl", "ps", "pe", "m", "mx", "my", "mt", "mr", "mb", "ml", "ms", "me",
  "gap", "gap-x", "gap-y", "space-x", "space-y",
]);
const LENGTH_RE = /^-?(?:\d+|\d*\.\d+)(?:px|rem|em|vh|vw|svh|dvh|%|ch|pt)?$/;
const TW_RE = /(?<![\w\-[])(-?)([a-z][a-z0-9]*(?:-[a-z0-9]+)*)-\[([^\]\s]+)\]/g;
const TW_PROP_RE = /(?<![\w-])\[(color|background|background-color|border-color|fill|stroke|outline-color):([^\]\s]+)\]/g;
const CONTENT_LANDMARKS = new Set(["article", "section", "aside", "dialog", "form", "figure"]);

/** Tiny route-glob matcher for shell `routes` (supports `*` and `**`). */
export function routeMatches(pattern: string, route: string): boolean {
  const re = pattern
    .split(/(\*\*|\*)/)
    .map((part) => (part === "**" ? ".*" : part === "*" ? "[^/]*" : part.replace(/[.+?^${}()|[\]\\]/g, "\\$&")))
    .join("");
  // "/foo/**" also matches "/foo".
  return new RegExp(`^${re}$`).test(route) || (pattern.endsWith("/**") && route === pattern.slice(0, -3));
}

/** Map a page source file to its URL route (Next app/pages router, Expo Router); undefined if not a page. */
export function pageRoute(rel: string, framework: string): string | undefined {
  const app = /(?:^|\/)app\/((?:.+\/)?)page\.[cm]?[jt]sx?$/.exec(rel);
  if (app && framework !== "expo") return normalizeRoute(app[1] ?? "");
  const pages = /(?:^|\/)pages\/(.+)\.[cm]?[jt]sx?$/.exec(rel);
  if (pages && framework !== "expo") {
    const p = pages[1] ?? "";
    if (p.startsWith("api/") || /^_(app|document|error)$/.test(p)) return undefined;
    return normalizeRoute(p.replace(/(^|\/)index$/, ""));
  }
  const expo = /(?:^|\/)app\/(.+)\.[cm]?[jt]sx?$/.exec(rel);
  if (expo && framework === "expo") {
    const p = expo[1] ?? "";
    if (/(^|\/)(_layout|\+[a-z-]+)$/.test(p)) return undefined;
    return normalizeRoute(p.replace(/(^|\/)index$/, ""));
  }
  return undefined;
}

function normalizeRoute(p: string): string {
  const segs = p.split("/").filter((s) => s && !/^\(.*\)$/.test(s) && !s.startsWith("@"));
  return "/" + segs.join("/");
}

function literalText(node: Node): string | undefined {
  if (Node.isStringLiteral(node) || Node.isNoSubstitutionTemplateLiteral(node)) return node.getLiteralText();
  if (Node.isTemplateHead(node) || Node.isTemplateMiddle(node) || Node.isTemplateTail(node)) return node.getLiteralText();
  return undefined;
}

function tagName(node: Node): string | undefined {
  if (Node.isJsxElement(node)) return node.getOpeningElement().getTagNameNode().getText();
  if (Node.isJsxSelfClosingElement(node) || Node.isJsxOpeningElement(node)) return node.getTagNameNode().getText();
  return undefined;
}

function hasAttr(node: Node, name: string): boolean {
  const el = Node.isJsxElement(node) ? node.getOpeningElement() : node;
  if (!Node.isJsxSelfClosingElement(el) && !Node.isJsxOpeningElement(el)) return false;
  return el.getAttributes().some((a) => Node.isJsxAttribute(a) && a.getNameNode().getText() === name);
}

function attrString(node: Node, name: string): string | undefined {
  const el = Node.isJsxElement(node) ? node.getOpeningElement() : node;
  if (!Node.isJsxSelfClosingElement(el) && !Node.isJsxOpeningElement(el)) return undefined;
  for (const a of el.getAttributes()) {
    if (Node.isJsxAttribute(a) && a.getNameNode().getText() === name) {
      const init = a.getInitializer();
      if (init && Node.isStringLiteral(init)) return init.getLiteralText();
    }
  }
  return undefined;
}

function declName(node: Node): string | undefined {
  if (Node.isFunctionDeclaration(node) || Node.isClassDeclaration(node)) return node.getName();
  if (Node.isVariableDeclaration(node) || Node.isMethodDeclaration(node)) return node.getName();
  return undefined;
}

function inArtSlot(node: Node, artComponents: Set<string>): boolean {
  for (const anc of [node, ...node.getAncestors()]) {
    const t = tagName(anc);
    if (t && (artComponents.has(t) || hasAttr(anc, "data-waypost-art"))) return true;
    const d = declName(anc);
    if (d && artComponents.has(d)) return true;
  }
  return false;
}

interface Ctx {
  rel: string;
  sf: SourceFile;
  sup: Suppressions;
  artComponents: Set<string>;
  findings: Finding[];
}

function push(ctx: Ctx, node: Node, f: Omit<Finding, "path" | "line">, pos?: number): void {
  const line = pos !== undefined ? ctx.sf.getLineAndColumnAtPos(pos).line : node.getStartLineNumber();
  if (ctx.sup.isSuppressed(line, f.code)) return;
  if (inArtSlot(node, ctx.artComponents)) return;
  ctx.findings.push({ ...f, path: ctx.rel, line });
}

function checkStyleObject(ctx: Ctx, obj: Node, code: "tsx_inline_style_color" | "rn_stylesheet_color", trail: string[]): void {
  if (!Node.isObjectLiteralExpression(obj)) return;
  for (const prop of obj.getProperties()) {
    if (!Node.isPropertyAssignment(prop)) continue;
    const key = prop.getName().replace(/^['"`]|['"`]$/g, "");
    const init = prop.getInitializer();
    if (!init) continue;
    if (Node.isObjectLiteralExpression(init)) {
      checkStyleObject(ctx, init, code, [...trail, key]);
      continue;
    }
    const literals = [init, ...init.getDescendants()].filter((n) => literalText(n) !== undefined);
    for (const lit of literals) {
      const text = literalText(lit) ?? "";
      for (const hit of findRawColors(text, isColorProperty(key))) {
        const where = code === "rn_stylesheet_color" ? `StyleSheet.create ${[...trail, key].join(".")}` : `style={{ ${key} }}`;
        push(ctx, lit, {
          code,
          severity: "error",
          ratchetable: true,
          message: `Hard-coded color ${hit.value} in ${where}. Use a theme token (CSS var or theme object from tokens.sources) or mark the component as an art slot.`,
          fingerprint: fingerprint(code, ctx.rel, `${[...trail, key].join(".")}:${hit.value}`),
        });
      }
    }
  }
}

function checkTailwind(ctx: Ctx, node: Node): void {
  const text = literalText(node);
  if (!text || !text.includes("[")) return;
  const base = node.getStart() + 1;
  for (const m of text.matchAll(TW_PROP_RE)) {
    const token = m[0];
    push(
      ctx,
      node,
      {
        code: "tw_arbitrary_color",
        severity: "error",
        ratchetable: true,
        message: `Tailwind arbitrary property ${token} hard-codes a color. Use a theme color utility (e.g. bg-surface) backed by tokens.`,
        fingerprint: fingerprint("tw_arbitrary_color", ctx.rel, token),
      },
      base + (m.index ?? 0),
    );
  }
  for (const m of text.matchAll(TW_RE)) {
    const util = m[2] ?? "";
    const value = m[3] ?? "";
    const token = m[0];
    const pos = base + (m.index ?? 0);
    if (/^var\(/.test(value) || /^--/.test(value)) continue;
    if (COLOR_UTILS.has(util) && isArbitraryColorValue(value)) {
      push(ctx, node, {
        code: "tw_arbitrary_color",
        severity: "error",
        ratchetable: true,
        message: `Tailwind arbitrary color ${token}. Add the color to your token theme and use its utility instead.`,
        fingerprint: fingerprint("tw_arbitrary_color", ctx.rel, token),
      }, pos);
    } else if (util === "text" && (LENGTH_RE.test(value) || value.startsWith("length:") || value.startsWith("clamp("))) {
      push(ctx, node, {
        code: "tw_arbitrary_font_size",
        severity: "warning",
        ratchetable: true,
        message: `Tailwind arbitrary font size ${token}. Prefer a type-scale token (text-sm, text-lg, …).`,
        fingerprint: fingerprint("tw_arbitrary_font_size", ctx.rel, token),
      }, pos);
    } else if (SPACING_UTILS.has(util) && (LENGTH_RE.test(value) || value.startsWith("calc("))) {
      push(ctx, node, {
        code: "tw_arbitrary_spacing",
        severity: "warning",
        ratchetable: true,
        message: `Tailwind arbitrary spacing ${token}. Prefer the spacing scale (p-4, gap-6, …) or a spacing token.`,
        fingerprint: fingerprint("tw_arbitrary_spacing", ctx.rel, token),
      }, pos);
    }
  }
}

function shellList(contract: Contract): string {
  const files = contract.shells.map((s) => s.file);
  return files.length > 3 ? `${files.slice(0, 3).join(", ")}, +${files.length - 3} more` : files.join(", ");
}

function checkShellChrome(ctx: Ctx, node: Node, contract: Contract, route: string): void {
  const isEl = Node.isJsxElement(node) || Node.isJsxSelfClosingElement(node);
  if (!isEl) return;
  const tag = tagName(node) ?? "";
  const role = attrString(node, "role");
  const chrome = tag === "header" || tag === "nav" || role === "banner" || role === "navigation";
  if (chrome) {
    if (hasAttr(node, "data-waypost-allow")) return;
    // HTML-AAM: a <header> inside <main> is page content, not the banner landmark.
    const scoped = node.getAncestors().some((a) => {
      const t = tagName(a);
      return Node.isJsxElement(a) && t !== undefined && (CONTENT_LANDMARKS.has(t) || (t === "main" && tag === "header"));
    });
    if (scoped) return;
    const what = role && tag !== "header" && tag !== "nav" ? `role="${role}"` : `<${tag}>`;
    push(ctx, node, {
      code: "shell_chrome_outside_shell",
      severity: "error",
      ratchetable: true,
      message: `Page route ${route} renders top-level ${what} chrome outside the registered shells (${shellList(contract)}). Move it into a shell, scope it inside <article>/<section>, or add data-waypost-allow.`,
      fingerprint: fingerprint("shell_chrome_outside_shell", ctx.rel, what),
    });
    return;
  }
  if (tag === "h1") {
    const owner = contract.shells.find((s) => s.owns_heading && s.routes.some((p) => routeMatches(p, route)));
    if (owner && !hasAttr(node, "data-waypost-allow")) {
      push(ctx, node, {
        code: "shell_duplicate_heading",
        severity: "warning",
        ratchetable: true,
        message: `Page route ${route} renders an <h1>, but shell "${owner.id}" owns the page heading. Pass the title to the shell instead.`,
        fingerprint: fingerprint("shell_duplicate_heading", ctx.rel, "h1"),
      });
    }
  }
}

export function checkScripts(root: string, scope: Scope, contract: Contract): Finding[] {
  const project = new Project({
    useInMemoryFileSystem: true,
    skipFileDependencyResolution: true,
    compilerOptions: { allowJs: true, jsx: 1 /* preserve */ },
  });
  const shellFiles = new Set(contract.shells.map((s) => s.file.replace(/^\.\//, "")));
  const findings: Finding[] = [];
  for (const rel of scope.scriptFiles) {
    if (scope.artFiles.has(rel)) continue;
    const isToken = scope.tokenFiles.has(rel);
    const route = contract.shells.length && !shellFiles.has(rel) ? pageRoute(rel, contract.framework) : undefined;
    if (isToken && route === undefined) continue;
    const text = fs.readFileSync(path.join(root, rel), "utf8");
    const sup = parseSuppressions(text);
    if (sup.file) continue;
    const ext = path.extname(rel);
    const kind = /^\.(ts|mts|cts)$/.test(ext) ? ScriptKind.TS : ScriptKind.TSX;
    const sf = project.createSourceFile(`/${rel}`, text, { overwrite: true, scriptKind: kind });
    const ctx: Ctx = { rel, sf, sup, artComponents: scope.artComponents, findings };
    sf.forEachDescendant((node) => {
      if (!isToken) {
        if (Node.isJsxAttribute(node) && node.getNameNode().getText() === "style") {
          const init = node.getInitializer();
          if (init && Node.isJsxExpression(init)) {
            const expr = init.getExpression();
            if (expr) checkStyleObject(ctx, expr, "tsx_inline_style_color", []);
          }
        } else if (Node.isCallExpression(node) && /(^|\.)StyleSheet\.create$/.test(node.getExpression().getText())) {
          const arg = node.getArguments()[0];
          if (arg) checkStyleObject(ctx, arg, "rn_stylesheet_color", []);
        } else if (
          node.getKind() === SyntaxKind.StringLiteral ||
          node.getKind() === SyntaxKind.NoSubstitutionTemplateLiteral ||
          Node.isTemplateHead(node) ||
          Node.isTemplateMiddle(node) ||
          Node.isTemplateTail(node)
        ) {
          checkTailwind(ctx, node);
        }
      }
      if (route !== undefined) checkShellChrome(ctx, node, contract, route);
    });
    project.removeSourceFile(sf);
  }
  return findings;
}
