import fs from "node:fs";
import path from "node:path";
import { describe, expect, it } from "vitest";
import { loadContract } from "../src/core/contract.js";
import { collectStaticFindings } from "../src/commands/static.js";
import { scanHtml } from "../src/static/html.js";
import type { Finding } from "../src/core/types.js";
import { assertWaypostReport, makeRepo, runCli, writeFiles, type ReportJson } from "./helpers.js";

const contract = (framework = "html", extra = "") =>
  `schema_version: "1"\nframework: ${framework}\ntokens:\n  sources: [tokens.css]\n${extra}`;

async function scan(files: Record<string, string>, framework = "html", extra = ""): Promise<Finding[]> {
  const dir = makeRepo({ "ui/contract.v1.yaml": contract(framework, extra), "tokens.css": ":root { --brand: #f00; }\n", ...files });
  return collectStaticFindings(dir, loadContract(dir));
}

const at = (fs: Finding[]) => fs.map((f) => `${f.code} ${f.path}:${f.line}`);
const page = (...lines: string[]) => ["<!doctype html>", "<html>", ...lines, "</html>", ""].join("\n");

describe("static: HTML <style> blocks", () => {
  it("reports raw colors, strict values and gradients on their real file lines, in every block", async () => {
    const html = page(
      "<head><style>", // 3
      "  .a { color: #333; }", // 4
      "  .b { color: var(--brand); background: transparent }",
      "  .c { color: red; }", // 6
      "</style>",
      "<title><style> .not-css { color: #bad } </style></title>",
      '<script>const s = "<style>.no{color:#bad}</style><p style=\\"color:#bad\\">";</script>',
      "<!-- <style>.no { color: #bad }</style> -->",
      "</head><body>",
      '<STYLE media="print">.d { background: oklch(0.6 0.2 250) } .e {', // 12
      "  background: linear-gradient(var(--a), var(--b));", // 13
      "}</STYLE></body>",
    );
    expect(at(await scan({ "index.html": html }, "html", "forbid_gradients: true\n"))).toEqual([
      "css_raw_color index.html:4",
      "css_strict_value index.html:6",
      "css_raw_color index.html:12",
      "css_gradient index.html:13",
    ]);
    // CRLF checkouts report the same lines.
    expect(at(await scan({ "index.htm": html.replace(/\n/g, "\r\n") }))).toEqual([
      "css_raw_color index.htm:4",
      "css_strict_value index.htm:6",
      "css_raw_color index.htm:12",
    ]);
  });

  it("a broken block is a warning and does not hide the other blocks; @theme stays the token layer", async () => {
    const findings = await scan({
      "index.html": page(
        "<style>.a { color: #111 </style>", // 3 unclosed
        "<style>.b { color: #222 }</style>", // 4
        '<style type="text/tailwindcss">@theme { --color-x: #333; }</style>',
      ),
    });
    expect(at(findings)).toEqual(["css_parse_error index.html:3", "css_raw_color index.html:4"]);
    expect(findings[0]!.severity).toBe("warning");
  });
});

