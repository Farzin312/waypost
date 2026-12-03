import valueParser from "postcss-value-parser";

/** CSS Color Module Level 4 named colors (excluding `transparent` / `currentcolor`). */
export const NAMED_COLORS = new Set(
  (
    "aliceblue antiquewhite aqua aquamarine azure beige bisque black blanchedalmond blue blueviolet brown burlywood " +
    "cadetblue chartreuse chocolate coral cornflowerblue cornsilk crimson cyan darkblue darkcyan darkgoldenrod darkgray " +
    "darkgreen darkgrey darkkhaki darkmagenta darkolivegreen darkorange darkorchid darkred darksalmon darkseagreen " +
    "darkslateblue darkslategray darkslategrey darkturquoise darkviolet deeppink deepskyblue dimgray dimgrey dodgerblue " +
    "firebrick floralwhite forestgreen fuchsia gainsboro ghostwhite gold goldenrod gray green greenyellow grey honeydew " +
    "hotpink indianred indigo ivory khaki lavender lavenderblush lawngreen lemonchiffon lightblue lightcoral lightcyan " +
    "lightgoldenrodyellow lightgray lightgreen lightgrey lightpink lightsalmon lightseagreen lightskyblue lightslategray " +
    "lightslategrey lightsteelblue lightyellow lime limegreen linen magenta maroon mediumaquamarine mediumblue " +
    "mediumorchid mediumpurple mediumseagreen mediumslateblue mediumspringgreen mediumturquoise mediumvioletred " +
    "midnightblue mintcream mistyrose moccasin navajowhite navy oldlace olive olivedrab orange orangered orchid " +
    "palegoldenrod palegreen paleturquoise palevioletred papayawhip peachpuff peru pink plum powderblue purple " +
    "rebeccapurple red rosybrown royalblue saddlebrown salmon sandybrown seagreen seashell sienna silver skyblue " +
    "slateblue slategray slategrey snow springgreen steelblue tan teal thistle tomato turquoise violet wheat white " +
    "whitesmoke yellow yellowgreen"
  ).split(" "),
);

export const COLOR_FUNCTIONS = new Set(["rgb", "rgba", "hsl", "hsla", "hwb", "lab", "lch", "oklab", "oklch", "color"]);
const HEX_RE = /^#(?:[0-9a-f]{3,4}|[0-9a-f]{6}|[0-9a-f]{8})$/i;
const GRADIENT_RE = /^(?:repeating-)?(?:linear|radial|conic)-gradient$/i;

export interface ColorHit {
  /** Normalised literal, e.g. `#fff`, `rgb(0 0 0)`, `oklch(...)`, `red`. */
  value: string;
  kind: "hex" | "function" | "named";
  /** True when the literal sits inside a function (`color-mix()`, `var()` fallback, gradient, `calc()`…). */
  nested: boolean;
}

/** Functions whose arguments are colors by grammar: any named color word inside them IS a color. */
const COLOR_CONTEXT_FUNCTIONS = /^(?:color-mix|light-dark|(?:repeating-)?(?:linear|radial|conic)-gradient|-webkit-(?:linear|radial)-gradient|drop-shadow)$/i;

interface WalkCtx {
  named: boolean;
  nested: boolean;
}

function significant(nodes: valueParser.Node[]): valueParser.Node[] {
  return nodes.filter((n) => n.type !== "space" && n.type !== "comment" && !(n.type === "div" && n.value === ","));
}

/**
 * Find raw color literals in a CSS value by classifying the postcss-value-parser AST.
 * - hex / color functions (`rgb()`, `oklch()`, `color()`…) are always raw unless their channels are tokens
 *   (`rgba(var(--rgb), .5)`, `color(display-p3 var(--p3) / .5)`, relative `oklch(from var(--x) l c h)`);
 * - named colors count where the grammar makes them colors: color-bearing properties (`allowNamed`),
 *   and ANY position inside `color-mix()`, gradients, `light-dark()` or a relative-color origin;
 * - `var(--x, <fallback>)` fallbacks are inspected (a raw fallback is still a raw color).
 */
