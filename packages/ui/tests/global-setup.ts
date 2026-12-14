import { execSync } from "node:child_process";
import path from "node:path";
import { fileURLToPath } from "node:url";

/** Build once so CLI tests exercise the real compiled binary (dist/cli.js). */
export default function setup(): void {
  const root = path.resolve(path.dirname(fileURLToPath(import.meta.url)), "..");
  execSync("npm run build --silent", { cwd: root, stdio: "inherit" });
}
