import YAML, { isMap, isPair, isScalar, isSeq, Pair, Scalar, type Document, type YAMLMap } from "yaml";
import { ContractError, DEFAULT_BASELINE_PATH, DEFAULT_BUDGETS, parseContract } from "../core/contract.js";

/** One planned, reviewable change to `ui/contract.v1.yaml`. */
export interface ContractChange {
  op: "add" | "migrate" | "rename";
  /** Dotted path of the field, e.g. `budgets.max_radii` or `shells[0].owns_heading`. */
  path: string;
  /** New value (add / migrate). */
  value?: unknown;
  /** Previous value (migrate) or previous key (rename). */
  from?: unknown;
  reason: string;
}

export interface ContractPlan {
  changes: ContractChange[];
  /** Upgraded document text (identical to the input when there are no changes). */
  text: string;
  /** True when the upgraded text passes `parseContract`. */
  valid: boolean;
  /** Validation problems remaining after the upgrade (never auto-"fixed" by deleting user data). */
  problems: string[];
  /** Set when the document cannot be upgraded at all (invalid YAML, newer schema, non-mapping). */
  blocked?: string;
}

/** Canonical top-level order used when inserting missing fields (mirrors serializeContract). */
const TOP_ORDER = [
  "schema_version",
  "framework",
  "tokens",
  "art_slots",
  "shells",
  "budgets",
  "routes",
  "baseline",
  "forbid_gradients",
  "rules",
  "crutches",
  "ignore",
  "css",
  "design_md",
  "probe",
];
const TOKEN_ORDER = ["sources", "dtcg_sources", "css_output"];
const BUDGET_ORDER = Object.keys(DEFAULT_BUDGETS);
const SHELL_ORDER = ["id", "file", "routes", "owns_heading"];
const PROBE_ORDER = ["base_url", "art_selectors", "max_focus_steps", "sharpness"];
const CSS_ORDER = ["strict_properties"];

const snake = (k: string) => k.replace(/([a-z0-9])([A-Z])/g, "$1_$2").replace(/-/g, "_").toLowerCase();

function keyOf(p: unknown): string | undefined {
  if (!isPair(p)) return undefined;
  const k = p.key;
  if (isScalar(k)) return String(k.value);
  return typeof k === "string" ? k : undefined;
}

function findPair(map: YAMLMap, key: string): Pair | undefined {
  return map.items.find((p) => keyOf(p) === key) as Pair | undefined;
}

function plain(node: unknown): unknown {
  if (node && typeof node === "object" && "toJSON" in node && typeof (node as { toJSON: unknown }).toJSON === "function")
    return (node as { toJSON: () => unknown }).toJSON();
  return node;
}

/** Insert `key: node` at its canonical position (after the last earlier-ordered key that exists). */
function insertOrdered(map: YAMLMap, order: string[], key: string, node: unknown): void {
  const rank = order.indexOf(key);
  let idx = 0;
  map.items.forEach((p, i) => {
    const r = order.indexOf(keyOf(p) ?? "");
    if (r !== -1 && r < rank) idx = i + 1;
  });
  const pair = new Pair(new Scalar(key), node);
  // Keep a leading header comment attached to the top of the document when inserting at index 0.
  const first = map.items[0];
  if (idx === 0 && first && isScalar(first.key) && first.key.commentBefore) {
    (pair.key as Scalar).commentBefore = first.key.commentBefore;
    first.key.commentBefore = undefined;
    (pair.key as Scalar).spaceBefore = first.key.spaceBefore;
    first.key.spaceBefore = false;
  }
  map.items.splice(idx, 0, pair);
}

/**
 * Keep the comments of a `key: null # note` scalar when it is replaced by a block mapping
 * (the inline note becomes the first line inside the block, so nothing the user wrote is lost).
 */
function withCarriedComments<T extends { commentBefore?: string | null; comment?: string | null }>(node: T, old: unknown): T {
  if (!isScalar(old)) return node;
  const notes = [old.commentBefore, old.comment].filter((c): c is string => typeof c === "string" && c.trim() !== "");
  if (notes.length) node.commentBefore = notes.join("\n");
  return node;
}

