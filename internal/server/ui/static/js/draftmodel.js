const STEP_TYPE = "process-step";
const PARTS = new Set(["nodes", "edges"]);

/**
 * Copies a blueprint deeply, so a draft never shares structure with the revision it was read from.
 * @param blueprint The blueprint to copy.
 */
export function cloneBlueprint(blueprint) {
  return JSON.parse(JSON.stringify(blueprint));
}

function canonical(value) {
  if (Array.isArray(value)) return `[${value.map(canonical).join(",")}]`;
  if (value && typeof value === "object") {
    return `{${Object.keys(value)
      .sort()
      .map((key) => `${JSON.stringify(key)}:${canonical(value[key])}`)
      .join(",")}}`;
  }
  return JSON.stringify(value === undefined ? null : value);
}

/**
 * Tells whether two JSON values are equal whatever the order of their object keys; an absent value equals null.
 * @param a The first value.
 * @param b The second value.
 */
export function sameValue(a, b) {
  return canonical(a) === canonical(b);
}

function edgeKey(edge, seen) {
  const base = `${edge.from}>${edge.to}${edge.role ? `:${edge.role}` : ""}`;
  const count = (seen.get(base) || 0) + 1;
  seen.set(base, count);
  return count === 1 ? base : `${base}#${count}`;
}

/**
 * Splits a blueprint into the keyed parts a change set and a three-way reapply compare: top-level fields, nodes by symbol and edges by endpoints and role.
 * A repeated endpoint pair gets a numbered key, so no edge is hidden by another.
 * @param blueprint The blueprint to split.
 */
export function keyed(blueprint) {
  const fields = new Map();
  for (const [name, value] of Object.entries(blueprint)) if (!PARTS.has(name)) fields.set(name, value);
  const nodes = new Map();
  for (const node of blueprint.nodes || []) nodes.set(node.symbol, { type: node.type, name: node.name, body: node.body });
  const edges = new Map();
  const seen = new Map();
  for (const edge of blueprint.edges || []) {
    const { from, to, ...rest } = edge;
    edges.set(edgeKey(edge, seen), { from, to, ...rest });
  }
  return { fields, nodes, edges };
}

function describeEdge(key, edge) {
  if (edge.role) return `reference ${edge.from} → ${edge.to} (${edge.role})`;
  return `transition ${edge.from} → ${edge.to}${key.includes("#") ? ` (${key.slice(key.indexOf("#"))})` : ""}`;
}

/**
 * Lists what a working blueprint changes against its base, per node symbol, edge and top-level field.
 * @param base The blueprint the draft started from.
 * @param working The blueprint being edited.
 */
export function changeSet(base, working) {
  const a = keyed(base);
  const b = keyed(working);
  const changes = [];
  for (const [kind, from, to] of [
    ["field", a.fields, b.fields],
    ["node", a.nodes, b.nodes],
    ["edge", a.edges, b.edges],
  ]) {
    for (const key of new Set([...from.keys(), ...to.keys()])) {
      const had = from.has(key);
      const has = to.has(key);
      if (had && has && sameValue(from.get(key), to.get(key))) continue;
      const label = kind === "field" ? `field ${key}` : kind === "node" ? `node ${key}` : describeEdge(key, (to.get(key) || from.get(key)));
      changes.push({ kind, key, label, change: !had ? "added" : !has ? "removed" : "changed" });
    }
  }
  return changes;
}

/**
 * Words a change set in one line per change.
 * @param changes The change set.
 */
export function changeLines(changes) {
  return changes.map((c) => `${c.label} ${c.change}`);
}

/**
 * Sets the body of a node on a copy of the blueprint.
 * @param blueprint The blueprint to start from.
 * @param symbol The node symbol.
 * @param body The new body.
 */
export function withBody(blueprint, symbol, body) {
  const next = cloneBlueprint(blueprint);
  const node = next.nodes.find((n) => n.symbol === symbol);
  if (node) node.body = body;
  return next;
}

/**
 * Sets a top-level field on a copy of the blueprint; an undefined value removes the field.
 * @param blueprint The blueprint to start from.
 * @param name The field name.
 * @param value The new value, or undefined to remove it.
 */
export function withField(blueprint, name, value) {
  const next = cloneBlueprint(blueprint);
  if (value === undefined) delete next[name];
  else next[name] = value;
  return next;
}

/**
 * Lists the transitions out of a step as editable rows, in blueprint order; reference edges are left out.
 * @param blueprint The blueprint to read.
 * @param symbol The step symbol.
 */
