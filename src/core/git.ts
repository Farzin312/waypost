import { execFileSync } from "node:child_process";

const REF_RE = /^[\w./@^~{}-]+$/;

/**
 * Reject anything that is not a plain revision (`main`, `origin/main`, `HEAD~1`, a SHA, `v1.2@{0}`):
 * leading dashes (option injection), ranges (`a..b`), whitespace and shell/pathspec syntax.
 */
export function assertSafeRef(ref: string): void {
  if (!ref || ref.length > 256 || !REF_RE.test(ref) || ref.startsWith("-") || ref.includes("..") || ref.includes("@{-")) {
    throw new Error(`refusing suspicious git ref "${ref}"`);
  }
}

function git(root: string, args: string[], maxBuffer = 64 * 1024 * 1024): string {
  return execFileSync("git", args, { cwd: root, encoding: "utf8", stdio: ["ignore", "pipe", "pipe"], maxBuffer });
}

/** Resolve `ref` to a commit SHA (validated first, `--end-of-options` so it can never be read as a flag). */
export function gitResolveCommit(root: string, ref: string): string | undefined {
  assertSafeRef(ref);
  try {
    const sha = git(root, ["rev-parse", "--verify", "--quiet", "--end-of-options", `${ref}^{commit}`]).trim();
    return /^[0-9a-f]{40,64}$/.test(sha) ? sha : undefined;
  } catch {
    return undefined;
  }
}

/** True when `ref` resolves to a commit. Throws (never returns false) for a suspicious ref. */
export function gitRefExists(root: string, ref: string): boolean {
  return gitResolveCommit(root, ref) !== undefined;
}

/** A file read from a commit: present, positively absent, or unreadable (fail closed on the latter). */
export type GitFile = { kind: "found"; text: string } | { kind: "absent" } | { kind: "error"; message: string };

const cleanRel = (rel: string) => rel.replace(/\\/g, "/").replace(/^(\.\/)+/, "");

/**
 * Read `rel` (relative to `root`, which may be a subdirectory of the work tree) at `ref`.
 * Distinguishes "the file does not exist on that commit" from "git failed / not a file".
 */
export function gitReadFile(root: string, ref: string, rel: string): GitFile {
  let sha: string | undefined;
  try {
    sha = gitResolveCommit(root, ref);
  } catch (err) {
    return { kind: "error", message: (err as Error).message };
  }
  if (!sha) return { kind: "error", message: `cannot resolve ${ref} to a commit` };
  const p = cleanRel(rel);
  if (!p || p.split("/").includes("..") || p.startsWith("/")) return { kind: "error", message: `refusing path outside the repository: ${rel}` };
  let listing: string;
  try {
    listing = git(root, ["ls-tree", "-z", sha, "--", p]);
  } catch (err) {
    return { kind: "error", message: `git ls-tree failed: ${((err as { stderr?: string }).stderr || (err as Error).message).trim().split("\n")[0]}` };
  }
  const entry = listing.split("\0").find((l) => l.endsWith(`\t${p}`));
  if (!entry) return { kind: "absent" };
  const m = /^(\d+) (\w+) ([0-9a-f]+)\t/.exec(entry);
  if (!m || m[2] !== "blob" || m[1] === "120000") return { kind: "error", message: `${p} on ${ref} is not a regular file` };
  try {
    return { kind: "found", text: git(root, ["cat-file", "blob", m[3]!]) };
  } catch (err) {
    return { kind: "error", message: `git cat-file failed: ${((err as { stderr?: string }).stderr || (err as Error).message).trim().split("\n")[0]}` };
  }
}

/** Back-compat helper: file text at `ref`, or undefined when absent/unreadable. */
export function gitShow(root: string, ref: string, rel: string): string | undefined {
  const r = gitReadFile(root, ref, rel);
  return r.kind === "found" ? r.text : undefined;
}

/** Every file path (relative to `root`) tracked on `ref`; undefined when git fails. */
export function gitListFiles(root: string, ref: string): string[] | undefined {
  const sha = gitResolveCommit(root, ref);
  if (!sha) return undefined;
  try {
    return git(root, ["ls-tree", "-r", "-z", "--name-only", sha], 256 * 1024 * 1024)
      .split("\0")
      .filter(Boolean);
  } catch {
    return undefined;
  }
}

/**
 * Files (relative to `root`) that ever existed in the history of HEAD under router-like folders
 * (`app/`, `pages/`), including ones deleted since. Undefined outside a git work tree.
 */
export function gitHistoricRouterFiles(root: string): string[] | undefined {
  const head = gitListFiles(root, "HEAD");
  if (head === undefined) return undefined;
  let deleted: string[] = [];
  try {
    deleted = git(
      root,
      ["log", "--relative", "--diff-filter=D", "--name-only", "--format=", "-z", "HEAD", "--", ":(glob)**/app/**", ":(glob)**/pages/**"],
      256 * 1024 * 1024,
    )
      .split("\0")
      .map((l) => l.trim())
      .filter(Boolean);
  } catch {
    /* shallow clone / no history: HEAD tree is still evidence */
  }
  return [...new Set([...head, ...deleted])];
}