describe("static: HTML inline styles", () => {
  it("checks the color properties for raw colors only, with any quoting, entities and multi-line attributes", async () => {
    const findings = await scan({
      "index.html": page(
        `<p style="color: #fff; padding: 4px; background-color: var(--brand)">`, // 3
        `<p style='BACKGROUND: rgb(0 0 0)' title="style='color:#bad'">`, // 4
        `<p style=color:red data-style="color:#bad">`, // 5
        `<svg><path style="fill:oklch(0.5 0.1 20);stroke:none"/></svg>`, // 6
        `<p style="background:url(&quot;a;b.png&quot;) &#35;abc">`, // 7
        "<div",
        '  class="a > b"',
        '  style="',
        "    border-color: currentColor;",
        '    color: blue">', // 12
        `<p style="color: inherit; background: none; fill: var(--brand)">`,
      ),
    });
    expect(findings.map((f) => `${f.line} ${/Hard-coded color (.+) in style="([\w-]+)"/.exec(f.message)!.slice(1).join(" ")}`)).toEqual([
      "3 #fff color",
      "4 rgb(0 0 0) background",
      "5 red color",
      "6 oklch(0.5 0.1 20) fill",
      "7 #abc background",
      "12 blue color",
    ]);
    expect(findings.every((f) => f.code === "html_inline_style_color" && f.severity === "error" && f.ratchetable)).toBe(true);
  });

  it("survives template syntax without losing the surrounding literals", async () => {
    const findings = await scan({
      "templates/card.html": [
        "{% if a < b %}<style>", // 1
        ".x-{{ id }} { color: {{ brand }}; background: #123456; }", // 2
        "</style>{% endif %}",
        `<p style="width: {{ w|default("50%") }}; color: #fff">`, // 4
        `<p style="color: <%= ok ? "#bad" : "#bad" %>">`,
        "<script>const open = '{{';</script>",
        '<p style="color: #000">}}</p>', // 7
      ].join("\n"),
    });
    expect(at(findings)).toEqual([
      "css_raw_color templates/card.html:2",
      "html_inline_style_color templates/card.html:4",
      "html_inline_style_color templates/card.html:7",
    ]);
  });
});

describe("static: HTML exemptions and scope", () => {
  const RAW = '<style>.a { color: #123 }</style><p style="color:#456">x</p>\n';

  it("honours art slots, token sources, data-waypost-art and every inline escape hatch", async () => {
    const findings = await scan(
      {
        "art/hero.html": RAW,
        "theme.html": RAW,
        "ignored.html": `<!-- waypost-ui-ignore-file -->\n${RAW}`,
        "index.html": page(
          '<section data-waypost-art style="color:#bad"><br><p style="color:#bad"><style>.x{color:#bad}</style></section>',
          '<hero-art><i style="fill:#bad"></i></hero-art>',
          '<p style="color:#001">after art</p>', // 5
          "<!-- waypost-ui-art:start -->",
          '<p style="color:#bad"></p><style>.y{color:#bad}</style>',
          "<!-- waypost-ui-art:end -->",
          "<!-- waypost-ui-ignore-next-line html_inline_style_color -->",
          "<div",
          '  style="color:#bad"></div>',
          '<p style="color:#bad"></p> <!-- waypost-ui-ignore-line -->',
          "<!-- waypost-ui-ignore-next-line css_raw_color -->",
          '<p style="color:#002">other code</p>', // 14
          // An unclosed art element exempts itself, never the rest of its parent.
          '<ul><li data-waypost-art style="color:#bad">art<li style="color:#003">not art</ul>', // 15
          '<img data-waypost-art style="background:#bad"><p style="color:#004"></p>', // 16
        ),
      },
      "html",
      "art_slots: [art, hero-art]\n",
    ).then((f) => f.filter((x) => x.path !== "theme.html"));
    expect(at(findings)).toEqual([5, 14, 15, 16].map((l) => `html_inline_style_color index.html:${l}`));
    const asToken = makeRepo({ "ui/contract.v1.yaml": 'schema_version: "1"\ntokens:\n  sources: [theme.html]\n', "theme.html": RAW });
    expect(await collectStaticFindings(asToken, loadContract(asToken))).toEqual([]);
  });

  it("scans app HTML, never explorations or reports; docs/design HTML counts only for framework: html", async () => {
    const files = Object.fromEntries(
      ["index.html", "public/a.html", "templates/b.html", "src/pages/c.html", "design/explore/x.html", "design/board.html", "docs/d.html", "apps/web/playwright-report/index.html", "dist/e.html", "src/f.test.html"].map((f) => [f, RAW]),
    );
    const paths = async (framework: string) => [...new Set((await scan(files, framework)).map((f) => f.path))].sort();
    const app = ["index.html", "public/a.html", "src/pages/c.html", "templates/b.html"];
    for (const fw of ["nextjs", "expo", "vite"]) expect(await paths(fw), fw).toEqual(app);
    expect(await paths("html")).toEqual(["design/board.html", "docs/d.html", ...app].sort());
  });

  it("skips generated and minified pages, but an inlined library, font or image does not hide a hand-written one", async () => {
    const blob = "A".repeat(9000);
    const findings = await scan({
      "gen.html": `<!-- @generated -->\n${RAW}`,
      "minified.html": `<p>${"x".repeat(6000)}</p>${RAW}`,
      "index.html": `<script>${blob}</script>\n<img src="data:image/png;base64,${blob}">\n<style>\n@font-face { src: url(data:font/woff2;base64,${blob}); }\n.a { color: #123 }\n</style>\n<p style="color:#456">`,
    });
    expect(at(findings)).toEqual(["css_raw_color index.html:5", "html_inline_style_color index.html:7"]);
  });

  it("ratchets through the baseline like every other raw-value finding", () => {
    const dir = makeRepo({ "ui/contract.v1.yaml": contract(), "tokens.css": "", "index.html": RAW });
    const run = (...args: string[]) => {
      const res = runCli(["static", "--dir", dir, "--format", "json", ...args]);
      return { status: res.status, errors: assertWaypostReport(JSON.parse(res.stdout) as ReportJson).findings.filter((f) => f.severity === "error") };
    };
    expect(run().errors.map((f) => f.code)).toEqual(["css_raw_color", "html_inline_style_color"]);
    expect(run("--update-baseline").status).toBe(0);
    const entries = JSON.parse(fs.readFileSync(path.join(dir, ".waypost-ui.baseline.json"), "utf8")).entries as Array<{ code: string; path: string }>;
    expect(entries.map((e) => [e.code, e.path])).toEqual([["css_raw_color", "index.html"], ["html_inline_style_color", "index.html"]]);

    writeFiles(dir, { "index.html": `\n\n${RAW}` }); // moved lines: same fingerprints
    expect(run().status).toBe(0);
    writeFiles(dir, { "index.html": `${RAW}<b style="color:#456">again</b>` });
    const grown = run();
    expect(grown.status).toBe(1);
    expect(grown.errors).toHaveLength(2);
    expect(grown.errors[0]!.message).toContain("2 live, baseline allows 1");
  });
});

