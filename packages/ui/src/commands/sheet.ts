import fs from "node:fs";
import path from "node:path";
import fg from "fast-glob";
import sharp from "sharp";

export interface SheetItem {
  file: string;
  label: string;
}

export interface SheetOptions {
  out: string;
  columns?: number;
  /** Thumbnail height in px; widths follow each capture's aspect ratio (default 540). */
  cellHeight?: number;
  title?: string;
}

const HEADER_H = 40;
const GAP = 16;
const BG = { r: 17, g: 19, b: 24, alpha: 1 };
const MAX_TALL = 2.2;

function escapeXml(s: string): string {
  return s.replace(/[<>&"']/g, (c) => ({ "<": "&lt;", ">": "&gt;", "&": "&amp;", '"': "&quot;", "'": "&apos;" })[c]!);
}

function captionSvg(text: string, width: number, height: number, size = 18): Buffer {
  const max = Math.floor((width - 24) / (size * 0.56));
  const label = text.length > max ? text.slice(0, Math.max(1, max - 1)) + "…" : text;
  return Buffer.from(
    `<svg xmlns="http://www.w3.org/2000/svg" width="${width}" height="${height}">` +
      `<rect width="100%" height="100%" fill="#0b0d12"/>` +
      `<text x="12" y="${Math.round(height / 2 + size * 0.36)}" font-family="Helvetica, Arial, sans-serif" font-size="${size}" font-weight="600" fill="#f2f4f8">${escapeXml(label)}</text>` +
      `</svg>`,
  );
}

/** Human label from a capture filename: `dashboard-settings@390x844.png` → `dashboard-settings  390×844`. */
export function labelFromFile(file: string): string {
  const base = path.basename(file).replace(/\.png$/i, "");
  const m = /^(.*)@(\d+x\d+)$/.exec(base);
  // probe captures carry a collision-proof route hash (`foo-bar-1a2b3c4d[-dark]`); it is noise in a label.
  const name = m ? m[1]!.replace(/-[0-9a-f]{8}(?=$|-(?:light|dark|no-preference)$)/, "") : base;
  return m ? `${name}  ·  ${m[2]!.replace("x", "×")}` : base;
}

export async function resolveInputs(inputs: string, cwd = process.cwd()): Promise<string[]> {
  const abs = path.resolve(cwd, inputs);
  if (fs.existsSync(abs) && fs.statSync(abs).isDirectory()) {
    return (await fg("*.png", { cwd: abs, absolute: true, caseSensitiveMatch: false })).sort();
  }
  if (fs.existsSync(abs) && fs.statSync(abs).isFile()) return [abs];
  const pattern = path.isAbsolute(inputs) ? path.relative(cwd, inputs).split(path.sep).join("/") : inputs;
  return (await fg(pattern, { cwd, absolute: true })).filter((f) => /\.png$/i.test(f)).sort();
}

/**
 * Composite labelled thumbnails into one contact sheet PNG with sharp.
 * Justified rows: every thumbnail in the sheet shares one height and keeps its
 * aspect ratio, so desktop and mobile captures sit side by side without
 * letterboxing. Very tall (full-page) captures are top-cropped to 2.2:1.
 */
export async function buildSheet(items: SheetItem[], opts: SheetOptions): Promise<{ out: string; width: number; height: number; count: number }> {
  if (!items.length) throw new Error("no PNG inputs to build a contact sheet from");
  const thumbH = opts.cellHeight ?? 540;
  const columns = Math.max(1, Math.min(opts.columns ?? Math.min(4, items.length), items.length));
  const metas = await Promise.all(items.map((i) => sharp(i.file).metadata()));
  const cells = items.map((item, i) => {
    const w = metas[i]!.width ?? 1;
    const h = Math.min(metas[i]!.height ?? 1, Math.round(w * MAX_TALL));
    return { item, srcW: w, srcH: h, w: Math.max(120, Math.round((thumbH * w) / h)) };
  });
  const rows: Array<typeof cells> = [];
  for (let i = 0; i < cells.length; i += columns) rows.push(cells.slice(i, i + columns));
  const titleH = opts.title ? HEADER_H + GAP / 2 : 0;
  const rowW = (row: typeof cells) => GAP + row.reduce((n, c) => n + c.w + GAP, 0);
  const width = Math.max(...rows.map(rowW), 320);
  const height = titleH + GAP + rows.length * (HEADER_H + thumbH + GAP);

  const composites: Parameters<ReturnType<typeof sharp>["composite"]>[0] = [];
  if (opts.title) composites.push({ input: captionSvg(opts.title, width, HEADER_H, 20), left: 0, top: 0 });
  await Promise.all(
    rows.flatMap((row, r) => {
      let left = GAP;
      const top = titleH + GAP + r * (HEADER_H + thumbH + GAP);
      return row.map(async (c) => {
        const x = left;
        left += c.w + GAP;
        const thumb = await sharp(c.item.file)
          .extract({ left: 0, top: 0, width: c.srcW, height: c.srcH })
          .resize({ width: c.w, height: thumbH, fit: "fill" })
          .png()
          .toBuffer();
        composites.push({ input: captionSvg(c.item.label, c.w, HEADER_H, c.w < 300 ? 14 : 18), left: x, top });
        composites.push({ input: thumb, left: x, top: top + HEADER_H });
      });
    }),
  );
  fs.mkdirSync(path.dirname(path.resolve(opts.out)), { recursive: true });
  await sharp({ create: { width, height, channels: 4, background: BG } })
    .composite(composites)
    .png({ compressionLevel: 9 })
    .toFile(path.resolve(opts.out));
  return { out: path.resolve(opts.out), width, height, count: items.length };
}

export async function runSheet(opts: { inputs: string; out: string; columns?: number; title?: string }): Promise<number> {
  const files = await resolveInputs(opts.inputs);
  const outAbs = path.resolve(opts.out);
  const inputs = files.filter((f) => path.resolve(f) !== outAbs);
  if (!inputs.length) {
    process.stderr.write(`waypost-ui sheet: no PNG files matched ${opts.inputs}\n`);
    return 2;
  }
  const res = await buildSheet(
    inputs.map((file) => ({ file, label: labelFromFile(file) })),
    { out: opts.out, columns: opts.columns, title: opts.title },
  );
  process.stdout.write(`✔ contact sheet ${res.out} (${res.count} capture(s), ${res.width}×${res.height})\n`);
  return 0;
}
