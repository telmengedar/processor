import { nodeHoldsParts } from "./shapemodel.js";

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
 * Sets one field of a node's JSON body on a copy of the blueprint; an undefined value removes the field.
 * @param blueprint The blueprint to start from.
 * @param symbol The node symbol.
 * @param field The body field name.
 * @param value The new value, or undefined to remove the field.
 */
export function withBodyField(blueprint, symbol, field, value) {
  const next = cloneBlueprint(blueprint);
  const node = next.nodes.find((n) => n.symbol === symbol);
  if (!node) return next;
  if (value === undefined) delete node.body[field];
  else node.body[field] = value;
  return next;
}

/**
 * Puts a removed field back into a node's JSON body at the place it had, after the nearest field before it that is still there, on a copy of the blueprint.
 * @param blueprint The blueprint to start from.
 * @param symbol The node symbol.
 * @param field The body field name.
 * @param value The value to restore.
 * @param order The field names of the body as they stood before the removal.
 */
export function withRestoredField(blueprint, symbol, field, value, order) {
  const next = cloneBlueprint(blueprint);
  const node = next.nodes.find((n) => n.symbol === symbol);
  if (!node) return next;
  const names = Object.keys(node.body).filter((name) => name !== field);
  const at = Math.max(0, ...order.slice(0, Math.max(0, order.indexOf(field))).map((name) => names.indexOf(name) + 1));
  names.splice(at, 0, field);
  node.body = Object.fromEntries(names.map((name) => [name, name === field ? value : node.body[name]]));
  return next;
}

/**
 * Names the pending-text key of one field of a node body.
 * @param symbol The node symbol.
 * @param field The body field name.
 */
export function fieldKey(symbol, field) {
  return `nodefield:${symbol}:${field}`;
}

/** The sentence shown under a field that is empty and waiting for its value. */
export const EMPTY_HINT = 'Empty. Type the value, for example "high" (text in double quotes), 5, true, [1, 2] or {"name": "value"}.';

const SHAPES = 'Write text in double quotes, like "high"; a number as 5; true or false; a list as [1, 2]; an object as {"name": "value"}.';

/**
 * Names the element id of the control of one body field; the field name is percent-encoded so that any name yields an id that is safe inside a selector.
 * @param field The body field name.
 */
export function fieldId(field) {
  return `nf-${encodeURIComponent(field)}`;
}

/**
 * Reads the text of one body field: any JSON value. Empty text is not an error but waits for a value; other text that is not JSON gets an explanation in plain words with an example.
 * @param text The edited text.
 */
export function parseFieldText(text) {
  const trimmed = text.trim();
  if (trimmed === "") return { ok: false, empty: true, error: EMPTY_HINT };
  try {
    return { ok: true, value: JSON.parse(text) };
  } catch (error) {
    if (/^[A-Za-z][\w .-]{0,40}$/.test(trimmed)) return { ok: false, error: `Text must be written in double quotes. Type ${JSON.stringify(trimmed)} instead of ${trimmed}.` };
    const at = /line (\d+) column (\d+)/.exec(error.message);
    return { ok: false, error: `This is not a value the form can read. ${SHAPES}${at ? ` The mistake is near line ${at[1]}, column ${at[2]}.` : ""}` };
  }
}

/**
 * Lists the fields of a node body that hold pending text, in key order.
 * @param invalid The pending invalid texts by key.
 * @param symbol The node symbol.
 */
export function pendingFieldsOf(invalid, symbol) {
  const prefix = fieldKey(symbol, "");
  return Object.keys(invalid).filter((key) => key.startsWith(prefix)).map((key) => key.slice(prefix.length));
}

/**
 * Tells whether a node holds pending text, either in its whole-body area or in one of its field areas.
 * @param invalid The pending invalid texts by key.
 * @param symbol The node symbol.
 */
export function nodeHoldsPending(invalid, symbol) {
  return invalid[`body:${symbol}`] !== undefined || pendingFieldsOf(invalid, symbol).length > 0 || nodeHoldsParts(invalid, symbol);
}

/**
 * Decides how a node's body is edited: pending text pins the mode it was typed in, otherwise the tab's choice applies.
 * @param invalid The pending invalid texts by key.
 * @param symbol The node symbol.
 * @param preferred The tab's choice, form or json.
 */
