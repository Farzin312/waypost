import fs from "node:fs";
import path from "node:path";
import { isInside } from "./paths.js";

export interface WritePlan {
  /** Root-relative POSIX path, for messages. */
  rel: string;
  /** Symlink-free absolute path, proven to be inside the real root. */
  abs: string;
  action: "create" | "replace" | "keep";
}

function lstat(p: string): fs.Stats | undefined {
  try {
    return fs.lstatSync(p);
  } catch (err) {
    if ((err as NodeJS.ErrnoException).code === "ENOENT") return undefined;
    throw err;
  }
}

/**
 * Decide how to write `rel` under `root` without touching disk. An existing file is kept unless `force`.
 * Anything that would be written must resolve inside the real root: in-repo symlinks are followed,
 * escaping and dangling ones throw (a dangling link looks "missing" to existsSync, yet writing creates its target).
 */
export function planWrite(root: string, rel: string, force = false): WritePlan {
  const refuse = (why: string): never => {
    throw new Error(`refusing to write ${rel}: ${why}`);
  };
  if (fs.statSync(path.join(root, rel), { throwIfNoEntry: false })?.isFile() && !force) return { rel, abs: path.join(root, rel), action: "keep" };

  const realRoot = fs.realpathSync(root);
  const segments = rel.split("/");
  let abs = realRoot;
  for (const [i, segment] of segments.entries()) {
    const at = segments.slice(0, i + 1).join("/");
    const isLeaf = i === segments.length - 1;
    abs = path.join(abs, segment);
    let st = lstat(abs);
    if (!st) return { rel, abs: path.join(abs, ...segments.slice(i + 1)), action: "create" };
    if (st.isSymbolicLink()) {
      try {
        abs = fs.realpathSync(abs);
      } catch {
        return refuse(`${at} is a dangling symlink`);
      }
      if (!isInside(path.relative(realRoot, abs).split(path.sep).join("/"))) return refuse(`${at} is a symlink that leaves the project`);
      st = fs.statSync(abs);
    }
    if (isLeaf ? !st.isFile() : !st.isDirectory()) return refuse(`${at} is not a ${isLeaf ? "regular file" : "directory"}`);
  }
  return { rel, abs, action: "replace" };
}

/** Execute a plan; returns whether the file was written. Creation is exclusive, so a file that appeared meanwhile is kept. */
export function applyWrite(plan: WritePlan, text: string): boolean {
  if (plan.action === "keep") return false;
  if (plan.action === "create") {
    fs.mkdirSync(path.dirname(plan.abs), { recursive: true });
    try {
      fs.writeFileSync(plan.abs, text, { flag: "wx" });
      return true;
    } catch (err) {
      if ((err as NodeJS.ErrnoException).code === "EEXIST") return false;
      throw err;
    }
  }
  const tmp = `${plan.abs}.waypost-ui-${process.pid}.tmp`;
  try {
    fs.writeFileSync(tmp, text, { flag: "wx", mode: fs.statSync(plan.abs).mode });
    fs.renameSync(tmp, plan.abs);
  } catch (err) {
    if ((err as NodeJS.ErrnoException).code !== "EEXIST") fs.rmSync(tmp, { force: true });
    throw err;
  }
  return true;
}
