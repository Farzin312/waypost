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
}

/**
 * Find raw color literals in a CSS value using postcss-value-parser.
 * `var(--x)` fallbacks are inspected too (a raw fallback is still a raw color).
 * Named colors are only considered when `allowNamed` is true (i.e. the property is color-bearing).
 */
export function findRawColors(value: string, allowNamed: boolean): ColorHit[] {
  const hits: ColorHit[] = [];
  let parsed: valueParser.ParsedValue;
  try {
    parsed = valueParser(value);
  } catch {
    return hits;
  }
  parsed.walk((node) => {
    if (node.type === "function") {
      const name = node.value.toLowerCase();
      if (COLOR_FUNCTIONS.has(name)) {
        // `color(...)` with only var() args, or rgb(var(--x)) channel tokens, are token-driven: allow.
        const inner = valueParser.stringify(node.nodes);
        if (/^\s*var\(--[^)]+\)\s*(?:\/\s*[\d.]+%?\s*)?$/i.test(inner)) return false;
        hits.push({ value: valueParser.stringify(node).replace(/\s+/g, " ").toLowerCase(), kind: "function" });
        return false;
      }
      if (name === "url") return false;
      return undefined;
    }
    if (node.type === "word") {
      const w = node.value;
      if (HEX_RE.test(w)) hits.push({ value: w.toLowerCase(), kind: "hex" });
      else if (allowNamed && NAMED_COLORS.has(w.toLowerCase())) hits.push({ value: w.toLowerCase(), kind: "named" });
    }
    return undefined;
  });
  return hits;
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

/** Classify a Tailwind arbitrary value (the text inside `[...]`). */
export function isArbitraryColorValue(v: string): boolean {
  const s = v.replace(/^color:/i, "");
  return HEX_RE.test(s) || /^(rgba?|hsla?|hwb|lab|lch|oklab|oklch|color)\(/i.test(s);
}
