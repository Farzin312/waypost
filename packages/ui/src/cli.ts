#!/usr/bin/env node
import { readFileSync } from "node:fs";
import { Command, InvalidArgumentError, Option } from "commander";

const pkg = JSON.parse(readFileSync(new URL("../package.json", import.meta.url), "utf8")) as { version: string };

const format = () => new Option("--format <format>", "output format").choices(["text", "json"]).default("text");
const positiveInt = (v: string) => {
  const n = Number(v);
  if (!Number.isInteger(n) || n < 1) throw new InvalidArgumentError("must be a positive integer");
  return n;
};

// Commands pull in Playwright, sharp and the syntax tooling, so each action imports only its own module.
// Keep static imports here light: --version and help must not load command code (tests/startup.test.ts).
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
  .option("--with-design-docs", "also scaffold design/shape.md, a compact UX brief (an existing one is kept)")
  .option("--story", "also scaffold design/story.md for narrative, brand or game work (implies --with-design-docs)")
  .action((o) =>
    run(async () =>
      (await import("./commands/init.js")).runInit({ dir: o.dir, force: o.force, withDesignDocs: o.withDesignDocs, story: o.story }),
    )(),
  );

program
  .command("static")
  .description("static token/shell/Tailwind/DESIGN.md/DTCG checks with a per-finding baseline ratchet")
  .option("--dir <dir>", "project root", ".")
  .option("--contract <path>", "contract path (relative to --dir)", "ui/contract.v1.yaml")
  .option("--base-ref <ref>", "enforce the CI policy floor against this git ref (or $WAYPOST_BASE_SHA, then $WAYPOST_BASE_REF)")
  .option("--update-baseline", "write the initial baseline, or shrink existing entries to live counts")
  .option("--accept-new", "with --update-baseline: also record new findings (explicit, reviewable expansion)")
  .option("--allow-floor-override", "downgrade policy-floor errors to warnings for an intentional, reviewed change")
  .option("--strict-sync", "escalate sync advisories (ui_unregistered_routes, ui_baseline_shrink) from info to warning")
  .option("--report <path>", "write the Waypost JSON report here (default: $WAYPOST_REPORT_PATH)")
  .addOption(format())
  .action((o) =>
    run(async () =>
      (await import("./commands/static.js")).runStatic({
        strictSync: o.strictSync,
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
  .description("headless Chromium + axe: overflow, clipping, overlap, target size, focus, WCAG 2.2 AA, style census, picture sharpness, captures")
  .option("--dir <dir>", "project root", ".")
  .option("--contract <path>", "contract path (relative to --dir)", "ui/contract.v1.yaml")
  .option("--url <baseUrl>", "base URL of the running app (or probe.base_url / $WAYPOST_UI_BASE_URL)")
  .option("--routes <list>", "comma-separated routes, e.g. /,/app (default: contract routes)")
  .option("--viewports <list>", "comma-separated viewports, e.g. 1440x900,390x844")
  .addOption(new Option("--only <part>", "run one part: sharpness (pictures, films and canvases) or audits (everything else)").choices(["sharpness", "audits"]))
  .option("--screens <list>", "sharpness: comma-separated screens, e.g. 1728x1117@2,390x844@3 or \"1728x1117@2 zoom 150%\" (default: probe.sharpness)")
  .option("--storage-state <path>", "Playwright storageState JSON (cookies/localStorage) for auth-gated routes")
  .option("--color-schemes <list>", "comma-separated color schemes to audit each route under, e.g. light,dark")
  .option("--sheet <out.png>", "stitch all captures into a labelled contact sheet")
  .option("--out-dir <dir>", "where screenshots + ARIA snapshots go", ".waypost-ui/probe")
  .option("--report <path>", "write the Waypost JSON report here (default: $WAYPOST_REPORT_PATH)")
  .addOption(format())
  .action((o) =>
    run(async () =>
      (await import("./commands/probe.js")).runProbe({
        dir: o.dir,
        contract: o.contract,
        url: o.url,
        routes: o.routes,
        viewports: o.viewports,
        only: o.only,
        screens: o.screens,
        storageState: o.storageState,
        colorSchemes: o.colorSchemes,
        sheet: o.sheet,
        outDir: o.outDir,
        report: o.report,
        format: o.format,
      }),
    )(),
  );

program
  .command("sync")
  .description(
    "detect contract/debt drift: unregistered or stale routes (Next.js App/Pages Router, Expo Router, monorepo apps/*), " +
      "dead token/shell/art-slot entries, expired UI crutches, and a shrinkable/graduatable baseline. " +
      "Preview by default; --check exits 1 on drift; --apply updates the contract (comments preserved) and tightens the baseline.",
  )
  .option("--dir <dir>", "project root", ".")
  .option("--contract <path>", "contract path (relative to --dir)", "ui/contract.v1.yaml")
  .addOption(new Option("--check", "exit 1 when actionable drift exists (CI gate)").conflicts("apply"))
  .addOption(new Option("--apply", "register routes, prune dead entries, tighten/graduate the baseline").conflicts("check"))
  .addOption(format())
  .action((o) =>
    run(async () =>
      (await import("./commands/sync.js")).runSync({ dir: o.dir, contract: o.contract, check: o.check, apply: o.apply, format: o.format }),
    )(),
  );

program
  .command("sheet")
  .description("composite PNG captures into one labelled contact sheet (sharp)")
  .requiredOption("--inputs <globOrDir>", "directory or glob of PNG files")
  .requiredOption("--out <out.png>", "output PNG path")
  .option("--columns <n>", "number of columns", positiveInt)
  .option("--title <text>", "optional sheet title")
  .action((o) =>
    run(async () =>
      (await import("./commands/sheet.js")).runSheet({ inputs: o.inputs, out: o.out, columns: o.columns, title: o.title }),
    )(),
  );

const proto = program.command("proto").description("single-file HTML explorations linked to live tokens");
proto
  .command("new <name>")
  .description("create design/explore/<name>.html linked to the project's tokens CSS")
  .option("--dir <dir>", "project root", ".")
  .option("--tokens <cssPath>", "tokens CSS to link (default: first CSS in contract tokens.sources)")
  .option("--fixture <jsonPath>", "embed a JSON fixture (path relative to --dir) as `fixture` for realistic, dense or hostile data")
  .option("--force", "overwrite an existing exploration")
  .action((name: string, o) =>
    run(async () =>
      (await import("./commands/proto.js")).runProtoNew(name, { dir: o.dir, tokens: o.tokens, fixture: o.fixture, force: o.force }),
    )(),
  );
proto
  .command("shoot <htmlPath>")
  .description("screenshot a prototype at each viewport, check overflow/contrast, and build a contact sheet")
  .option("--viewports <list>", "comma-separated viewports", "1440x900,390x844")
  .option("--out <dir>", "screenshot directory (default: .waypost-ui/proto/<name>)")
  .option("--sheet <out.png>", "contact sheet path (default: <out>/<name>.sheet.png)")
  .option("--report <path>", "write the Waypost JSON report here (default: $WAYPOST_REPORT_PATH)")
  .addOption(format())
  .action((htmlPath: string, o) =>
    run(async () =>
      (await import("./commands/proto.js")).runProtoShoot(htmlPath, { viewports: o.viewports, out: o.out, sheet: o.sheet, report: o.report, format: o.format }),
    )(),
  );

program
  .command("upgrade")
  .description(
    "zero-LLM upgrades: refresh ui/contract.v1.yaml to the current v1 schema (--contract, default), " +
      "safe patch/minor UI dependency updates with static verification + automatic rollback (--deps), " +
      "or waypost-ui's own dependencies (--self). Dry-run by default; --apply to write.",
  )
  .option("--dir <dir>", "project root", ".")
  .option("--contract", "non-destructive contract schema refresh (default scope)")
  .option("--deps", "patch/minor UI dependency updates via npm outdated (majors are reported, never applied)")
  .option("--self", "update waypost-ui's own dependencies (source checkout: rebuild + test, rollback on failure)")
  .addOption(new Option("--dry-run", "show the reviewable plan without changing files (default)").conflicts("apply"))
  .addOption(new Option("--apply", "apply the plan safely").conflicts("dryRun"))
  .option("--contract-path <path>", "contract path (relative to --dir)", "ui/contract.v1.yaml")
  .option("--package-dir <dir>", "--deps: npm package dir relative to --dir (default: auto, e.g. apps/web)")
  .option("--all-deps", "--deps: also apply non-UI direct dependencies")
  .option("--verify-script <names>", "--deps: npm scripts to run after install as extra verification, e.g. build,test")
  .option("--allow-dirty", "allow --apply with uncommitted package.json/lockfile changes")
  .addOption(format())
  .action((o) =>
    run(async () =>
      (await import("./commands/upgrade.js")).runUpgrade({
        dir: o.dir,
        contract: o.contract,
        deps: o.deps,
        self: o.self,
        apply: o.apply,
        dryRun: o.dryRun,
        format: o.format,
        contractPath: o.contractPath,
        packageDir: o.packageDir,
        allDeps: o.allDeps,
        verifyScript: o.verifyScript,
        allowDirty: o.allowDirty,
      }),
    )(),
  );

try {
  await program.parseAsync(process.argv);
  process.exitCode = exitCode;
} catch (err) {
  process.stderr.write(`waypost-ui: ${(err as Error).message}\n`);
  process.exitCode = 2;
}
