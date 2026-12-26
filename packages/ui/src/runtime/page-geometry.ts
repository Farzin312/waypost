interface GeometryResult {
  docOverflow: { scrollWidth: number; innerWidth: number; offenders: string[] } | null;
  clipped: Array<{ desc: string; axis: string; scroll: number; client: number }>;
  overlaps: Array<{ a: string; b: string; w: number; h: number }>;
  smallTargets: Array<{ desc: string; w: number; h: number }>;
  census: { colors: string[]; fontSizes: string[]; radii: string[]; sampled: number };
  /** Total element count in the document (runtime scale budget). */
  domNodes: number;
  /** Largest repeated sibling groups (tag + first class) — usually the unpaginated list/map. */
  domHotspots: string[];
}

/** Runs inside the page (serialised by Playwright) — must be self-contained. */
export function pageGeometry(args: { artSelectors: string[]; minTarget: number; viewportWidth: number }): GeometryResult {
  const art = args.artSelectors.length ? ["[data-waypost-art]", ...args.artSelectors].join(",") : "[data-waypost-art]";
  const inArt = (el: Element) => {
    try {
      return Boolean(el.closest(art));
    } catch {
      return Boolean(el.closest("[data-waypost-art]"));
    }
  };
  const describe = (el: Element) => {
    let s = el.tagName.toLowerCase();
    if (el.id) s += `#${el.id}`;
    const cls = typeof el.className === "string" ? el.className.trim().split(/\s+/).filter(Boolean).slice(0, 2) : [];
    if (cls.length) s += "." + cls.join(".");
    const text = (el.getAttribute("aria-label") || (el as HTMLElement).innerText || "").trim().replace(/\s+/g, " ").slice(0, 32);
    return text ? `${s} "${text}"` : s;
  };
  const visible = (el: Element) => {
    const r = el.getBoundingClientRect();
    if (r.width <= 0 || r.height <= 0) return false;
    const cs = getComputedStyle(el);
    return cs.visibility !== "hidden" && cs.display !== "none" && Number(cs.opacity) > 0;
  };

  // 1. Document horizontal overflow.
  // Compare against the configured viewport: mobile emulation may widen the layout viewport to fit overflow.
  const vw = Math.min(window.innerWidth, args.viewportWidth);
  const de = document.documentElement;
  let docOverflow: GeometryResult["docOverflow"] = null;
  if (de.scrollWidth > vw + 1) {
    const offenders: Array<{ el: Element; right: number }> = [];
    for (const el of Array.from(document.body.querySelectorAll("*")).slice(0, 5000)) {
      const r = el.getBoundingClientRect();
      if (r.right > vw + 1 && r.width > 0) offenders.push({ el, right: r.right });
    }
    // Prefer the deepest offenders (they are usually the cause).
    const deepest = offenders.filter((o) => !offenders.some((p) => p.el !== o.el && o.el.contains(p.el)));
    docOverflow = {
      scrollWidth: de.scrollWidth,
      innerWidth: vw,
      offenders: deepest
        .sort((a, b) => b.right - a.right)
        .slice(0, 3)
        .map((o) => `${describe(o.el)} (right edge ${Math.round(o.right)}px)`),
    };
  }

  // 2. Clipped text on headings/buttons/badges.
  const clipped: GeometryResult["clipped"] = [];
  const clipSel = "h1,h2,h3,h4,h5,h6,button,a,label,[role=button],[class*=badge],[class*=chip],[class*=pill],[class*=tag]";
  for (const el of Array.from(document.querySelectorAll(clipSel))) {
    if (!visible(el) || inArt(el)) continue;
    const cs = getComputedStyle(el);
    const clipsX = /hidden|clip|scroll|auto/.test(cs.overflowX) || cs.textOverflow === "ellipsis";
    const clipsY = /hidden|clip/.test(cs.overflowY);
    if (clipsX && el.scrollWidth > el.clientWidth + 2) clipped.push({ desc: describe(el), axis: "x", scroll: el.scrollWidth, client: el.clientWidth });
    else if (clipsY && el.scrollHeight > el.clientHeight + 2) clipped.push({ desc: describe(el), axis: "y", scroll: el.scrollHeight, client: el.clientHeight });
  }

  // 3/4. Interactive controls: sibling overlap + target size.
  const interactiveSel =
    "a[href],button,input:not([type=hidden]),select,textarea,summary,[role=button],[role=link],[role=checkbox],[role=tab],[role=menuitem],[role=switch]";
  const controls = Array.from(document.querySelectorAll(interactiveSel))
    .filter((el) => visible(el) && !inArt(el))
    .slice(0, 400);
  const rects = controls.map((el) => el.getBoundingClientRect());
  const overlaps: GeometryResult["overlaps"] = [];
  const near = (a: Element, b: Element) => {
    const pa = a.parentElement;
    const pb = b.parentElement;
    return pa === pb || pa?.parentElement === pb || pb?.parentElement === pa || (pa?.parentElement && pa.parentElement === pb?.parentElement);
  };
  for (let i = 0; i < controls.length; i++) {
    for (let j = i + 1; j < controls.length; j++) {
      const a = controls[i]!;
      const b = controls[j]!;
      if (a.contains(b) || b.contains(a) || !near(a, b)) continue;
      const ra = rects[i]!;
      const rb = rects[j]!;
      const w = Math.min(ra.right, rb.right) - Math.max(ra.left, rb.left);
      const h = Math.min(ra.bottom, rb.bottom) - Math.max(ra.top, rb.top);
      if (w > 2 && h > 2) overlaps.push({ a: describe(a), b: describe(b), w: Math.round(w), h: Math.round(h) });
    }
  }
  const smallTargets: GeometryResult["smallTargets"] = [];
  controls.forEach((el, i) => {
    const r = rects[i]!;
    const cs = getComputedStyle(el);
    // WCAG 2.5.8 inline exception: links inside running text.
    if (el.tagName === "A" && cs.display === "inline" && el.parentElement) {
      const parentText = (el.parentElement.innerText || "").trim().length;
      if (parentText > ((el as HTMLElement).innerText || "").trim().length + 8) return;
    }
    if (Math.min(r.width, r.height) < args.minTarget - 0.5) smallTargets.push({ desc: describe(el), w: Math.round(r.width), h: Math.round(r.height) });
  });

  // 5. Computed-style census.
  const canvas = document.createElement("canvas");
  canvas.width = canvas.height = 1;
  const ctx = canvas.getContext("2d", { willReadFrequently: true });
  const colorCache = new Map<string, string | null>();
  const norm = (c: string): string | null => {
    if (!c || c === "transparent") return null;
    if (colorCache.has(c)) return colorCache.get(c)!;
    let out: string | null = c;
    if (ctx) {
      ctx.clearRect(0, 0, 1, 1);
      ctx.fillStyle = "#000";
      ctx.fillStyle = c;
      ctx.fillRect(0, 0, 1, 1);
      const [r, g, b, a] = Array.from(ctx.getImageData(0, 0, 1, 1).data);
      out = a === 0 ? null : `rgba(${r},${g},${b},${Math.round(((a ?? 255) / 255) * 100) / 100})`;
    }
    colorCache.set(c, out);
    return out;
  };
  const colors = new Map<string, number>();
  const fontSizes = new Map<string, number>();
  const radii = new Map<string, number>();
  const bump = (m: Map<string, number>, k: string | null) => {
    if (k) m.set(k, (m.get(k) ?? 0) + 1);
  };
  let sampled = 0;
  for (const el of Array.from(document.body.querySelectorAll("*"))) {
    if (sampled >= 4000) break;
    if (el.closest("svg") && el.tagName.toLowerCase() !== "svg") continue;
    if (/^(script|style|noscript|template|meta|link)$/i.test(el.tagName) || !visible(el) || inArt(el)) continue;
    sampled++;
    const cs = getComputedStyle(el);
    const hasText = Array.from(el.childNodes).some((n) => n.nodeType === 3 && (n.textContent ?? "").trim());
    if (hasText) {
      bump(colors, norm(cs.color));
      bump(fontSizes, cs.fontSize);
    }
    bump(colors, norm(cs.backgroundColor));
    for (const side of ["Top", "Right", "Bottom", "Left"] as const) {
      const width = parseFloat(cs.getPropertyValue(`border-${side.toLowerCase()}-width`));
      if (width > 0 && cs.getPropertyValue(`border-${side.toLowerCase()}-style`) !== "none") bump(colors, norm(cs.getPropertyValue(`border-${side.toLowerCase()}-color`)));
    }
    for (const corner of ["top-left", "top-right", "bottom-right", "bottom-left"]) {
      const v = cs.getPropertyValue(`border-${corner}-radius`);
      if (v && v !== "0px" && !/^0px 0px$/.test(v)) bump(radii, v);
    }
  }
  const byCount = (m: Map<string, number>) => [...m.entries()].sort((a, b) => b[1] - a[1]).map(([k]) => k);

  // 6. Runtime scale: total DOM size + where it comes from (big sibling groups = unpaginated lists).
  const all = document.getElementsByTagName("*");
  const domNodes = all.length;
  const groups = new Map<Element, Map<string, number>>();
  if (domNodes > 500) {
    for (const el of Array.from(all)) {
      const parent = el.parentElement;
      if (!parent) continue;
      const cls = typeof el.className === "string" ? el.className.trim().split(/\s+/)[0] : "";
      const key = el.tagName.toLowerCase() + (cls ? `.${cls}` : "");
      let m = groups.get(parent);
      if (!m) groups.set(parent, (m = new Map()));
      m.set(key, (m.get(key) ?? 0) + 1);
    }
  }
  const hot: Array<{ desc: string; n: number }> = [];
  for (const [parent, m] of groups) for (const [k, n] of m) if (n >= 50) hot.push({ desc: `${n}× ${k} in ${describe(parent).slice(0, 48)}`, n });
  const domHotspots = hot.sort((a, b) => b.n - a.n).slice(0, 3).map((h) => h.desc);
  return {
    domNodes,
    domHotspots,
    docOverflow,
    clipped,
    overlaps,
    smallTargets,
    census: { colors: byCount(colors), fontSizes: byCount(fontSizes), radii: byCount(radii), sampled },
  };
}
