import fs from "node:fs";
import path from "node:path";
import { Node, Project, ScriptKind, type SourceFile } from "ts-morph";
import { fingerprint } from "../core/baseline.js";
import { arbitraryColorHits, findRawColors, isColorProperty } from "../core/colors.js";
import type { Contract } from "../core/contract.js";
import { looksGenerated, parseSuppressions, type Scope, type Suppressions } from "../core/files.js";
import { fileRoute } from "../core/routes.js";
import { frameworkForFile } from "../core/workspace.js";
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
const TW_PROP_RE = /(?<![\w-])\[(--[\w-]+|[a-z][a-z-]*):([^\]\s]+)\]/g;
/** Class-name helpers whose (string) arguments are Tailwind class lists. */
const CLASS_HELPERS = new Set(["clsx", "cn", "cva", "cx", "twMerge", "twJoin", "classNames", "classnames", "tv"]);
const CLASS_ATTRS = new Set(["className", "class", "tw"]);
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
  if (framework === "expo") return fileRoute(rel, "expo-router");
  return fileRoute(rel, "next-app") ?? fileRoute(rel, "next-pages");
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
  /** Dedupe keys for literals reachable through several paths (shared consts, nested helpers). */
  reported: Set<string>;
}

function push(ctx: Ctx, node: Node, f: Omit<Finding, "path" | "line">, pos?: number): void {
  const line = pos !== undefined ? ctx.sf.getLineAndColumnAtPos(pos).line : node.getStartLineNumber();
  if (ctx.sup.isSuppressed(line, f.code)) return;
  if (inArtSlot(node, ctx.artComponents)) return;
  ctx.findings.push({ ...f, path: ctx.rel, line });
}

function unwrapExpr(node: Node | undefined): Node | undefined {
  let n = node;
  for (let i = 0; n && i < 8; i++) {
    if (Node.isParenthesizedExpression(n) || Node.isAsExpression(n) || Node.isSatisfiesExpression(n) || Node.isTypeAssertion(n) || Node.isNonNullExpression(n))
      n = n.getExpression();
    else break;
  }
  return n;
}

/**
 * Conservative lexical lookup of a `const NAME = <init>` visible from `id` (enclosing blocks, then the file).
 * Only `const` bindings are followed (never `let`/`var`/params, which may be reassigned).
 */
function resolveConst(id: Node): Node | undefined {
  if (!Node.isIdentifier(id)) return undefined;
  const name = id.getText();
  for (let n: Node | undefined = id.getParent(); n; n = n.getParent()) {
    if (!Node.isBlock(n) && !Node.isSourceFile(n) && !Node.isModuleBlock(n)) continue;
    for (const st of n.getStatements()) {
      if (!Node.isVariableStatement(st) || st.getDeclarationKind() !== "const") continue;
      for (const d of st.getDeclarations()) {
        if (Node.isIdentifier(d.getNameNode()) && d.getName() === name) return unwrapExpr(d.getInitializer());
      }
    }
  }
  return undefined;
}

/** Resolve an expression to a style object literal (directly, or via a local `const`). */
function resolveObject(expr: Node | undefined, seen: Set<Node>): Node | undefined {
  const e = unwrapExpr(expr);
  if (!e) return undefined;
  if (Node.isObjectLiteralExpression(e)) return e;
  if (Node.isIdentifier(e)) {
    const init = resolveConst(e);
    if (init && !seen.has(init)) {
      seen.add(init);
      return Node.isObjectLiteralExpression(init) ? init : undefined;
    }
  }
  return undefined;
}

