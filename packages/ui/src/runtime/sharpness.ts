import type { Browser, BrowserContext, Page } from "playwright";
import type { SharpnessScreen, SharpnessSettings } from "../core/contract.js";
import type { Finding } from "../core/types.js";
import { withDeadline } from "./audit.js";
import { decodeSizes, sightings, type Kind, type Sighting } from "./sightings.js";
import { walk } from "./walk.js";

/** Longest one screen may take in all. A page that stops answering ends here. */
const VISIT_LIMIT_MS = 180_000;
/** Each stop is looked at twice, this far apart, and again for as long as something is still arriving or moving. */
const LOOK_MS = 60;
/** How long to stand still for that: at one stop, and on one screen. */
const PATIENCE = { loading: { stop: 3_000, all: 9_000 }, moving: { stop: 1_500, all: 6_000 } };
/** A page that has been open for less may still be about to show something. */
const OPEN_FOR_MS = 1_500;
/** A file this small that its element later swaps for another one was only holding the place. */
const STAND_IN_PX = 64;
/** Screens open at the same time. Each one holds a page full of decoded pictures. */
const SCREENS_AT_ONCE = 3;
/** Past this a picture looks blurry to anyone, not only side by side with a sharp one. */
const CLEARLY_BLURRY = 2;

/** `calc(100% - 10px)`, `50%` or `120px` against the side it is measured on. NaN when it cannot be worked out here. */
function length(value: string, side: number): number {
  const inner = value.startsWith("calc(") ? value.slice(5, -1) : value;
  let total = 0;
  const rest = inner.replace(/([+-]?)\s*(-?[\d.]+(?:e[+-]?\d+)?)(%|px)/g, (_, sign: string, n: string, unit: string) => {
    total += (sign === "-" ? -1 : 1) * Number(n) * (unit === "%" ? side / 100 : 1);
    return "";
  });
  return rest.trim() ? NaN : total;
}

/** Size a file is drawn at, in CSS pixels, before transforms. */
export function drawnSize(fit: string, box: [number, number], file: [number, number], natural?: [number, number], density = 1): [number, number] {
  const [w, h] = file;
  const by = (s: number): [number, number] => [w * s, h * s];
  const contain = Math.min(box[0] / w, box[1] / h);
  const cover = Math.max(box[0] / w, box[1] / h);
  if (fit.startsWith("bg ")) {
    const size = fit.slice(3);
    if (size === "cover") return by(cover);
    if (size === "contain") return by(contain);
    const [x = "auto", y = "auto"] = size.match(/[\w-]*\((?:[^()]|\([^()]*\))*\)|\S+/g) ?? [];
    const dw = x === "auto" ? undefined : length(x, box[0]);
    const dh = y === "auto" ? undefined : length(y, box[1]);
    if (dw === undefined && dh === undefined) return by(1 / density);
    return [dw ?? (dh! * w) / h, dh ?? (dw! * h) / w];
  }
  const plain: [number, number] = natural ?? [w, h];
  if (fit === "cover") return by(cover);
  if (fit === "contain") return by(contain);
  if (fit === "none") return plain;
  if (fit === "scale-down") return contain * w < plain[0] ? by(contain) : plain;
  return box;
}

interface Verdict {
  kind: Kind;
  src: string;
  desc: string;
  screen: SharpnessScreen;
  scheme?: string;
  zoom: number;
  at: number;
  has: [number, number];
  needs: [number, number];
  stretch: number;
  /** Real size of the largest `srcset` candidate the browser passed over, and what decided it. */
  larger?: { size: [number, number]; by: "w" | "x" };
  sizes?: string;
}

interface ScreenResult {
  verdicts: Map<string, Verdict>;
  unread: Set<string>;
  measured: Set<string>;
  /** Places where time ran out. */
  cut: string[];
  /** Pictures that never became visible. */
  hidden: number;
  status: "ok" | "redirected" | "http" | "failed";
  detail?: string;
}