export function bodyMode(invalid, symbol, preferred) {
  if (invalid[`body:${symbol}`] !== undefined) return "json";
  if (pendingFieldsOf(invalid, symbol).length > 0 || nodeHoldsParts(invalid, symbol)) return "form";
  return preferred;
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
 * Tells how a transition row is chosen: it is the default, it holds a condition, or it carries a name the step picks.
 * @param row The transition row.
 * @param pendingWhen Whether a condition is being typed that does not hold yet.
 */
export function rowMode(row, pendingWhen) {
  if (row.default) return "default";
  return row.when || pendingWhen ? "when" : "name";
}

/**
 * Changes how one transition row is chosen on a copy of the rows; the other two ways are cleared, so the row never holds more than one.
 * @param rows The current rows.
 * @param index The row that changes.
 * @param mode The new way: default, when or name.
 */
export function withMode(rows, index, mode) {
  return rows.map((row, i) => (i === index ? { ...row, default: mode === "default", when: mode === "when" ? row.when : null, name: mode === "name" ? row.name : "" } : row));
}

/**
 * Applies a user edit to a row of a step on a copy of the rows.
 * @param rows The current rows.
 * @param index The row that changed.
 * @param patch The new values of that row.
 */
export function patchRow(rows, index, patch) {
  return rows.map((row, i) => (i === index ? { ...row, ...patch } : row));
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

const PATH_KEY = /^[A-Za-z_][A-Za-z0-9_-]*$/;

/** The pattern a transition name must match, in words. */
export const NAME_RULE = "A name starts with a letter or an underscore and continues with letters, digits, - or _.";

/**
 * Reads the text of a transition predicate: a JSON object with a dotted path and an expected value, as the loader demands.
 * @param text The edited text.
 */
export function parseWhen(text) {
  if (text.trim() === "") return { ok: false, error: 'Enter a condition, for example {"path": "kind", "equals": "reply"}.' };
  let value;
  try {
    value = JSON.parse(text);
  } catch (error) {
    return { ok: false, error: `Not valid JSON: ${error.message}` };
  }
  if (value === null || typeof value !== "object" || Array.isArray(value)) return { ok: false, error: "The predicate must be a JSON object." };
  if (typeof value.path !== "string" || value.path === "" || !value.path.split(".").every((key) => PATH_KEY.test(key))) return { ok: false, error: 'The predicate needs a "path" of keys joined by dots, such as "reply" or "result.kind".' };
  if (!("equals" in value)) return { ok: false, error: 'The predicate needs an "equals" value.' };
  return { ok: true, when: value };
}

/**
 * Reads the text of a transition name, which must match the loader's pattern.
 * @param text The edited text.
 */
export function parseName(text) {
  if (text === "") return { ok: false, error: `Enter a name. ${NAME_RULE}` };
  if (!PATH_KEY.test(text)) return { ok: false, error: NAME_RULE };
  return { ok: true, name: text };
}

/**
 * Reads the text of the maxVisits field: blank removes it, otherwise a whole number within the engine's limits.
 * @param text The edited text.
 * @param limits The lowest and highest allowed value, as the catalogue publishes them.
 * @param limits.low The lowest allowed value.
 * @param limits.high The highest allowed value.
 */
export function parseMaxVisits(text, { low, high }) {
  if (text.trim() === "") return { ok: true, value: undefined };
  const value = Number(text);
  if (!Number.isInteger(value)) return { ok: false, error: `Enter a whole number from ${low} to ${high}, or leave it blank.` };
  if (value < low) return { ok: false, error: `${value} is below the lowest allowed value, ${low}. Enter a whole number from ${low} to ${high}, or leave it blank.` };
  if (value > high) return { ok: false, error: `${value} is above the highest allowed value, ${high}. Enter a whole number from ${low} to ${high}, or leave it blank.` };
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
  const prefixes = [`when:${symbol}:`, `name:${symbol}:`, `whenvalue:${symbol}:`];
  for (const [key, text] of Object.entries(invalid)) {
    const prefix = prefixes.find((p) => key.startsWith(p));
    if (!prefix) {
      next[key] = text;
      continue;
    }
    const index = Number(key.slice(prefix.length));
    if (index === removed) continue;
    next[index > removed ? `${prefix}${index - 1}` : key] = text;
  }
  return next;
}

/**
 * Lists the keys of the transition rows of a step in row order.
 * @param blueprint The blueprint to read.
 * @param symbol The step symbol.
 */
export function rowKeys(blueprint, symbol) {
  return [...keyed(blueprint).edges].filter(([, edge]) => edge.from === symbol && !edge.role).map(([key]) => key);
}

/**
 * Lists the steps and members whose own definition or transitions differ from the base.
 * @param changes The change set of the draft.
 */
export function editedSymbols(changes) {
  const symbols = new Set();
  for (const change of changes) {
    if (change.kind === "node" && change.change !== "removed") symbols.add(change.key);
    if (change.kind === "edge") symbols.add(change.key.split(">")[0]);
  }
  return symbols;
}

/**
 * Names the pending-text key of the name of one declaration row.
 * @param map The declaration map, inputs or outputs.
 * @param index The row index in the map's order.
 */
export function declKey(map, index) {
  return `decl:${map}:${index}`;
}

/**
 * Lists the declarations of a map as name and declaration pairs in the order the draft holds them.
 * @param blueprint The blueprint to read.
 * @param map The declaration map, inputs or outputs.
 */
export function declarationEntries(blueprint, map) {
  const value = blueprint[map];
  return value && typeof value === "object" && !Array.isArray(value) ? Object.entries(value) : [];
}

/**
 * Replaces the declarations of a map on a copy of the blueprint, keeping the order of the pairs.
 * @param blueprint The blueprint to start from.
 * @param map The declaration map, inputs or outputs.
 * @param entries The new name and declaration pairs.
 */
export function withDeclarations(blueprint, map, entries) {
  const next = cloneBlueprint(blueprint);
  next[map] = Object.fromEntries(entries);
  return next;
}

/**
 * Reads the text of a declaration name: a name the loader's pattern accepts that no other row of the same map uses. Empty text waits for a name.
 * @param text The edited text.
 * @param others The names the other rows of the map hold.
 * @param noun The word for one declaration, input or output.
 */
export function parseDeclName(text, others, noun) {
  if (text === "") return { ok: false, empty: true, error: `Empty. Type a name for the ${noun}, for example message.` };
  if (!PATH_KEY.test(text)) return { ok: false, error: NAME_RULE };
  if (others.includes(text)) return { ok: false, error: `Another ${noun} is already called ${text}. Choose a different name.` };
  return { ok: true, name: text };
}

/**
 * Names the pending-text key of the node type of one declaration row.
 * @param map The declaration map, inputs or outputs.
 * @param index The row index in the map's order.
 */
export function declNodeKey(map, index) {
  return `declnode:${map}:${index}`;
}

function moveDecl(invalid, map, move) {
  const next = {};
  const prefixes = [declKey(map, ""), declNodeKey(map, "")];
  for (const [key, text] of Object.entries(invalid)) {
    const prefix = prefixes.find((p) => key.startsWith(p));
    if (!prefix) {
      next[key] = text;
      continue;
    }
    const index = move(Number(key.slice(prefix.length)));
    if (index !== null) next[`${prefix}${index}`] = text;
  }
  return next;
}

/**
 * Re-keys the pending declaration texts of one map after a row was removed: the removed row's texts go and later rows move up.
 * @param invalid The pending invalid texts by key.
 * @param map The declaration map, inputs or outputs.
 * @param removed The index of the removed row.
 */
export function shiftDecl(invalid, map, removed) {
  return moveDecl(invalid, map, (index) => (index === removed ? null : index > removed ? index - 1 : index));
}

/**
 * Re-keys the pending declaration texts of one map after a row was inserted: the rows from the insertion point on move down.
 * @param invalid The pending invalid texts by key.
 * @param map The declaration map, inputs or outputs.
 * @param at The index the new row takes.
 */
export function unshiftDecl(invalid, map, at) {
  return moveDecl(invalid, map, (index) => (index >= at ? index + 1 : index));
}

/**
 * Tells whether a change set alters the process interface, its inputs or outputs.
 * @param changes The change set of the draft.
 */
export function interfaceChanged(changes) {
  return changes.some((change) => change.kind === "field" && (change.key === "inputs" || change.key === "outputs"));
}

/** The sentence that says a publish changes what callers pass and receive. */
export const INTERFACE_TEXT = "The process interface changed: its inputs or outputs differ from the base revision.";