export function transitionRows(blueprint, symbol) {
  return blueprint.edges
    .filter((edge) => edge.from === symbol && !edge.role)
    .map((edge) => ({ to: edge.to, name: edge.name || "", when: edge.when || null, default: Boolean(edge.default) }));
}

function edgeOf(from, row) {
  const edge = { from, to: row.to };
  if (row.name) edge.name = row.name;
  if (row.when) edge.when = row.when;
  if (row.default) edge.default = true;
  return edge;
}

/**
 * Replaces the transitions out of a step on a copy of the blueprint; the new rows take the place of the first old one, and references are untouched.
 * @param blueprint The blueprint to start from.
 * @param symbol The step symbol.
 * @param rows The new rows with a target, a label, a predicate or null and a default flag.
 */
export function withTransitions(blueprint, symbol, rows) {
  const next = cloneBlueprint(blueprint);
  const at = next.edges.findIndex((edge) => edge.from === symbol && !edge.role);
  const kept = next.edges.filter((edge) => !(edge.from === symbol && !edge.role));
  const made = rows.map((row) => edgeOf(symbol, row));
  kept.splice(at < 0 ? kept.length : at, 0, ...made);
  next.edges = kept;
  return next;
}

/**
 * Applies a user edit to the rows of a step: the default flag and the predicate exclude each other, and only one row of a step is the default.
 * @param rows The current rows.
 * @param index The row that changed.
 * @param patch The new values of that row.
 */
export function patchRow(rows, index, patch) {
  return rows.map((row, i) => {
    if (i === index) {
      const next = { ...row, ...patch };
      if (patch.default === true) next.when = null;
      if (patch.when) next.default = false;
      return next;
    }
    return patch.default === true ? { ...row, default: false } : row;
  });
}

/**
 * Lists the symbols of the steps of a blueprint.
 * @param blueprint The blueprint to read.
 */
export function stepSymbols(blueprint) {
  return blueprint.nodes.filter((node) => node.type === STEP_TYPE).map((node) => node.symbol);
}

/**
 * Reads the text of an editable body: strings as they are, JSON bodies as indented JSON.
 * @param body The body of a node.
 */
export function bodyToText(body) {
  return typeof body === "string" ? body : JSON.stringify(body, null, 2);
}

/**
 * Reads edited text back into a body of the same shape as the original; a JSON body must stay an object and a step must keep its key.
 * @param original The body the node has now.
 * @param text The edited text.
 * @param type The node type.
 */
export function parseBody(original, text, type) {
  if (typeof original === "string") return { ok: true, body: text };
  let value;
  try {
    value = JSON.parse(text);
  } catch (error) {
    return { ok: false, error: `Not valid JSON: ${error.message}` };
  }
  if (value === null || typeof value !== "object" || Array.isArray(value)) return { ok: false, error: "The body must be a JSON object." };
  if (type === STEP_TYPE && value.key !== original.key) return { ok: false, error: "The step key is the symbol; renaming is not supported." };
  return { ok: true, body: value };
}

/**
 * Reads the text of a transition predicate: blank is no predicate, otherwise a JSON object with a path and an expected value.
 * @param text The edited text.
 */
export function parseWhen(text) {
  if (text.trim() === "") return { ok: true, when: null };
  let value;
  try {
    value = JSON.parse(text);
  } catch (error) {
    return { ok: false, error: `Not valid JSON: ${error.message}` };
  }
  if (value === null || typeof value !== "object" || Array.isArray(value)) return { ok: false, error: "The predicate must be a JSON object." };
  return { ok: true, when: value };
}

/**
 * Reads the text of the maxVisits field: blank removes it, otherwise a whole number of at least one.
 * @param text The edited text.
 */
export function parseMaxVisits(text) {
  if (text.trim() === "") return { ok: true, value: undefined };
  const value = Number(text);
  if (!Number.isInteger(value) || value < 1) return { ok: false, error: "Enter a whole number of at least 1, or leave it blank." };
  return { ok: true, value };
}

/**
 * Re-keys the pending invalid texts of a step after one of its transition rows was removed.
 * @param invalid The pending invalid texts by key.
 * @param symbol The step symbol.
 * @param removed The index of the removed row.
 */
export function shiftInvalid(invalid, symbol, removed) {
  const next = {};
  const prefix = `when:${symbol}:`;
  for (const [key, text] of Object.entries(invalid)) {
    if (!key.startsWith(prefix)) {
      next[key] = text;
      continue;
    }
    const index = Number(key.slice(prefix.length));
    if (index === removed) continue;
    next[index > removed ? `${prefix}${index - 1}` : key] = text;
  }
  return next;
}
