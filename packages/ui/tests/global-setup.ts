import { execSync } from "node:child_process";
import fs from "node:fs";
import os from "node:os";
import path from "node:path";
import { fileURLToPath } from "node:url";

/** Build once so CLI tests exercise the real compiled binary (dist/cli.js). */
export default function setup(): () => void {
  const root = path.resolve(path.dirname(fileURLToPath(import.meta.url)), "..");
  execSync("npm run build --silent", { cwd: root, stdio: "inherit" });
  const started = Date.now();
  return () => {
    // Remove fixture repos created by this run (tests/helpers.ts makeRepo → $TMPDIR/wpui-*).
    for (const name of fs.readdirSync(os.tmpdir())) {
      if (!name.startsWith("wpui-")) continue;
      const dir = path.join(os.tmpdir(), name);
      if (fs.statSync(dir).ctimeMs >= started - 1000) fs.rmSync(dir, { recursive: true, force: true });
    }
  };
}