function quoted(value: string): Scalar {
  const s = new Scalar(value);
  s.type = Scalar.QUOTE_DOUBLE;
  return s;
}

/** Rename camelCase / kebab-case spellings of known keys (only when the canonical key is absent). */
function renameKeys(map: YAMLMap, known: string[], prefix: string, changes: ContractChange[]): void {
  for (const p of map.items) {
    const k = keyOf(p);
    if (!k || known.includes(k)) continue;
    const s = snake(k);
    if (s === k || !known.includes(s) || findPair(map, s)) continue;
    const scalar = isScalar(p.key) ? p.key : new Scalar(k);
    scalar.value = s;
    p.key = scalar;
    changes.push({ op: "rename", path: prefix + s, from: prefix + k, reason: `legacy key spelling "${k}" → v1 "${s}"` });
  }
}

/** Ensure a nested mapping has every key in `defaults` (adds missing ones only). */
function fillMap(doc: Document, map: YAMLMap, defaults: Record<string, unknown>, order: string[], prefix: string, reason: string, changes: ContractChange[]): void {
  for (const [k, v] of Object.entries(defaults)) {
    if (findPair(map, k)) continue;
    insertOrdered(map, order, k, doc.createNode(v));
    changes.push({ op: "add", path: prefix + k, value: v, reason });
  }
}

/**
 * Plan a non-destructive v1 refresh of a contract document. User values, comments and unknown
 * keys are never removed; only missing v1 fields are added and legacy spellings normalised.
 */
