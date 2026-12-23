import type { JSHandle, Page } from "playwright";

/**
 * Longest a single screen may spend scrolling one route, and how much of that may go to boxes inside the page.
 * Long, because the number of steps already ends an endless page: a busy machine should be slow, not blind.
 */
const SCROLL_BUDGET_MS = 90_000;
const BOX_BUDGET_MS = 50_000;
const MAX_STEPS = 80;
const MAX_BOX_STEPS = 60;

/** Where a box, and everything around it, stood before it was walked. Also marks a box as done. */
type Places = WeakMap<Element, { own: [number, number]; outer: Array<[Element, number, number]> }>;
type Box = JSHandle<HTMLElement>;

/*
 * The four functions below run inside the page, so each must be self-contained.
 */

/** Boxes in view that scroll, hold a picture and are new, also inside shadow roots. */
function boxesInView(places: Places): HTMLElement[] {
  const holds = (root: Element | ShadowRoot): boolean =>
    Array.from(root.querySelectorAll("*")).some((el) => /^(img|video|canvas)$/i.test(el.tagName) || (el.shadowRoot && holds(el.shadowRoot)) || (el instanceof HTMLSlotElement && el.assignedElements().some((a) => holds(a) || /^(img|video|canvas)$/i.test(a.tagName))) || /url\(/.test(getComputedStyle(el).backgroundImage));
  const found: HTMLElement[] = [];
  const roots: Array<Document | ShadowRoot> = [document];
  for (let i = 0; i < roots.length; i++)
    for (const el of Array.from(roots[i]!.querySelectorAll<HTMLElement>("*"))) {
      if (el.shadowRoot) roots.push(el.shadowRoot);
      if (el === document.scrollingElement || el === document.body || places.has(el) || el.clientWidth < 80 || el.clientHeight < 40) continue;
      const across = el.scrollWidth > el.clientWidth + 40;
      const down = el.scrollHeight > el.clientHeight + 40;
      if (!across && !down) continue;
      const cs = getComputedStyle(el);
      if (!(across && /auto|scroll/.test(cs.overflowX)) && !(down && /auto|scroll/.test(cs.overflowY))) continue;
      const r = el.getBoundingClientRect();
      if (r.bottom <= 0 || r.top >= innerHeight || r.right <= 0 || r.left >= innerWidth || !el.checkVisibility({ opacityProperty: true, visibilityProperty: true })) continue;
      if (holds(el)) found.push(el);
    }
  return found;
}

/** Remember where a box stands, and find out which way it runs: right-to-left and reversed boxes scroll below zero. */
function open({ box, places }: { box: HTMLElement; places: Places }): { name: string; ways: [number, number] } {
  const outer: Array<[Element, number, number]> = [];
  for (let n: Node | null = box.assignedSlot ?? box.parentNode; n; n = (n as Element).assignedSlot ?? n.parentNode ?? (n as ShadowRoot).host ?? null)
    if (n instanceof Element) outer.push([n, n.scrollLeft, n.scrollTop]);
  const own: [number, number] = [box.scrollLeft, box.scrollTop];
  places.set(box, { own, outer });
  box.scrollTo({ left: -1e7, top: -1e7, behavior: "instant" });
  const ways: [number, number] = [box.scrollLeft < 0 ? -1 : 1, box.scrollTop < 0 ? -1 : 1];
  const cls = Array.from(box.classList).find((c) => /^[\w-]{1,40}$/.test(c));
  return { name: box.tagName.toLowerCase() + (/^[\w-]{1,40}$/.test(box.id) ? `#${box.id}` : cls ? `.${cls}` : ""), ways };
}

/** Scroll a box (or the page) to a place, bring it into view, and say how far it goes and how much of it shows at once. */
function go({ box, x, y }: { box: HTMLElement | null; x: number; y: number }): { last: [number, number]; view: [number, number] } | null {
  const instant = { behavior: "instant" } as const;
  const longer = (n: number) => (n > 40 ? n : 0);
  if (!box) {
    const root = document.scrollingElement ?? document.documentElement;
    root.scrollTo({ left: x, top: y, ...instant });
    const down = longer(root.scrollHeight - innerHeight);
    // Sideways overflow of a page that scrolls down is a fault, not a way to travel.
    const fixed = [document.documentElement, document.body].some((el) => /hidden|clip/.test(getComputedStyle(el).overflowX));
    return { last: [down || fixed ? 0 : longer(root.scrollWidth - innerWidth), down], view: [innerWidth, innerHeight] };
  }
  if (!box.isConnected) return null;
  box.scrollTo({ left: x, top: y, ...instant });
  const cs = getComputedStyle(box);
  const last: [number, number] = [/auto|scroll/.test(cs.overflowX) ? longer(box.scrollWidth - box.clientWidth) : 0, /auto|scroll/.test(cs.overflowY) ? longer(box.scrollHeight - box.clientHeight) : 0];
  const r = box.getBoundingClientRect();
  if (r.top < 0 || r.bottom > innerHeight || r.left < 0 || r.right > innerWidth) {
    // Of a box taller than the screen, the top shows first and the bottom at its end.
    const block = r.height <= innerHeight ? "center" : Math.abs(y) >= last[1] - 1 && last[1] ? "end" : "start";
    box.scrollIntoView({ block, inline: "nearest", ...instant });
  }
  return { last, view: [Math.min(box.clientWidth, innerWidth), Math.min(box.clientHeight, innerHeight)] };
}

function close({ box, places }: { box: HTMLElement; places: Places }): void {
  const { own, outer } = places.get(box)!;
  box.scrollTo({ left: own[0], top: own[1], behavior: "instant" });
  for (const [el, left, top] of outer) if (el.scrollLeft !== left || el.scrollTop !== top) el.scrollTo({ left, top, behavior: "instant" });
}

/**
 * Go everywhere a person gets by scrolling: down the page, and along every box in it that scrolls, in both directions
 * and however deep, calling `look` at each stop. No step is longer than what shows at once.
 * Returns the places where time or the number of steps ran out, for the report.
 */
export async function walk(page: Page, look: () => Promise<void>): Promise<string[]> {
  const cut: string[] = [];
  const end = Date.now() + SCROLL_BUDGET_MS;
  let boxTime = BOX_BUDGET_MS;
  let boxEnd = 0;
  const places = await page.evaluateHandle(() => new WeakMap() as Places);

  const explore = async (box: Box | null): Promise<void> => {
    const { name, ways } = box ? await page.evaluate(open, { box, places }) : { name: "the page", ways: [1, 1] };
    let steps = 0;
    const spent = () => ++steps >= (box ? MAX_BOX_STEPS : MAX_STEPS) || Date.now() > (box ? Math.min(end, boxEnd) : end);
    const stopped = (at: number, last: number) => cut.push(`${name} at ${Math.round(at)} of ${Math.round(last)}px`);
    // The page can grow while it scrolls, so every stop reads its size again.
    rows: for (let y = 0; ; ) {
      let down = 0;
      let view = 0;
      for (let x = 0; ; ) {
        const at = await page.evaluate(go, { box, x: x * ways[0]!, y: y * ways[1]! });
        if (!at) {
          cut.push(`${name}, which left the page`);
          break rows;
        }
        await look();
        await inside(box);
        [, down] = at.last;
        view = at.view[1];
        if (x >= at.last[0] - 1) break;
        if (spent()) {
          stopped(x, at.last[0]);
          break rows;
        }
        x = Math.min(at.last[0], x + at.view[0] * 0.8);
      }
      if (y >= down - 1) break;
      if (spent()) {
        stopped(y, down);
        break;
      }
      // Scenes that move with the page need closer stops than a list does, as long as the page is not endless.
      y = Math.min(down, y + (box ? view * 0.8 : Math.min(view * 0.8, Math.max(view * 0.4, down / (MAX_STEPS - 1)))));
    }
    if (box) await page.evaluate(close, { box, places });
  };

  /** Walk the boxes that came into view. */
  const inside = async (parent: Box | null) => {
    const list = await page.evaluateHandle(boxesInView, places);
    const count = await list.evaluate((l) => l.length);
    if (count && !parent) boxEnd = Date.now() + boxTime;
    for (let i = 0; i < count; i++) {
      // Boxes that stand side by side find each other: walking the first one may have been along this one already.
      const box = (await list.evaluateHandle((l, { i, places }) => (places.has(l[i]!) ? null : l[i]!), { i, places })).asElement() as Box | null;
      if (box) await explore(box);
      await box?.dispose();
    }
    if (count && !parent) boxTime = Math.max(0, boxEnd - Date.now());
    await list.dispose();
  };

  await explore(null);
  await places.dispose();
  return cut;
}