export function findRawColors(value: string, allowNamed: boolean): ColorHit[] {
  const hits: ColorHit[] = [];
  let parsed: valueParser.ParsedValue;
  try {
    parsed = valueParser(value);
  } catch {
    return hits;
  }
  const visit = (nodes: valueParser.Node[], ctx: WalkCtx): void => {
    for (const node of nodes) {
      if (node.type === "word") {
        const w = node.value;
        if (HEX_RE.test(w)) hits.push({ value: w.toLowerCase(), kind: "hex", nested: ctx.nested });
        else if (ctx.named && NAMED_COLORS.has(w.toLowerCase())) hits.push({ value: w.toLowerCase(), kind: "named", nested: ctx.nested });
        continue;
      }
      if (node.type !== "function") continue;
      const name = node.value.toLowerCase();
      if (name === "url" || name === "") {
        if (name === "") visit(node.nodes, ctx); // plain parentheses
        continue;
      }
      if (COLOR_FUNCTIONS.has(name)) {
        const args = significant(node.nodes);
        // Relative color syntax: only the origin color can be raw; channel keywords (l c h, r g b) are not literals.
        if (args[0]?.type === "word" && args[0].value.toLowerCase() === "from") {
          if (args[1]) visit([args[1]], { named: true, nested: true });
          continue;
        }
        if (isTokenDrivenChannels(name, args)) continue;
        hits.push({ value: valueParser.stringify(node).replace(/\s+/g, " ").toLowerCase(), kind: "function", nested: ctx.nested });
        continue;
      }
      if (name === "var" || name === "env") {
        // Only the fallback (after the first comma) can carry a literal.
        const comma = node.nodes.findIndex((n) => n.type === "div" && n.value === ",");
        if (comma !== -1) visit(node.nodes.slice(comma + 1), { named: ctx.named, nested: true });
        continue;
      }
      // `color-mix(in oklch, var(--a) 40%, red)`: `oklch` here is a color-space keyword (a word, never a hit),
      // and every named word is a color by grammar.
      if (COLOR_CONTEXT_FUNCTIONS.test(name)) {
        visit(node.nodes, { named: true, nested: true });
        continue;
      }
      visit(node.nodes, { named: ctx.named, nested: true });
    }
  };
  visit(parsed.nodes, { named: allowNamed, nested: false });
  return hits;
}

const NUMERIC_RE = /^[+-]?(?:\d+\.?\d*|\.\d+)(?:e[+-]?\d+)?(?:%|deg|rad|grad|turn)?$/i;
/** Predefined / custom color spaces accepted as the first argument of `color()`. */
const COLOR_SPACE_RE = /^(?:srgb|srgb-linear|display-p3|display-p3-linear|a98-rgb|prophoto-rgb|rec2020|xyz|xyz-d50|xyz-d65|--[\w-]+)$/i;

/**
 * A color function whose channels come from custom properties: at least one `var()`/`env()`
 * argument and at most one numeric literal (the alpha), e.g. `rgba(var(--rgb), 0.5)` or
 * `color(display-p3 var(--p3) / .5)` (the leading color-space ident of `color()` is not a channel).
 */
function isTokenDrivenChannels(fn: string, args: valueParser.Node[]): boolean {
  let rest = args;
  if (fn === "color" && rest[0]?.type === "word" && COLOR_SPACE_RE.test(rest[0].value)) rest = rest.slice(1);
  let vars = 0;
  let numbers = 0;
  for (const a of rest) {
    if (a.type === "function" && /^(var|env)$/i.test(a.value)) vars++;
    else if (a.type === "div" && a.value === "/") continue;
    else if (a.type === "word" && NUMERIC_RE.test(a.value)) numbers++;
    else if (a.type === "word" && a.value.toLowerCase() === "none") continue;
    else if (a.type === "function" && /^(calc|min|max|clamp)$/i.test(a.value)) numbers++;
    else return false;
  }
  return vars > 0 && numbers <= 1;
}

export function findGradients(value: string): string[] {
  const out: string[] = [];
  try {
    valueParser(value).walk((node) => {
      if (node.type === "function" && GRADIENT_RE.test(node.value)) out.push(node.value.toLowerCase());
    });
  } catch {
    /* ignore unparsable values */
  }
  return out;
}

/** Properties (CSS kebab-case or JS camelCase) that carry colors, where named colors count as raw. */
export function isColorProperty(prop: string): boolean {
  const p = prop.toLowerCase().replace(/-/g, "");
  return (
    /color$/.test(p) ||
    /^(fill|stroke|background|border(top|right|bottom|left|block|inline)?|outline|boxshadow|textshadow|shadow|tint|caret|accent|columnrule|textdecoration)$/.test(
      p,
    ) ||
    p.startsWith("--")
  );
}

/** Decode a Tailwind arbitrary value (`_` is a space, `\\_` a literal underscore). */
export function decodeArbitrary(v: string): string {
  return v.replace(/\\_/g, "\u0000").replace(/_/g, " ").replace(/\u0000/g, "_");
}

/**
 * Raw color literals inside a Tailwind arbitrary value (`[#f00]`, `[color:var(--x)]`,
 * `[color-mix(in_srgb,#f00_50%,var(--x))]`). Token-backed values (`var(--brand)`) yield nothing.
 */
export function arbitraryColorHits(v: string, prop?: string): ColorHit[] {
  const value = decodeArbitrary(v.replace(/^color:/i, ""));
  const single = !/\s/.test(value.trim());
  return findRawColors(value, prop ? isColorProperty(prop) : single);
}

/** Classify a Tailwind arbitrary value (the text inside `[...]`). */
export function isArbitraryColorValue(v: string): boolean {
  return arbitraryColorHits(v).length > 0;
}