const fresh = (status: ScreenResult["status"], detail?: string): ScreenResult => ({ verdicts: new Map(), unread: new Set(), measured: new Set(), cut: [], hidden: 0, status, ...(detail ? { detail } : {}) });

/**
 * `/_next/image?url=%2Fhero.webp&w=828` → `/hero.webp`: the file a person can go and replace.
 * Only ever a path: the query of an image URL can hold a signature.
 */
export function pictureName(src: string): string {
  const pathOf = (url: string, base?: string) => {
    const u = new URL(url, base);
    return /^https?:$/.test(u.protocol) ? u : undefined;
  };
  let name: string;
  try {
    const u = pathOf(src);
    const inner = u?.searchParams.get("url") ?? u?.searchParams.get("src");
    name = u ? ((inner && /[/.]/.test(inner) && pathOf(inner, u.href)) || u).pathname : new URL(src).protocol;
  } catch {
    name = src.replace(/[?#].*$/s, "");
  }
  try {
    name = decodeURIComponent(name);
  } catch {
    /* malformed escape */
  }
  return name.length > 90 ? `…${name.slice(-89)}` : name;
}

async function visitScreen(context: BrowserContext, url: string, screen: SharpnessScreen, scheme: string | undefined, settings: SharpnessSettings, landed: (requested: string, final: string) => string | undefined): Promise<ScreenResult> {
  const page = await context.newPage();
  const vector = new Set<string>();
  page.on("response", (r) => {
    if (/svg/i.test(r.headers()["content-type"] ?? "")) vector.add(r.url());
  });
  // One picture that never arrives keeps a page from ever finishing. The rest can still be measured.
  const res = await page.goto(url, { waitUntil: "domcontentloaded", timeout: 30_000 });
  if (res && res.status() >= 400) return fresh("http", String(res.status()));
  await page.waitForLoadState("load", { timeout: 10_000 }).catch(() => undefined);
  await page.waitForLoadState("networkidle", { timeout: 3_000 }).catch(() => undefined);
  const elsewhere = landed(url, page.url());
  if (elsewhere) return fresh("redirected", elsewhere);

  const result = fresh("ok");
  const seen = new Map<string, Sighting>();
  /** Pictures that were on screen but have not been measured, by key. */
  const missing = new Map<string, string>();
  const arrived = new Set<string>();
  /** Files each element has shown, and the elements that have shown nothing. */
  const shown = new Map<number, Set<string>>();
  const unseen = new Set<number>();
  /** What was waited for once is not waited for again. */
  const waited = new Set<string>();
  const left = { loading: PATIENCE.loading.all, moving: PATIENCE.moving.all };
  const ids = await page.evaluateHandle(() => ({ of: new WeakMap<Element, number>(), next: 1 }));

  const look = async () => {
    const started = Date.now();
    let before: Map<number, string> | undefined;
    for (;;) {
      await page.waitForTimeout(LOOK_MS);
      const now = await page.evaluate(sightings, { ignore: settings.ignore, zoom: settings.zoom, ids });
      const looks = new Map<number, string>();
      for (const s of now) {
        // Same picture at the same size again: nothing new to learn.
        const id = JSON.stringify([s.key, s.src, s.fit, s.box.map(Math.round), s.scale.map((n) => n.toFixed(2)), s.pixels, s.zoom]);
        looks.set(s.el, `${looks.get(s.el) ?? ""}${id}${s.opacity}`);
        if (s.missing === "unseen") unseen.add(s.el);
        else if (s.missing) missing.set(s.key, s.src);
        else {
          arrived.add(s.key);
          shown.set(s.el, (shown.get(s.el) ?? new Set()).add(s.src));
          if (!seen.has(id)) seen.set(id, s);
        }
      }
      const wait = (keys: string[]) => keys.filter((key) => !waited.has(key));
      const loading = wait(now.filter((s) => s.missing === "loading").map((s) => s.key));
      const changed = [...looks].filter(([el, look]) => before?.has(el) && before.get(el) !== look).map(([el]) => `moving ${el}`);
      const moving = wait([...changed, ...now.filter((s) => s.missing === "unseen").map((s) => s.key)]);
      const first = !before;
      before = looks;
      if (first) continue;
      const why = loading.length ? "loading" : moving.length ? "moving" : undefined;
      if (!why) return;
      left[why] -= LOOK_MS;
      if (Date.now() - started < PATIENCE[why].stop && left[why] > 0) continue;
      for (const key of [...loading, ...moving]) waited.add(key);
      return;
    }
  };
  const opened = Date.now();
  result.cut = await walk(page, look);
  // Once more from the top, for what came late: an opening that fades in, or a picture put there by a script.
  await page.evaluate(() => scrollTo({ top: 0, behavior: "instant" }));
  await page.waitForTimeout(Math.max(0, OPEN_FOR_MS - (Date.now() - opened)));
  await look();
  result.hidden = [...unseen].filter((el) => !shown.has(el)).length;

  const isVector = (src: string) => vector.has(src) || /\.svg(?:$|[?#])/i.test(src);
  for (const [key, src] of missing) if (!arrived.has(key) && !isVector(src)) result.unread.add(pictureName(src));
  const raster = [...seen.values()].filter((s) => !isVector(s.src));
  const files = new Map<string, [number, number] | null>();
  const read = async (jobs: Array<{ src: string; video: boolean }>) => {
    const unknown = [...new Map(jobs.filter((j) => !files.has(j.src)).map((j) => [j.src, j])).values()];
    if (!unknown.length) return;
    const sizes = await page.evaluate(decodeSizes, unknown);
    unknown.forEach((j, i) => files.set(j.src, sizes[i] ?? null));
  };
  await read(raster.filter((s) => !s.pixels).map((s) => ({ src: s.src, video: s.kind === "video" })));

  const visible = Math.min(screen.density, settings.max_density) * screen.zoom;
  const passed = new Map<string, NonNullable<Sighting["larger"]>>();
  for (const s of raster) {
    const has = s.pixels ?? files.get(s.src);
    const drawn = has && drawnSize(s.fit, s.box, has, s.natural, s.density);
    const size = drawn && ([drawn[0] * s.scale[0], drawn[1] * s.scale[1]] as [number, number]);
    if (!has || !size || !size.every(Number.isFinite)) {
      result.unread.add(s.src ? pictureName(s.src) : s.desc);
      continue;
    }
    // Spacers, gradient strips and tracking pixels are not pictures.
    if (Math.min(...has) <= 4 || Math.max(...size) * s.zoom < settings.min_size) continue;
    if (Math.max(...has) <= STAND_IN_PX && (shown.get(s.el)?.size ?? 0) > 1) continue;
    result.measured.add(s.key);
    const needs: [number, number] = [size[0] * visible * s.zoom, size[1] * visible * s.zoom];
    const stretch = Math.max(needs[0] / has[0], needs[1] / has[1]);
    if (stretch <= (result.verdicts.get(s.key)?.stretch ?? settings.max_stretch)) continue;
    result.verdicts.set(s.key, { kind: s.kind, src: s.src, desc: s.desc, screen, zoom: s.zoom, at: s.at, has, needs, stretch, ...(scheme ? { scheme } : {}), ...(s.sizes ? { sizes: s.sizes } : {}) });
    if (s.larger) passed.set(s.key, s.larger);
    else passed.delete(s.key);
  }
  // Only a soft picture is worth a second download, to tell a wrong `sizes` from a small file.
  await read([...passed.values()].map(({ url }) => ({ src: url, video: false })));
  for (const [key, { url: src, by }] of passed) {
    const size = files.get(src);
    const v = result.verdicts.get(key)!;
    if (size && size[0] > v.has[0] * 1.05) v.larger = { size, by };
  }
  return result;
}

const listed = (items: string[]) => items.slice(0, 5).join(", ") + (items.length > 5 ? ` and ${items.length - 5} more` : "");

const CODES: Record<Kind, string> = {
  image: "sharpness_image",
  background: "sharpness_image",
  poster: "sharpness_image",
  video: "sharpness_video",
  canvas: "sharpness_canvas",
};

const NOUNS: Record<Kind, string> = { image: "Image", background: "Background", poster: "Poster", video: "Film", canvas: "Canvas" };

/** What to do about it, in one sentence. */
function remedy(v: Verdict, settings: SharpnessSettings): string {
  if (v.kind === "canvas") return "Set its width and height attributes to its size on screen × devicePixelRatio.";
  // Wide enough on both axes while the file keeps its shape.
  const width = Math.ceil(v.has[0] * v.stretch);
  if (v.kind === "video") return `Encode it ${width}px wide, or show it smaller.`;
  if (!v.larger) return `Export it ${width}px wide from a sharp original, or show it smaller.`;
  const { size, by } = v.larger;
  const enough = Math.max(v.needs[0] / size[0], v.needs[1] / size[1]) <= settings.max_stretch;
  const more = enough ? "" : ` and export it ${width}px wide`;
  // `sizes` has no say when srcset lists densities.
  if (by === "x") return `srcset keeps its ${size[0]}px file for denser screens, so list the files by width (${size[0]}w) with sizes${more}.`;
  return `The browser picked ${v.has[0]}px although srcset offers ${size[0]}px, so correct ${v.sizes ? `sizes="${v.sizes.slice(0, 80)}"` : "sizes (missing means 100vw)"}${more}.`;
}

function finding(route: string, base: { path?: string }, v: Verdict, settings: SharpnessSettings): Finding {
  const px = (s: [number, number]) => `${Math.round(s[0])}×${Math.round(s[1])}`;
  const name = v.kind === "canvas" ? v.desc : `${pictureName(v.src)} (${v.desc})`;
  return {
    ...base,
    code: v.larger?.by === "w" ? "sharpness_sizes" : CODES[v.kind],
    severity: "warning",
    message:
      `[${route}] ${NOUNS[v.kind]} ${name} is ${v.stretch >= CLEARLY_BLURRY ? "clearly blurry" : "soft"}: stretched ${v.stretch.toFixed(2)}x at ${v.screen.label}` +
      `${v.scheme ? ` ${v.scheme}` : ""}${v.zoom > 1 ? ` when enlarged ${v.zoom}x` : ""}${v.at ? `, scrolled to ${v.at}px` : ""}. It has ${px(v.has)} pixels and needs ${px(v.needs)}. ${remedy(v, settings)}`,
  };
}

/** Selectors from the contract that the browser does not understand. They would silently match nothing. */
export async function badSelectors(browser: Browser, settings: SharpnessSettings): Promise<string[]> {
  const selectors = [...settings.ignore, ...settings.zoom.map((z) => z.selector)];
  if (!selectors.length) return [];
  const page = await browser.newPage();
  try {
    return await page.evaluate(
      (list) =>
        list.filter((s) => {
          try {
            document.createDocumentFragment().querySelector(s);
            return false;
          } catch {
            return true;
          }
        }),
      selectors,
    );
  } finally {
    await page.close();
  }
}

/** One reason a route could not be measured, the same for every screen that ran into it. */
export const loadTrouble = (status: "redirected" | "http" | "failed", detail: string) => `${status} ${detail}`;

export interface SharpnessOptions {
  url: string;
  route: string;
  base: { path?: string };
  settings: SharpnessSettings;
  storageState?: string;
  /** Each asked for scheme is opened on every screen: `<picture>` and CSS may show another file in the dark. */
  colorSchemes: Array<"light" | "dark" | "no-preference" | undefined>;
  redirectTarget: (requested: string, final: string) => string | undefined;
  /** What the layout audits already reported about loading this route (`loadTrouble`). */
  troubles: ReadonlySet<string>;
}

/**
 * Compare the pixels of every picture, film and canvas on a route with the pixels each screen needs,
 * and report the worst case of each once. Motion stays on: the still version of a scene can hide its pictures.
 */
export async function auditSharpness(browser: Browser, opts: SharpnessOptions): Promise<{ findings: Finding[]; audited: number; requested: number; measured: number; hidden: number }> {
  const { settings, route, base } = opts;
  const visits = opts.colorSchemes.flatMap((scheme) => settings.screens.map((screen) => ({ scheme, screen })));
  const visit = async ({ scheme, screen }: (typeof visits)[number]): Promise<ScreenResult> => {
    let context: BrowserContext | undefined;
    let timer: NodeJS.Timeout | undefined;
    try {
      context = await browser.newContext({
        viewport: { width: Math.round(screen.width / screen.zoom), height: Math.round(screen.height / screen.zoom) },
        deviceScaleFactor: screen.density * screen.zoom,
        isMobile: screen.width <= 500,
        hasTouch: screen.width <= 500,
        ...(scheme ? { colorScheme: scheme } : {}),
        ...(opts.storageState ? { storageState: opts.storageState } : {}),
      });
      const limit = new Promise<never>((_, reject) => {
        timer = setTimeout(() => reject(new Error(`the page did not finish within ${VISIT_LIMIT_MS / 1000} seconds`)), VISIT_LIMIT_MS);
      });
      return await Promise.race([visitScreen(context, opts.url, screen, scheme, settings, opts.redirectTarget), limit]);
    } catch (err) {
      return fresh("failed", ((err as Error)?.message ?? String(err)).split("\n")[0]!);
    } finally {
      clearTimeout(timer);
      // Also ends whatever a page that stopped answering still owes.
      if (context) await withDeadline(context.close().then(() => true), 10_000, false);
    }
  };
  const results = new Array<ScreenResult>(visits.length);
  let next = 0;
  await Promise.all(
    Array.from({ length: SCREENS_AT_ONCE }, async () => {
      while (next < visits.length) {
        const i = next++;
        results[i] = await visit(visits[i]!);
      }
    }),
  );

  const findings: Finding[] = [];
  const troubles = new Map<string, { status: ScreenResult["status"]; detail: string; at: string[] }>();
  const worst = new Map<string, Verdict>();
  const unread = new Set<string>();
  const measured = new Set<string>();
  results.forEach((r, i) => {
    const { screen, scheme } = visits[i]!;
    const label = `${route} @${screen.label}${scheme ? ` ${scheme}` : ""}`;
    if (r.status !== "ok") {
      const why = loadTrouble(r.status, r.detail!);
      if (!opts.troubles.has(why)) troubles.set(why, { status: r.status, detail: r.detail!, at: [...(troubles.get(why)?.at ?? []), label.slice(route.length + 1)] });
    }
    if (r.cut.length) findings.push({ ...base, code: "sharpness_unmeasured", severity: "info", message: `[${label}] Stopped ${listed(r.cut)}, so pictures further along were not measured.` });
    for (const name of r.unread) unread.add(name);
    for (const key of r.measured) measured.add(key);
    for (const [key, v] of r.verdicts) if (v.stretch > (worst.get(key)?.stretch ?? 0)) worst.set(key, v);
  });
  for (const { status, detail, at } of troubles.values()) {
    const where = `[${route} ${listed(at)}]`;
    if (status === "http") findings.push({ ...base, code: "probe_http_error", severity: "error", message: `${where} ${opts.url} responded HTTP ${detail}.` });
    else if (status === "failed") findings.push({ ...base, code: "probe_failed", severity: "error", message: `${where} Could not measure the pictures: ${detail}` });
    else findings.push({ ...base, code: "route_redirected", severity: "warning", message: `${where} ${route} redirected to ${detail}; its pictures were not measured. Pass --storage-state <file> if the route needs a session.` });
  }
  for (const v of [...worst.values()].sort((a, b) => b.stretch - a.stretch)) findings.push(finding(route, base, v, settings));
  if (unread.size)
    findings.push({
      ...base,
      code: "sharpness_unmeasured",
      severity: "info",
      message: `[${route}] Could not read the size of ${listed([...unread])} (slow, broken or sized in a way this check cannot follow). Check by eye.`,
    });
  return { findings, audited: results.filter((r) => r.status === "ok").length, requested: results.length, measured: measured.size, hidden: Math.max(...results.map((r) => r.hidden)) };
}