export function planContractUpgrade(text: string, opts: { framework?: string } = {}): ContractPlan {
  const doc = YAML.parseDocument(text, { keepSourceTokens: false });
  if (doc.errors.length) {
    return { changes: [], text, valid: false, problems: [], blocked: `invalid YAML: ${doc.errors[0]!.message.split("\n")[0]}` };
  }
  const changes: ContractChange[] = [];
  if (doc.contents === null || (isScalar(doc.contents) && (doc.contents.value === null || doc.contents.value === ""))) {
    doc.contents = doc.createNode({}) as unknown as typeof doc.contents;
  }
  const root = doc.contents;
  if (!isMap(root)) return { changes: [], text, valid: false, problems: [], blocked: "expected a YAML mapping at the top level" };

  renameKeys(root, TOP_ORDER, "", changes);

  // schema_version
  const sv = findPair(root, "schema_version");
  if (!sv) {
    insertOrdered(root, TOP_ORDER, "schema_version", quoted("1"));
    changes.push({ op: "add", path: "schema_version", value: "1", reason: "missing v1 field" });
  } else {
    const raw = plain(sv.value);
    const isQuotedOne = isScalar(sv.value) && sv.value.value === "1";
    if (!isQuotedOne) {
      const n = Number(raw);
      if (Number.isFinite(n) && n > 1) {
        return { changes: [], text, valid: false, problems: [], blocked: `schema_version ${JSON.stringify(raw)} is newer than this waypost-ui supports ("1"); upgrade waypost-ui instead` };
      }
      const next = quoted("1");
      if (isScalar(sv.value)) {
        next.comment = sv.value.comment;
        next.commentBefore = sv.value.commentBefore;
      }
      sv.value = next;
      changes.push({ op: "migrate", path: "schema_version", from: raw, value: "1", reason: "schema_version must be the string \"1\"" });
    }
  }

  // framework (informational; detected the same way `init` does)
  if (!findPair(root, "framework")) {
    const fw = opts.framework ?? "unknown";
    insertOrdered(root, TOP_ORDER, "framework", fw);
    changes.push({ op: "add", path: "framework", value: fw, reason: "missing v1 field (detected)" });
  }

  // tokens
  const tokenDefaults = { sources: [], dtcg_sources: [], css_output: "" };
  const tokens = findPair(root, "tokens");
  if (!tokens) {
    insertOrdered(root, TOP_ORDER, "tokens", doc.createNode(tokenDefaults));
    changes.push({ op: "add", path: "tokens", value: tokenDefaults, reason: "missing v1 field" });
  } else if (tokens.value === null || (isScalar(tokens.value) && tokens.value.value === null)) {
    tokens.value = withCarriedComments(doc.createNode(tokenDefaults), tokens.value);
    changes.push({ op: "migrate", path: "tokens", from: null, value: tokenDefaults, reason: "empty tokens block → v1 defaults" });
  } else if (isMap(tokens.value)) {
    renameKeys(tokens.value, TOKEN_ORDER, "tokens.", changes);
    fillMap(doc, tokens.value, tokenDefaults, TOKEN_ORDER, "tokens.", "missing v1 field", changes);
  }

  // list fields
  for (const key of ["art_slots", "shells", "routes"]) {
    const pair = findPair(root, key);
    if (!pair) {
      insertOrdered(root, TOP_ORDER, key, doc.createNode([]));
      changes.push({ op: "add", path: key, value: [], reason: "missing v1 field" });
    } else if (pair.value === null || (isScalar(pair.value) && pair.value.value === null)) {
      const comment = isScalar(pair.value) ? pair.value.comment : undefined;
      const seq = doc.createNode([]);
      if (comment) seq.comment = comment;
      pair.value = seq;
      changes.push({ op: "migrate", path: key, from: null, value: [], reason: "null list → []" });
    }
  }

  // shells[i]: explicit routes / owns_heading
  const shells = findPair(root, "shells");
  if (shells && isSeq(shells.value)) {
    shells.value.items.forEach((item, i) => {
      if (!isMap(item)) return;
      renameKeys(item, SHELL_ORDER, `shells[${i}].`, changes);
      fillMap(doc, item, { routes: [], owns_heading: false }, SHELL_ORDER, `shells[${i}].`, "missing v1 shell field (default)", changes);
    });
  }

  // budgets
  const budgets = findPair(root, "budgets");
  if (!budgets) {
    insertOrdered(root, TOP_ORDER, "budgets", doc.createNode({ ...DEFAULT_BUDGETS }));
    changes.push({ op: "add", path: "budgets", value: { ...DEFAULT_BUDGETS }, reason: "missing v1 field (defaults)" });
  } else if (budgets.value === null || (isScalar(budgets.value) && budgets.value.value === null)) {
    budgets.value = withCarriedComments(doc.createNode({ ...DEFAULT_BUDGETS }), budgets.value);
    changes.push({ op: "migrate", path: "budgets", from: null, value: { ...DEFAULT_BUDGETS }, reason: "empty budgets block → v1 defaults" });
  } else if (isMap(budgets.value)) {
    renameKeys(budgets.value, BUDGET_ORDER, "budgets.", changes);
    fillMap(doc, budgets.value, { ...DEFAULT_BUDGETS }, BUDGET_ORDER, "budgets.", "missing v1 budget (default)", changes);
  }

  // baseline
  if (!findPair(root, "baseline")) {
    insertOrdered(root, TOP_ORDER, "baseline", DEFAULT_BASELINE_PATH);
    changes.push({ op: "add", path: "baseline", value: DEFAULT_BASELINE_PATH, reason: "missing v1 field" });
  }

  // Optional extensions: only normalise legacy key spellings, never add them.
  for (const [key, order] of [
    ["probe", PROBE_ORDER],
    ["css", CSS_ORDER],
  ] as const) {
    const p = findPair(root, key);
    if (p && isMap(p.value)) renameKeys(p.value, [...order], `${key}.`, changes);
  }

  const out = changes.length ? doc.toString({ lineWidth: 0, flowCollectionPadding: false }) : text;
  let problems: string[] = [];
  let valid = true;
  try {
    parseContract(out);
  } catch (err) {
    valid = false;
    problems = err instanceof ContractError && err.problems.length ? err.problems : [(err as Error).message];
  }
  return { changes, text: out, valid, problems };
}

export function describeValue(v: unknown): string {
  if (typeof v === "string") return JSON.stringify(v);
  return JSON.stringify(v) ?? String(v);
}
