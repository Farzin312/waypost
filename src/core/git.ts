import { execFileSync } from "node:child_process";

/** `git show <ref>:./<rel>` from `root`; undefined when the file/ref doesn't exist. */
export function gitShow(root: string, ref: string, rel: string): string | undefined {
  if (!/^[\w./@^~{}-]+$/.test(ref) || ref.startsWith("-")) throw new Error(`refusing suspicious git ref "${ref}"`);
  try {
    return execFileSync("git", ["show", `${ref}:./${rel.replace(/^\.\//, "")}`], {
      cwd: root,
      encoding: "utf8",
      stdio: ["ignore", "pipe", "pipe"],
      maxBuffer: 64 * 1024 * 1024,
    });
  } catch {
    return undefined;
  }
}

export function gitRefExists(root: string, ref: string): boolean {
  try {
    execFileSync("git", ["rev-parse", "--verify", "--quiet", `${ref}^{commit}`], { cwd: root, stdio: "ignore" });
    return true;
  } catch {
    return false;
  }
}
