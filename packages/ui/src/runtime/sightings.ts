/**
 * What the sharpness check runs inside the page. Playwright sends each of these functions as text,
 * so every one must be self-contained: no imports and no helpers from outside its own body.
 */

export type Kind = "image" | "background" | "poster" | "video" | "canvas";

/** One picture as one screen showed it. Sizes are CSS pixels before the density of the screen. */
export interface Sighting {
  /** Same picture across screens, even when `srcset` serves another file. */
  key: string;
  kind: Kind;
  /** File shown (empty for a canvas). */
  src: string;
  desc: string;
  /** The same element keeps its number for as long as the page is open. */
  el: number;
  /** Not measured: still on its way, a file that could not be shown, or an element that shows nothing yet. */
  missing?: "loading" | "broken" | "unseen";
  /** In tenths, to notice a fade. */
  opacity: number;
  box: [number, number];
  scale: [number, number];
  /** object-fit, or one computed background-size layer. */
  fit: string;
  /** Pixels known inside the page (video, canvas). */
  pixels?: [number, number];
  /** Layout size of an image that is not resized (`object-fit: none`). */
  natural?: [number, number];
  /** Resolution the author declared for an image-set() candidate. */
  density: number;
  zoom: number;
  /** How far the page was scrolled, so a scene that grows can be found again. */
  at: number;
  /** Largest `srcset` candidate when it is not the file shown, and whether widths or densities choose between them. */
  larger?: { url: string; by: "w" | "x" };
  sizes?: string;
}

export interface LookArgs {
  ignore: string[];
  zoom: Array<{ selector: string; factor: number }>;
  /** Numbers given to elements so far. */
  ids: { of: WeakMap<Element, number>; next: number };
}

