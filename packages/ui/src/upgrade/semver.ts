/**
 * Minimal, dependency-free semver helpers for `waypost-ui upgrade`.
 * Only what is needed to classify npm `outdated` entries; anything that is not
 * a plain `MAJOR.MINOR.PATCH[-pre][+build]` version is treated as unknown and
 * never auto-applied.
 */
export interface SemVer {
  major: number;
  minor: number;
  patch: number;
  prerelease: string[];
  raw: string;
}

const SEMVER_RE = /^v?(0|[1-9]\d*)\.(0|[1-9]\d*)\.(0|[1-9]\d*)(?:-([0-9A-Za-z.-]+))?(?:\+[0-9A-Za-z.-]+)?$/;

export function parseSemver(input: unknown): SemVer | undefined {
  if (typeof input !== "string") return undefined;
  const m = SEMVER_RE.exec(input.trim());
  if (!m) return undefined;
  return {
    major: Number(m[1]),
    minor: Number(m[2]),
    patch: Number(m[3]),
    prerelease: m[4] ? m[4].split(".") : [],
    raw: input.trim().replace(/^v/, ""),
  };
}

function comparePre(a: string[], b: string[]): number {
  if (!a.length && !b.length) return 0;
  if (!a.length) return 1; // release > prerelease
  if (!b.length) return -1;
  for (let i = 0; i < Math.max(a.length, b.length); i++) {
    const x = a[i];
    const y = b[i];
    if (x === undefined) return -1;
    if (y === undefined) return 1;
    const nx = /^\d+$/.test(x);
    const ny = /^\d+$/.test(y);
    if (nx && ny) {
      const d = Number(x) - Number(y);
      if (d) return Math.sign(d);
    } else if (nx !== ny) return nx ? -1 : 1;
    else if (x !== y) return x < y ? -1 : 1;
  }
  return 0;
}

export function compareSemver(a: SemVer, b: SemVer): number {
  return Math.sign(a.major - b.major) || Math.sign(a.minor - b.minor) || Math.sign(a.patch - b.patch) || comparePre(a.prerelease, b.prerelease);
}

export type UpdateKind = "patch" | "minor" | "major";

/**
 * Classify `from → to` using caret (`^`) compatibility, the npm default:
 * - `1.2.3 → 1.2.9` patch, `1.2.3 → 1.4.0` minor, `1.2.3 → 2.0.0` major;
 * - `0.y.z` minors are breaking under caret semantics, so `0.4.0 → 0.5.0` is **major**;
 * - every `0.0.z` change is major.
 * Returns undefined when `to` is not newer than `from`.
 */
export function classifyUpdate(from: SemVer, to: SemVer): UpdateKind | undefined {
  if (compareSemver(to, from) <= 0) return undefined;
  if (to.major !== from.major) return "major";
  if (from.major === 0) {
    if (from.minor === 0) return "major";
    if (to.minor !== from.minor) return "major";
    return "patch";
  }
  if (to.minor !== from.minor) return "minor";
  return "patch";
}
