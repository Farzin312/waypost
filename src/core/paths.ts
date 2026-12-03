import path from "node:path";

/** Normalise any path to a clean, repo-relative, forward-slash path. */
export function toRepoRel(root: string, file: string): string {
  const abs = path.isAbsolute(file) ? file : path.resolve(root, file);
  let rel = path.relative(root, abs).split(path.sep).join("/");
  if (rel.startsWith("./")) rel = rel.slice(2);
  return rel;
}

/** True when `rel` stays inside the root (no `..` escape, not absolute). */
export function isInside(rel: string): boolean {
  return rel !== "" && !rel.startsWith("../") && rel !== ".." && !path.isAbsolute(rel);
}

export function slugify(input: string): string {
  const s = input
    .replace(/^\/+|\/+$/g, "")
    .replace(/[^a-zA-Z0-9]+/g, "-")
    .replace(/^-+|-+$/g, "")
    .toLowerCase();
  return s || "root";
}