/** Every picture on the screen right now. */
export function sightings(args: LookArgs): Sighting[] {
  const out: Sighting[] = [];
  const dpr = window.devicePixelRatio || 1;
  /** The parent as it is composed, so a slot and a shadow host count. */
  const parentOf = (el: Element): Element | null => el.assignedSlot ?? el.parentElement ?? ((el.getRootNode() as ShadowRoot).host as Element | undefined) ?? null;
  const matches = (el: Element, selector: string) => {
    for (let n: Element | null = el; n; n = parentOf(n)) if (n.matches(selector)) return true;
    return false;
  };
  const absolute = (url: string) => {
    try {
      return new URL(url, document.baseURI).href;
    } catch {
      return url;
    }
  };
  const describe = (el: Element) => {
    // Plain names only: a generated class can hold a whole address, with its signature.
    const plain = (name: string) => /^[\w-]{1,40}$/.test(name);
    const cls = Array.from(el.classList).filter(plain).slice(0, 2);
    return [el.tagName.toLowerCase() + (plain(el.id) ? `#${el.id}` : ""), ...cls].join(".");
  };
  const number = (el: Element) => {
    if (!args.ids.of.has(el)) args.ids.of.set(el, args.ids.next++);
    return args.ids.of.get(el)!;
  };
  /** Only formats this browser shows take part when a page offers several. */
  const known = (type?: string) => !type || /^image\/(avif|webp|png|apng|jpe?g|gif|bmp|svg\+xml|x-icon|vnd\.microsoft\.icon)\b/i.test(type.trim());

  /** Accumulated transform, opacity and blur of an element and its ancestors, and what they leave visible of it. */
  const context = (el: Element, r: DOMRect) => {
    let m = new DOMMatrix();
    let opacity = 1;
    let blur = 0;
    let { left, top, right, bottom } = r;
    let position = "";
    for (let n: Element | null = el; n; n = parentOf(n)) {
      const cs = getComputedStyle(n);
      let own = new DOMMatrix();
      if (cs.rotate && cs.rotate !== "none") {
        const angle = /(-?[\d.]+)deg/.exec(cs.rotate);
        if (angle) own = own.rotate(Number(angle[1]));
      }
      if (cs.scale && cs.scale !== "none") {
        const [x, y] = cs.scale.split(" ").map(Number);
        own = own.scale(x || 1, y ?? x ?? 1);
      }
      if (cs.transform !== "none") own = own.multiply(new DOMMatrix(cs.transform));
      m = own.multiply(m);
      opacity *= Number(cs.opacity);
      for (const b of cs.filter.matchAll(/blur\(([\d.]+)px\)/g)) blur += Number(b[1]);
      if (n === el) {
        position = cs.position;
        continue;
      }
      // Overflow of the page itself belongs to the window, and inline boxes do not clip.
      if (n === document.body || n === document.documentElement || /^(inline|contents)$/.test(cs.display)) continue;
      // An absolute or fixed child is only clipped by the box it is placed in, and what is around that.
      const holds = [cs.transform, cs.filter, cs.perspective, cs.rotate, cs.scale, cs.translate].some((v) => v && v !== "none") || /paint|layout|strict|content/.test(cs.contain) || /transform|filter|perspective/.test(cs.willChange);
      if ((position === "fixed" && !holds) || (position === "absolute" && !holds && cs.position === "static")) continue;
      position = cs.position;
      const b = n.getBoundingClientRect();
      if (cs.overflowX !== "visible") [left, right] = [Math.max(left, b.left), Math.min(right, b.right)];
      if (cs.overflowY !== "visible") [top, bottom] = [Math.max(top, b.top), Math.min(bottom, b.bottom)];
    }
    [left, right, top, bottom] = [Math.max(left, 0), Math.min(right, innerWidth), Math.max(top, 0), Math.min(bottom, innerHeight)];
    // An image that has not arrived takes up no room, but is somewhere all the same.
    return { m, opacity, blur, inView: right - left >= Math.min(1, r.width) && bottom - top >= Math.min(1, r.height) };
  };

  const roots: Array<Document | ShadowRoot> = [document];
  for (let i = 0; i < roots.length; i++) for (const el of Array.from(roots[i]!.querySelectorAll("*"))) if (el.shadowRoot) roots.push(el.shadowRoot);
  // Charts often share a class, and each one has pixels of its own. Counted in page order, so every screen agrees.
  const canvases = new Map<Element, string>();
  const alike = new Map<string, number>();
  for (const root of roots)
    for (const el of Array.from(root.querySelectorAll("canvas"))) {
      const name = describe(el);
      const place = name === "canvas" ? `canvas in ${el.parentElement ? describe(el.parentElement) : "page"}` : name;
      const nth = (alike.get(place) ?? 0) + 1;
      alike.set(place, nth);
      canvases.set(el, nth > 1 ? `${place} (number ${nth})` : place);
    }

  for (const root of roots) {
    for (const el of Array.from(root.querySelectorAll<HTMLElement>("*"))) {
      if (!(el instanceof HTMLElement)) continue;
      // Before it arrives, or when it never does, an image without a declared size takes up no room.
      const image = el instanceof HTMLImageElement ? (!el.currentSrc && !el.getAttribute("src") && !el.srcset ? "unseen" : !el.complete ? "loading" : !el.naturalWidth ? "broken" : undefined) : undefined;
      if (!image && (!el.offsetWidth || !el.offsetHeight)) continue;
      const cs = getComputedStyle(el);
      const media = el instanceof HTMLImageElement || el instanceof HTMLVideoElement || el instanceof HTMLCanvasElement;
      const painted = cs.backgroundImage !== "none" && /url\(/.test(cs.backgroundImage);
      if (!media && !painted) continue;
      const r = el.getBoundingClientRect();
      if (r.bottom < 0 || r.top > innerHeight || !el.checkVisibility({ contentVisibilityAuto: true })) continue;
      if (/pixelated|crisp-edges/.test(cs.imageRendering)) continue;
      if (args.ignore.some((s) => matches(el, s))) continue;
      const { m, opacity, blur, inView } = context(el, r);
      if (!inView) continue;

      // The box on screen also carries perspective and CSS zoom, but only means a scale when nothing is rotated.
      const straight = Math.abs(m.b) < 1e-3 && Math.abs(m.c) < 1e-3;
      const enlarged = (el as HTMLElement & { currentCSSZoom?: number }).currentCSSZoom ?? 1;
      const scale: [number, number] = straight
        ? [r.width / (el.offsetWidth || 1), r.height / (el.offsetHeight || 1)]
        : [Math.hypot(m.a, m.b) * enlarged, Math.hypot(m.c, m.d) * enlarged];
      const px = (v: string) => parseFloat(v) || 0;
      const outer: [number, number] = [el.offsetWidth, el.offsetHeight];
      const padded: [number, number] = [outer[0] - px(cs.borderLeftWidth) - px(cs.borderRightWidth), outer[1] - px(cs.borderTopWidth) - px(cs.borderBottomWidth)];
      const content: [number, number] = [padded[0] - px(cs.paddingLeft) - px(cs.paddingRight), padded[1] - px(cs.paddingTop) - px(cs.paddingBottom)];
      const zoom = Math.max(1, ...args.zoom.filter((z) => matches(el, z.selector)).map((z) => z.factor));
      const id = number(el);
      const base = { desc: describe(el), el: id, opacity: Math.round(opacity * 10) / 10, scale, zoom, density: 1, at: Math.round(scrollY) };
      // Nearly transparent and blurred layers have no detail to lose, unless they are on their way to being seen.
      if (image === "unseen" || opacity < 0.1 || blur >= 2 || cs.visibility !== "visible") {
        out.push({ ...base, key: `unseen ${id}`, kind: "image", src: "", box: content, fit: "", missing: "unseen" });
        continue;
      }

      if (el instanceof HTMLImageElement) {
        const src = el.currentSrc || absolute(el.getAttribute("src") ?? "");
        const sources = el.parentElement instanceof HTMLPictureElement ? Array.from(el.parentElement.querySelectorAll("source")) : [];
        const key = `image ${JSON.stringify([el.getAttribute("src"), el.srcset, ...sources.map((s) => [s.media, s.type, s.srcset])])}`;
        // A picture written into the page: tiny ones stand in for a file that is still to come.
        if (src.startsWith("data:")) {
          const drawn = !image && !/^data:image\/svg/i.test(src) && Math.max(el.naturalWidth, el.naturalHeight) > 64;
          if (drawn) out.push({ ...base, key: `image data ${src.length} ${src.slice(-40)}`, kind: "image", src: "data:", box: content, fit: cs.objectFit, natural: [el.naturalWidth, el.naturalHeight], pixels: [el.naturalWidth, el.naturalHeight] });
        } else if (image) {
          if (Math.max(...content) > 4 || !el.offsetWidth) out.push({ ...base, key, kind: "image", src, box: content, fit: "", missing: image });
        } else {
          // Only a source whose condition holds, in a format the browser knows, took part in the choice.
          const sets = [...sources.filter((s) => (!s.media || matchMedia(s.media).matches) && known(s.type)), el].map((s) => ({
            sizes: s.sizes,
            // Candidates end with a width or density; URLs may hold commas themselves.
            items: Array.from(s.srcset.matchAll(/(\S*[^,\s])(?:\s+([\d.]+)([wx]))?\s*(?:,|$)/g), (c) => ({ url: absolute(c[1]!), n: Number(c[2] ?? 1), by: (c[3] ?? "x") as "w" | "x" })),
          }));
          const chosen = sets.find((s) => s.items.some((c) => c.url === src));
          const largest = chosen?.items.reduce((a, b) => (b.n > a.n ? b : a));
          out.push({
            ...base,
            key,
            kind: "image",
            src,
            box: content,
            fit: cs.objectFit,
            natural: [el.naturalWidth, el.naturalHeight],
            ...(largest && largest.url !== src ? { larger: { url: largest.url, by: largest.by } } : {}),
            ...(chosen?.sizes ? { sizes: chosen.sizes } : {}),
          });
        }
      } else if (el instanceof HTMLVideoElement) {
        const src = el.currentSrc || el.src;
        if (src) {
          const ready = el.videoWidth > 0;
          out.push({ ...base, key: `video ${src}`, kind: "video", src, box: content, fit: cs.objectFit, ...(ready ? { pixels: [el.videoWidth, el.videoHeight] } : {}) });
        }
        // The poster shows until playback starts, and stays when it never does.
        if (el.poster && !el.poster.startsWith("data:")) out.push({ ...base, key: `image ${el.poster}`, kind: "poster", src: el.poster, box: content, fit: cs.objectFit });
      } else if (el instanceof HTMLCanvasElement) {
        const place = canvases.get(el)!;
        out.push({ ...base, desc: place, key: `canvas ${place}`, kind: "canvas", src: "", box: content, fit: cs.objectFit, pixels: [el.width, el.height] });
      }

      if (painted) {
        // Split on commas outside parentheses: one entry per background layer.
        const layers = (v: string) => {
          const parts: string[] = [];
          let level = 0;
          let from = 0;
          for (let i = 0; i <= v.length; i++) {
            if (v[i] === "(") level++;
            else if (v[i] === ")") level--;
            if (i === v.length || (v[i] === "," && level === 0)) {
              parts.push(v.slice(from, i).trim());
              from = i + 1;
            }
          }
          return parts;
        };
        const sizes = layers(cs.backgroundSize);
        const repeats = layers(cs.backgroundRepeat);
        const origins = layers(cs.backgroundOrigin);
        const attachments = layers(cs.backgroundAttachment);
        layers(cs.backgroundImage).forEach((layer, i) => {
          const options = Array.from(layer.matchAll(/url\("((?:[^"\\]|\\.)*)"\)(?:\s*([\d.]+)(?:dppx|x))?(?:\s*type\("([^"]*)"\))?/g), (u) => ({ url: u[1]!, density: Number(u[2] ?? 1) || 1, type: u[3] }))
            .filter((o) => known(o.type))
            .sort((a, b) => a.density - b.density);
          const pick = options.find((o) => o.density >= dpr) ?? options.at(-1);
          if (!pick || pick.url.startsWith("data:")) return;
          const size = sizes[i % sizes.length] ?? "auto";
          // A repeated tile is a pattern, not a picture.
          if (/^repeat$|repeat-|space|round/.test(repeats[i % repeats.length] ?? "") && !/cover|contain|%/.test(size)) return;
          const origin = origins[i % origins.length];
          const area = attachments[i % attachments.length] === "fixed" ? ([innerWidth, innerHeight] as [number, number]) : origin === "border-box" ? outer : origin === "content-box" ? content : padded;
          out.push({ ...base, key: `image ${absolute(pick.url)}`, kind: "background", src: absolute(pick.url), density: pick.density, box: area, fit: `bg ${size}` });
        });
      }
    }
  }
  return out;
}

