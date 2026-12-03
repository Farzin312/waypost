#!/usr/bin/env node
import { readFileSync } from "node:fs";
import { Command, InvalidArgumentError, Option } from "commander";
import { runInit } from "./commands/init.js";
import { runProbe } from "./commands/probe.js";
import { runProtoNew, runProtoShoot } from "./commands/proto.js";
import { runSheet } from "./commands/sheet.js";
import { runStatic } from "./commands/static.js";

const pkg = JSON.parse(readFileSync(new URL("../package.json", import.meta.url), "utf8")) as { version: string };

const format = () => new Option("--format <format>", "output format").choices(["text", "json"]).default("text");
const positiveInt = (v: string) => {
  const n = Number(v);
  if (!Number.isInteger(n) || n < 1) throw new InvalidArgumentError("must be a positive integer");
  return n;
};

let exitCode = 0;
const run = (fn: () => number | Promise<number>) => async () => {
  exitCode = await fn();
};

const program = new Command()
  .name("waypost-ui")
  .description(
    "Deterministic, LLM-free UI quality gate: token discipline, shell ownership, runtime geometry/a11y probes, and contact sheets.\n" +
      "Writes a Waypost report (schema_version \"1\") to --report or $WAYPOST_REPORT_PATH.",
  )
  .version(pkg.version)
  .showHelpAfterError();

program
  .command("init")
  .description("inspect the repo and write ui/contract.v1.yaml (never overwrites without --force)")
  .option("--dir <dir>", "project root", ".")
  .option("--force", "overwrite existing files")
  .option("--with-design-docs", "also scaffold design/shape.md")
  .action((o) => run(() => runInit({ dir: o.dir, force: o.force, withDesignDocs: o.withDesignDocs }))());

program
  .command("static")
  .description("static token/shell/Tailwind/DESIGN.md/DTCG checks with a per-finding baseline ratchet")
  .option("--dir <dir>", "project root", ".")
  .option("--contract <path>", "contract path (relative to --dir)", "ui/contract.v1.yaml")
  .option("--base-ref <ref>", "enforce the CI policy floor against this git ref (or $WAYPOST_BASE_REF)")
  .option("--update-baseline", "write the initial baseline, or shrink existing entries to live counts")
  .option("--accept-new", "with --update-baseline: also record new findings (explicit, reviewable expansion)")
  .option("--allow-floor-override", "downgrade policy-floor errors to warnings for an intentional, reviewed change")
  .option("--report <path>", "write the Waypost JSON report here (default: $WAYPOST_REPORT_PATH)")
  .addOption(format())
  .action((o) =>
    run(() =>
      runStatic({
        dir: o.dir,
        contract: o.contract,
        baseRef: o.baseRef,
        updateBaseline: o.updateBaseline,
        acceptNew: o.acceptNew,
        allowFloorOverride: o.allowFloorOverride,
        report: o.report,
        format: o.format,
      }),
    )(),
  );

program
  .command("probe")
  .description("headless Chromium + axe: overflow, clipping, overlap, target size, focus, WCAG 2.2 AA, style census, captures")
  .option("--dir <dir>", "project root", ".")
  .option("--contract <path>", "contract path (relative to --dir)", "ui/contract.v1.yaml")
  .option("--url <baseUrl>", "base URL of the running app (or probe.base_url / $WAYPOST_UI_BASE_URL)")
  .option("--routes <list>", "comma-separated routes, e.g. /,/app (default: contract routes)")
  .option("--viewports <list>", "comma-separated viewports, e.g. 1440x900,390x844")
  .option("--sheet <out.png>", "stitch all captures into a labelled contact sheet")
  .option("--out-dir <dir>", "where screenshots + ARIA snapshots go", ".waypost-ui/probe")
  .option("--report <path>", "write the Waypost JSON report here (default: $WAYPOST_REPORT_PATH)")
  .addOption(format())
  .action((o) =>
    run(() =>
      runProbe({
        dir: o.dir,
        contract: o.contract,
        url: o.url,
        routes: o.routes,
        viewports: o.viewports,
        sheet: o.sheet,
        outDir: o.outDir,
        report: o.report,
        format: o.format,
      }),
    )(),
  );

program
  .command("sheet")
  .description("composite PNG captures into one labelled contact sheet (sharp)")
  .requiredOption("--inputs <globOrDir>", "directory or glob of PNG files")
  .requiredOption("--out <out.png>", "output PNG path")
  .option("--columns <n>", "number of columns", positiveInt)
  .option("--title <text>", "optional sheet title")
  .action((o) => run(() => runSheet({ inputs: o.inputs, out: o.out, columns: o.columns, title: o.title }))());

const proto = program.command("proto").description("single-file HTML explorations linked to live tokens");
proto
  .command("new <name>")
  .description("create design/explore/<name>.html linked to the project's tokens CSS")
  .option("--dir <dir>", "project root", ".")
  .option("--tokens <cssPath>", "tokens CSS to link (default: first CSS in contract tokens.sources)")
  .option("--force", "overwrite an existing exploration")
  .action((name: string, o) => run(() => runProtoNew(name, { dir: o.dir, tokens: o.tokens, force: o.force }))());
proto
  .command("shoot <htmlPath>")
  .description("screenshot a prototype at each viewport, check overflow/contrast, and build a contact sheet")
  .option("--viewports <list>", "comma-separated viewports", "1440x900,390x844")
  .option("--out <dir>", "screenshot directory (default: .waypost-ui/proto/<name>)")
  .option("--sheet <out.png>", "contact sheet path (default: <out>/<name>.sheet.png)")
  .option("--report <path>", "write the Waypost JSON report here (default: $WAYPOST_REPORT_PATH)")
  .addOption(format())
  .action((htmlPath: string, o) =>
    run(() => runProtoShoot(htmlPath, { viewports: o.viewports, out: o.out, sheet: o.sheet, report: o.report, format: o.format }))(),
  );

try {
  await program.parseAsync(process.argv);
  process.exitCode = exitCode;
} catch (err) {
  process.stderr.write(`waypost-ui: ${(err as Error).message}\n`);
  process.exitCode = 2;
}