function checkStyleObject(
  ctx: Ctx,
  obj: Node,
  code: "tsx_inline_style_color" | "rn_stylesheet_color",
  trail: string[],
  seen: Set<Node> = new Set([obj]),
): void {
  if (!Node.isObjectLiteralExpression(obj)) return;
  for (const prop of obj.getProperties()) {
    // `{ ...base }`: spread a local const style object.
    if (Node.isSpreadAssignment(prop)) {
      const target = resolveObject(prop.getExpression(), seen);
      if (target) checkStyleObject(ctx, target, code, trail, seen);
      continue;
    }
    if (!Node.isPropertyAssignment(prop)) continue;
    const key = prop.getName().replace(/^['"`]|['"`]$/g, "");
    const init = unwrapExpr(prop.getInitializer());
    if (!init) continue;
    const nested = resolveObject(init, seen);
    if (nested) {
      checkStyleObject(ctx, nested, code, [...trail, key], seen);
      continue;
    }
    // `color: BRAND` where `const BRAND = "#f00"`.
    const valueNode = Node.isIdentifier(init) ? (resolveConst(init) ?? init) : init;
    const literals = [valueNode, ...valueNode.getDescendants()].filter((n) => literalText(n) !== undefined);
    for (const lit of literals) {
      const text = literalText(lit) ?? "";
      for (const hit of findRawColors(text, isColorProperty(key))) {
        const where = code === "rn_stylesheet_color" ? `StyleSheet.create ${[...trail, key].join(".")}` : `style={{ ${key} }}`;
        const dedupe = `${code}\u0000${lit.getPos()}\u0000${hit.value}`;
        if (ctx.reported.has(dedupe)) continue;
        ctx.reported.add(dedupe);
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

/** Object literals inside a style expression: `{…}`, `[styles.a, {…}]`, `cond && {…}`, `a ? {…} : {…}`, local `const` objects. */
function styleObjects(expr: Node, depth = 0, seen: Set<Node> = new Set()): Node[] {
  if (depth > 6) return [];
  const e = unwrapExpr(expr);
  if (!e) return [];
  if (Node.isObjectLiteralExpression(e)) return [e];
  if (Node.isIdentifier(e)) {
    const obj = resolveObject(e, seen);
    return obj ? [obj] : [];
  }
  if (Node.isArrayLiteralExpression(e)) return e.getElements().flatMap((x) => styleObjects(Node.isSpreadElement(x) ? x.getExpression() : x, depth + 1, seen));
  if (Node.isConditionalExpression(e)) return [...styleObjects(e.getWhenTrue(), depth + 1, seen), ...styleObjects(e.getWhenFalse(), depth + 1, seen)];
  if (Node.isBinaryExpression(e)) return [...styleObjects(e.getLeft(), depth + 1, seen), ...styleObjects(e.getRight(), depth + 1, seen)];
  return [];
}

/** Literal nodes that hold class lists: strings/templates under a className expression, resolving local consts. */
function classLiterals(expr: Node | undefined, out: Node[], seen: Set<Node>, depth = 0): void {
  if (!expr || depth > 4 || seen.has(expr)) return;
  seen.add(expr);
  for (const n of [expr, ...expr.getDescendants()]) {
    if (literalText(n) !== undefined) out.push(n);
    else if (Node.isIdentifier(n)) {
      // Skip property names / callee names; follow value identifiers to local consts.
      const parent = n.getParent();
      if (parent && (Node.isPropertyAccessExpression(parent) && parent.getNameNode() === n)) continue;
      if (parent && Node.isPropertyAssignment(parent) && parent.getNameNode() === n) continue;
      if (parent && Node.isCallExpression(parent) && parent.getExpression() === n) continue;
      const init = resolveConst(n);
      if (init) classLiterals(init, out, seen, depth + 1);
    }
  }
}

function calleeName(call: Node): string | undefined {
  if (!Node.isCallExpression(call)) return undefined;
  const e = call.getExpression();
  if (Node.isIdentifier(e)) return e.getText();
  if (Node.isPropertyAccessExpression(e)) return e.getName();
  return undefined;
}

function checkTailwind(ctx: Ctx, node: Node): void {
  const text = literalText(node);
  if (!text || !text.includes("[")) return;
  const base = node.getStart() + 1;
  for (const m of text.matchAll(TW_PROP_RE)) {
    const token = m[0];
    const prop = m[1] ?? "";
    // Token-backed arbitrary properties (`[color:var(--brand)]`) are fine; only raw literals are findings.
    if (!isColorProperty(prop) || !arbitraryColorHits(m[2] ?? "", prop).length) continue;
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
    if (COLOR_UTILS.has(util) && arbitraryColorHits(value).length) {
      push(ctx, node, {
        code: "tw_arbitrary_color",
        severity: "error",
        ratchetable: true,
        message: `Tailwind arbitrary color ${token}. Add the color to your token theme and use its utility instead.`,
        fingerprint: fingerprint("tw_arbitrary_color", ctx.rel, token),
      }, pos);
    } else if (/^var\(/.test(value) || /^--/.test(value)) {
      continue;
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
    const framework = frameworkForFile(root, rel, contract.framework);
    // React Native has no HTML <header>/<nav> landmarks: shell chrome checks are web-only.
    const route =
      contract.shells.length && !shellFiles.has(rel) && framework !== "expo" ? pageRoute(rel, framework) : undefined;
    if (isToken && route === undefined) continue;
    let text: string;
    try {
      text = fs.readFileSync(path.join(root, rel), "utf8");
    } catch (err) {
      findings.push({ code: "tsx_parse_error", severity: "warning", message: `Could not read ${rel}: ${(err as Error).message}`, path: rel });
      continue;
    }
    if (looksGenerated(text)) continue;
    const sup = parseSuppressions(text);
    if (sup.file) continue;
    const ext = path.extname(rel);
    const kind = /^\.(ts|mts|cts)$/.test(ext) ? ScriptKind.TS : ScriptKind.TSX;
    let sf: SourceFile;
    try {
      sf = project.createSourceFile(`/${rel}`, text, { overwrite: true, scriptKind: kind });
    } catch (err) {
      findings.push({ code: "tsx_parse_error", severity: "warning", message: `Could not parse ${rel}: ${(err as Error).message.split("\n")[0]}`, path: rel });
      continue;
    }
    const parseDiagnostics = (sf.compilerNode as unknown as { parseDiagnostics?: Array<{ start?: number; messageText: unknown }> }).parseDiagnostics ?? [];
    if (parseDiagnostics.length) {
      const d = parseDiagnostics[0]!;
      const msg = typeof d.messageText === "string" ? d.messageText : String((d.messageText as { messageText?: string })?.messageText ?? "syntax error");
      findings.push({
        code: "tsx_parse_error",
        severity: "warning",
        message: `Syntax error in ${rel} (${parseDiagnostics.length} problem(s), e.g. "${msg}"); results for this file may be incomplete.`,
        path: rel,
        ...(d.start !== undefined ? { line: sf.getLineAndColumnAtPos(d.start).line } : {}),
      });
    }
    const ctx: Ctx = { rel, sf, sup, artComponents: scope.artComponents, findings, reported: new Set() };
    const twSeen = new Set<Node>();
    const twLiterals: Node[] = [];
    try {
      sf.forEachDescendant((node) => {
        if (!isToken) {
          if (Node.isJsxAttribute(node) && node.getNameNode().getText() === "style") {
            const init = node.getInitializer();
            if (init && Node.isJsxExpression(init)) {
              const expr = init.getExpression();
              if (expr) for (const obj of styleObjects(expr)) checkStyleObject(ctx, obj, "tsx_inline_style_color", []);
            }
          } else if (Node.isCallExpression(node) && /(^|\.)StyleSheet\.create$/.test(node.getExpression().getText())) {
            const arg = resolveObject(node.getArguments()[0], new Set());
            if (arg) checkStyleObject(ctx, arg, "rn_stylesheet_color", []);
          }
          // Tailwind: only class lists — JSX className/class attributes and class-name helpers. Prose strings never count.
          if (Node.isJsxAttribute(node) && CLASS_ATTRS.has(node.getNameNode().getText())) {
            classLiterals(node.getInitializer(), twLiterals, twSeen);
          } else if (Node.isCallExpression(node) && CLASS_HELPERS.has(calleeName(node) ?? "")) {
            for (const a of node.getArguments()) classLiterals(a, twLiterals, twSeen);
          }
        }
        if (route !== undefined) checkShellChrome(ctx, node, contract, route);
      });
      const twDone = new Set<Node>();
      for (const lit of twLiterals) {
        if (twDone.has(lit)) continue;
        twDone.add(lit);
        checkTailwind(ctx, lit);
      }
    } catch (err) {
      findings.push({ code: "tsx_parse_error", severity: "warning", message: `Could not analyse ${rel}: ${(err as Error).message.split("\n")[0]}`, path: rel });
    }
    project.removeSourceFile(sf);
  }
  return findings;
}