describe("static_unsupported_files", () => {
  it("emits one bounded info notice for in-scope .vue/.svelte files and never fails the run", () => {
    const sfc = "<template><p style='color:#bad'/></template>\n";
    const files = Object.fromEntries(Array.from({ length: 7 }, (_, i) => [`src/C${i}.${i % 2 ? "svelte" : "vue"}`, sfc]));
    const dir = makeRepo({ "ui/contract.v1.yaml": contract("vite", 'art_slots: ["src/art/**"]\n'), "tokens.css": "", ...files, "src/art/Hero.vue": sfc, "node_modules/x/Y.vue": sfc });
    const res = runCli(["static", "--dir", dir, "--format", "json"]);
    expect(res.status).toBe(0);
    const { findings } = assertWaypostReport(JSON.parse(res.stdout));
    expect(findings).toHaveLength(1);
    expect(findings[0]).toMatchObject({ code: "static_unsupported_files", severity: "info" });
    expect(findings[0]!.message).toContain("7 .vue/.svelte file(s) were NOT checked");
    expect(findings[0]!.message).toContain("src/C0.vue, src/C1.svelte, src/C2.vue, src/C3.svelte, src/C4.vue, +2 more");
  });
});

describe("scanHtml", () => {
  it("terminates on malformed markup", () => {
    for (const bad of ["<", "<p", '<p style="color:#fff', "<p = = style=x>", "</", "<!--", "<style>", "<style>a", "< p>", "<p/ / style='a'//>", "<a =>", "</div></div>"]) {
      expect(() => scanHtml(bad), bad).not.toThrow();
    }
    const text = "<style>.a{}"; // unclosed raw text runs to the end of the file, as in browsers
    expect(scanHtml(text).styles).toEqual([{ start: 7, end: text.length }]);
  });
});
