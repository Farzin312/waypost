import fs from "node:fs";
import path from "node:path";
import type { Contract } from "./contract.js";
import { isPathPattern, matchCount } from "./files.js";
import { gitHistoricRouterFiles } from "./git.js";
import { discoverRoutes, matchDiscovered, normalizeDeclaredRoute, routesFromFileList, type DiscoveredRoute } from "./routes.js";

export type DriftKind =
  | "unregistered_route"
  | "stale_route"
  | "stale_token_source"
  | "stale_shell_file"
  | "empty_art_slot"
  | "expired_ui_crutch"
  | "baseline_shrink"
  | "baseline_graduate";

/** One piece of contract/debt drift. `fixable` items are resolved by `sync --apply`. */
export interface DriftItem {
  kind: DriftKind;
  message: string;
  /** Contract field the item refers to, e.g. `routes`, `tokens.sources`, `shells[1].file`. */
  field?: string;
  /** The contract value (route path, glob, file, crutch id…). */
  target?: string;
  /** Backing source file (discovered page for routes). */
  file?: string;
  review_after?: string;
  actionable: boolean;
  fixable: boolean;
}

export interface ContractDrift {
  discovered: DiscoveredRoute[];
  items: DriftItem[];
}

/** Dated exemptions (`crutches`, `art_slots[].review_after`, `rules.*.review_after`) whose review date has passed. */
export function expiredCrutches(contract: Contract, today: string): DriftItem[] {
  const out: DriftItem[] = [];
  const expired = (d: string | undefined): d is string => typeof d === "string" && d < today;
  for (const c of contract.crutches) {
    if (expired(c.review_after))
      out.push({
        kind: "expired_ui_crutch",
        field: "crutches",
        target: c.id,
        review_after: c.review_after,
        message: `UI crutch "${c.id}" (${c.summary}) was due for review on ${c.review_after}. Remove the workaround, or re-justify it with a new review_after.`,
        actionable: true,
        fixable: false,
      });
  }
  for (const a of contract.art_slot_entries) {
    if (expired(a.review_after))
      out.push({
        kind: "expired_ui_crutch",
        field: "art_slots",
        target: a.pattern,
        review_after: a.review_after,
        message: `Art slot "${a.pattern}"${a.reason ? ` (${a.reason})` : ""} was due for review on ${a.review_after}. Confirm it is still bespoke art (bump review_after) or remove the exemption.`,
        actionable: true,
        fixable: false,
      });
  }
  for (const [code, date] of Object.entries(contract.rule_reviews)) {
    if (expired(date))
      out.push({
        kind: "expired_ui_crutch",
        field: "rules",
        target: code,
        review_after: date,
        message: `Rule override rules.${code}: ${contract.rules[code]} was due for review on ${date}. Restore the default severity, or re-justify it with a new review_after.`,
        actionable: true,
        fixable: false,
      });
  }
  return out;
}

/**
 * Contract drift that needs no static scan: route registration, dead file references
 * and expired crutches. Deterministic and read-only.
 */
export function contractDrift(root: string, contract: Contract, today: string): ContractDrift {
  const items: DriftItem[] = [];
  const discovered = discoverRoutes(root, contract.framework);

  // Routes ------------------------------------------------------------------
  const declared = contract.routes.map((r) => normalizeDeclaredRoute(r.path));
  const declaredSet = new Set(declared);
  const staticRoutes = [...new Map(discovered.filter((d) => !d.dynamic).map((d) => [d.route, d])).values()];
  for (const d of staticRoutes) {
    if (declaredSet.has(d.route)) continue;
    items.push({
      kind: "unregistered_route",
      field: "routes",
      target: d.route,
      file: d.file,
      message: `Route ${d.route} (${d.file}) is not registered in routes[], so \`waypost-ui probe\` never audits it.`,
      actionable: true,
      fixable: true,
    });
  }
  // Only judge staleness when the repo actually uses file-system routing.
  if (discovered.length && contract.framework !== "html") {
    // Evidence that a route WAS file-backed: a page for it in HEAD or anywhere in git history.
    let historic: DiscoveredRoute[] | null | undefined;
    const previouslyMapped = (p: string): DiscoveredRoute | undefined => {
      if (historic === undefined) {
        const files = gitHistoricRouterFiles(root);
        historic = files ? routesFromFileList(root, files, contract.framework) : null;
      }
      return historic ? matchDiscovered(historic, p) : undefined;
    };
    contract.routes.forEach((r, i) => {
      if (r.custom || matchDiscovered(discovered, r.path)) return;
      const was = previouslyMapped(r.path);
      items.push(
        was
          ? {
              kind: "stale_route",
              field: `routes[${i}]`,
              target: r.path,
              file: was.file,
              message: `Declared route ${r.path} has no backing page any more (${was.file} was removed).`,
              actionable: true,
              fixable: true,
            }
          : {
              // Never auto-deleted: it may be served by rewrites/middleware/a proxy.
              kind: "stale_route",
              field: `routes[${i}]`,
              target: r.path,
              message: `Declared route ${r.path} has no matching app/pages/Expo Router file and was never file-backed in git history. If it is served by rewrites/middleware, mark it \`custom: true\`; otherwise remove it by hand (sync --apply will not delete it).`,
              actionable: true,
              fixable: false,
            },
      );
    });
  }

  // Dead file references ------------------------------------------------------
  const tokenFields: Array<[string, string[]]> = [
    ["tokens.sources", contract.tokens.sources],
    ["tokens.dtcg_sources", contract.tokens.dtcg_sources],
    ["tokens.css_output", contract.tokens.css_output ? [contract.tokens.css_output] : []],
  ];
  for (const [field, entries] of tokenFields) {
    for (const e of entries) {
      if (matchCount(root, e) > 0) continue;
      items.push({
        kind: "stale_token_source",
        field,
        target: e,
        message: `${field} entry "${e}" matches no files on disk.`,
        actionable: true,
        fixable: true,
      });
    }
  }
  contract.shells.forEach((s, i) => {
    if (fs.existsSync(path.join(root, s.file))) return;
    items.push({
      kind: "stale_shell_file",
      field: `shells[${i}].file`,
      target: s.id,
      file: s.file,
      message: `Shell "${s.id}" points at ${s.file}, which does not exist.`,
      actionable: true,
      fixable: true,
    });
  });
  for (const a of contract.art_slot_entries.length ? contract.art_slot_entries : contract.art_slots.map((pattern) => ({ pattern }))) {
    // Bare component names (`HeroArt`) are not file globs.
    if (!isPathPattern(a.pattern) || matchCount(root, a.pattern) > 0) continue;
    items.push({
      kind: "empty_art_slot",
      field: "art_slots",
      target: a.pattern,
      message: `Art slot "${a.pattern}" matches no files on disk.`,
      actionable: true,
      fixable: true,
    });
  }

  items.push(...expiredCrutches(contract, today));
  return { discovered, items };
}