/** Real pixels of files, free of the density correction that `srcset` applies to naturalWidth. A few at a time. */
export async function decodeSizes(jobs: Array<{ src: string; video: boolean }>): Promise<Array<[number, number] | null>> {
  const sizes: Array<[number, number] | null> = jobs.map(() => null);
  const end = Date.now() + 12_000;
  const one = ({ src, video }: { src: string; video: boolean }) =>
    new Promise<[number, number] | null>((resolve) => {
      setTimeout(() => resolve(null), Math.max(0, Math.min(6_000, end - Date.now())));
      if (video) {
        const v = document.createElement("video");
        v.preload = "metadata";
        v.muted = true;
        v.onloadedmetadata = () => resolve(v.videoWidth ? [v.videoWidth, v.videoHeight] : null);
        v.onerror = () => resolve(null);
        v.src = src;
      } else {
        const i = new Image();
        i.onload = () => resolve(i.naturalWidth ? [i.naturalWidth, i.naturalHeight] : null);
        i.onerror = () => resolve(null);
        i.src = src;
      }
    });
  let next = 0;
  await Promise.all(
    Array.from({ length: 8 }, async () => {
      while (next < jobs.length) {
        const i = next++;
        sizes[i] = await one(jobs[i]!);
      }
    }),
  );
  return sizes;
}
