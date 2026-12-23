import { afterAll } from "vitest";
import { spawn, spawnSync } from "node:child_process";
import fs from "node:fs";
import os from "node:os";
import path from "node:path";
import { fileURLToPath } from "node:url";

export const REPO_ROOT = path.resolve(path.dirname(fileURLToPath(import.meta.url)), "..");
export const CLI = path.join(REPO_ROOT, "dist/cli.js");

// A parallel suite or another checkout may own other wpui-* directories.
// Removed once per file, because cases of one file may run side by side.
const fixtures = new Set<string>();
afterAll(() => {
  for (const dir of fixtures) fs.rmSync(dir, { recursive: true, force: true });
  fixtures.clear();
});

export function makeRepo(files: Record<string, string>, prefix = "wpui-"): string {
  const dir = fs.mkdtempSync(path.join(os.tmpdir(), prefix));
  fixtures.add(dir);
  writeFiles(dir, files);
  return dir;
}

export function writeFiles(dir: string, files: Record<string, string>): void {
  for (const [rel, content] of Object.entries(files)) {
    const abs = path.join(dir, rel);
    fs.mkdirSync(path.dirname(abs), { recursive: true });
    fs.writeFileSync(abs, content);
  }
}

export interface CliResult {
  status: number;
  stdout: string;
  stderr: string;
}

export function runCli(args: string[], opts: { cwd?: string; env?: Record<string, string | undefined> } = {}): CliResult {
  const env: Record<string, string | undefined> = { ...process.env, WAYPOST_REPORT_PATH: undefined, WAYPOST_BASE_REF: undefined, WAYPOST_BASE_SHA: undefined, ...opts.env };
  for (const k of Object.keys(env)) if (env[k] === undefined) delete env[k];
  const res = spawnSync(process.execPath, [CLI, ...args], { cwd: opts.cwd ?? REPO_ROOT, env: env as NodeJS.ProcessEnv, encoding: "utf8", maxBuffer: 64 * 1024 * 1024 });
  return { status: res.status ?? -1, stdout: res.stdout, stderr: res.stderr };
}

/** Non-blocking variant (needed when the test process itself serves HTTP to the CLI). */
export function runCliAsync(args: string[], opts: { cwd?: string; env?: Record<string, string | undefined> } = {}): Promise<CliResult> {
  const env: Record<string, string | undefined> = { ...process.env, WAYPOST_REPORT_PATH: undefined, WAYPOST_BASE_REF: undefined, WAYPOST_BASE_SHA: undefined, ...opts.env };
  for (const k of Object.keys(env)) if (env[k] === undefined) delete env[k];
  return new Promise((resolve, reject) => {
    const child = spawn(process.execPath, [CLI, ...args], { cwd: opts.cwd ?? REPO_ROOT, env: env as NodeJS.ProcessEnv });
    let stdout = "";
    let stderr = "";
    child.stdout.on("data", (d) => (stdout += d));
    child.stderr.on("data", (d) => (stderr += d));
    child.on("error", reject);
    child.on("close", (code) => resolve({ status: code ?? -1, stdout, stderr }));
  });
}

export function git(dir: string, ...args: string[]): string {
  const res = spawnSync("git", args, { cwd: dir, encoding: "utf8" });
  if (res.status !== 0) throw new Error(`git ${args.join(" ")} failed: ${res.stderr}`);
  return res.stdout;
}

export function initGit(dir: string): void {
  git(dir, "init", "-q", "-b", "main");
  git(dir, "config", "user.email", "test@example.com");
  git(dir, "config", "user.name", "waypost-ui tests");
  git(dir, "config", "commit.gpgsign", "false");
}

export function commitAll(dir: string, message: string): void {
  git(dir, "add", "-A");
  git(dir, "commit", "-q", "-m", message);
}

export interface ReportJson {
  schema_version: string;
  findings: Array<{ code: string; severity: string; message: string; path?: string; line?: number }>;
}

export function readJson<T = ReportJson>(file: string): T {
  return JSON.parse(fs.readFileSync(file, "utf8")) as T;
}

/** Assert the strict Waypost report shape; returns the parsed report. */
export function assertWaypostReport(report: ReportJson): ReportJson {
  if (report.schema_version !== "1") throw new Error(`schema_version must be "1", got ${report.schema_version}`);
  if (!Array.isArray(report.findings)) throw new Error("findings must be an array");
  for (const f of report.findings) {
    const keys = Object.keys(f).sort();
    for (const k of keys) if (!["code", "severity", "message", "path", "line"].includes(k)) throw new Error(`unexpected key ${k}`);
    if (!["error", "warning", "info"].includes(f.severity)) throw new Error(`bad severity ${f.severity}`);
    if (typeof f.code !== "string" || !f.code) throw new Error("code must be a non-empty string");
    if (typeof f.message !== "string" || !f.message.trim()) throw new Error("message must be non-empty");
    if (f.path !== undefined && (f.path.startsWith("/") || f.path.includes("\\") || f.path.startsWith("../") || f.path.startsWith("./")))
      throw new Error(`path must be clean repo-relative: ${f.path}`);
    if (f.line !== undefined && (!Number.isInteger(f.line) || f.line < 1)) throw new Error(`line must be a positive integer: ${f.line}`);
  }
  return report;
}
