const MEMORY_KEYS = new Set(["root", "anchor", "type", "access"]);
const ITEM_KEYS = new Set(["key", "value", "node", "required", "toolResult"]);

/** The kinds of literal a form offers, in the order the choice lists them, with their words. */
export const LITERALS = [
  ["text", "text"],
  ["number", "number"],
  ["boolean", "true or false"],
  ["json", "JSON"],
];

const isObject = (value) => value !== null && typeof value === "object" && !Array.isArray(value);

/**
 * Reads a value as a binding: an object with exactly a source and a path, both text. Returns null for anything else.
 * @param value Any JSON value.
 */
export function bindingOf(value) {
  if (!isObject(value)) return null;
  const keys = Object.keys(value);
  return keys.length === 2 && typeof value.source === "string" && typeof value.path === "string" ? { source: value.source, path: value.path } : null;
}

/**
 * Tells whether a value holds a binding anywhere inside it, well formed or not: an object with a source key.
 * @param value Any JSON value.
 */
export function holdsSource(value) {
  if (Array.isArray(value)) return value.some(holdsSource);
  if (!isObject(value)) return false;
  return Object.hasOwn(value, "source") || Object.values(value).some(holdsSource);
}

/**
 * Names the kind of literal a value is: text, number, boolean, or json for everything else.
 * @param value Any JSON value.
 */
export function literalKind(value) {
  if (typeof value === "string") return "text";
  if (typeof value === "number") return "number";
  if (typeof value === "boolean") return "boolean";
  return "json";
}

/**
 * Gives the value a literal starts with when the user chooses its kind: the empty text, zero, true, or an empty object.
 * @param kind The literal kind.
 */
export function startLiteral(kind) {
  return { text: "", number: 0, boolean: true, json: {} }[kind];
}

/**
 * Reads the text of a number literal.
 * @param text The edited text.
 */
export function parseNumberText(text) {
  const trimmed = text.trim();
  if (trimmed === "") return { ok: false, empty: true, error: "Empty. Type a number such as 5 or 0.5." };
  const value = Number(trimmed);
  if (!Number.isFinite(value)) return { ok: false, error: "This is not a number. Type a number such as 5 or 0.5." };
  return { ok: true, value };
}

function valueReason(value) {
  if (bindingOf(value) || typeof value !== "object" || value === null) return "";
  return holdsSource(value) ? "an entry holds bindings inside an object or a list, or a binding that is not just a source and a path" : "";
}

/**
 * Tells whether the form can express a value of a field's shape without changing it, and if not, why in one sentence.
 * @param shape The shape the catalogue names for the field.
 * @param value The value the body holds.
 */
export function expressible(shape, value) {
  if (shape === "binding-value") {
    if (bindingOf(value)) return { ok: true };
    if (isObject(value) && Object.hasOwn(value, "source")) return { ok: false, reason: "This value has a source but is not exactly a source and a path, so it is shown as JSON." };
    if (isObject(value)) return mapReason(value);
    return holdsSource(value) ? { ok: false, reason: "This value holds a binding that is not just a source and a path." } : { ok: true };
  }
  if (shape === "binding-map") return isObject(value) && !Object.hasOwn(value, "source") ? mapReason(value) : { ok: false, reason: "This is not a set of named values, so it is shown as JSON." };
  if (shape === "context-list") return listReason(value);
  if (shape === "model-name") return typeof value === "string" ? { ok: true } : { ok: false, reason: "The model is not text, so it is shown as JSON." };
  if (shape === "thinking") return typeof value === "boolean" || typeof value === "string" ? { ok: true } : { ok: false, reason: "Thinking is neither on or off nor a name, so it is shown as JSON." };
  if (shape === "memory-target") return memoryReason(value);
  return { ok: false, reason: "" };
}

function mapReason(map) {
  const bad = Object.entries(map).find(([, value]) => valueReason(value) !== "");
  return bad ? { ok: false, reason: `The entry ${bad[0]} holds bindings inside an object or a list, which the form does not edit, so the field is shown as JSON.` } : { ok: true };
}

function listReason(list) {
  if (!Array.isArray(list)) return { ok: false, reason: "The context is not a list, so it is shown as JSON." };
  for (const [index, item] of list.entries()) {
    if (!isObject(item) || Object.keys(item).some((key) => !ITEM_KEYS.has(key)) || typeof item.key !== "string") return { ok: false, reason: `Item ${index + 1} of the context has a form the editor does not read, so the field is shown as JSON.` };
    if (Object.hasOwn(item, "node") === Object.hasOwn(item, "value")) return { ok: false, reason: `Item ${index + 1} of the context names a node or a value, not both and not neither, so the field is shown as JSON.` };
    if (Object.hasOwn(item, "node") && !(isObject(item.node) && Object.keys(item.node).length === 1 && typeof item.node.nodeRef === "string")) return { ok: false, reason: `Item ${index + 1} of the context names its node in a way the editor does not read, so the field is shown as JSON.` };
    if (Object.hasOwn(item, "value") && valueReason(item.value) !== "") return { ok: false, reason: `Item ${index + 1} of the context holds bindings inside an object or a list, so the field is shown as JSON.` };
    if ((Object.hasOwn(item, "required") && typeof item.required !== "boolean") || (Object.hasOwn(item, "toolResult") && typeof item.toolResult !== "boolean")) return { ok: false, reason: `Item ${index + 1} of the context has a flag that is not true or false, so the field is shown as JSON.` };
  }
  return { ok: true };
}

function memoryReason(value) {
  if (!isObject(value) || Object.keys(value).some((key) => !MEMORY_KEYS.has(key))) return { ok: false, reason: "The memory target has a form the editor does not read, so it is shown as JSON." };
  for (const part of ["root", "anchor"]) if (Object.hasOwn(value, part) && !(isObject(value[part]) && Object.keys(value[part]).length === 1 && typeof value[part].nodeRef === "string")) return { ok: false, reason: `The ${part} of the memory target is not a node reference, so it is shown as JSON.` };
  if (Object.hasOwn(value, "type") && typeof value.type !== "string") return { ok: false, reason: "The type of the memory target is not text, so it is shown as JSON." };
  if (Object.hasOwn(value, "access") && !Number.isInteger(value.access)) return { ok: false, reason: "The access of the memory target is not a whole number, so it is shown as JSON." };
  return { ok: true };
}

/**
 * Lists the entries of a map in the order the body holds them.
 * @param map A plain object.
 */
export function entriesOf(map) {
  return isObject(map) ? Object.entries(map) : [];
}

/**
 * Builds a copy of a map from entry pairs, keeping their order.
 * @param entries The name and value pairs.
 */
export function mapOf(entries) {
  return Object.fromEntries(entries);
}

/**
 * Names the pending-text key of one part of one row of a shape form.
 * @param symbol The node symbol.
 * @param field The body field.
 * @param index The row index.
 * @param part The part of the row: name or value.
 */
export function partKey(symbol, field, index, part) {
  return `part:${symbol}:${field}:${index}:${part}`;
}

/**
 * Names the element id of one part of one row of a shape form; the field is percent-encoded so the id is safe inside a selector.
 * @param field The body field.
 * @param index The row index.
 * @param part The part of the row.
 */
export function partId(field, index, part) {
  return `sf-${encodeURIComponent(field)}-${index}-${part}`;
}

/**
 * Splits a part key into its node symbol, field, row and part.
 * @param key The pending-text key.
 */
export function readPartKey(key) {
  const [, symbol, field, index, part] = key.split(":");
  return { symbol, field, index: Number(index), part };
}

function ownParts(invalid, symbol, field) {
  const prefix = `part:${symbol}:${field}:`;
  return Object.keys(invalid).filter((key) => key.startsWith(prefix));
}

/**
 * Tells whether a field of a node holds pending text in one of the parts of its form.
 * @param invalid The pending texts by key.
 * @param symbol The node symbol.
 * @param field The body field.
 */
export function fieldHoldsParts(invalid, symbol, field) {
  return ownParts(invalid, symbol, field).length > 0;
}

/**
 * Tells whether a node holds pending text in the parts of any of its form fields.
 * @param invalid The pending texts by key.
 * @param symbol The node symbol.
 */
export function nodeHoldsParts(invalid, symbol) {
  const prefix = `part:${symbol}:`;
  return Object.keys(invalid).some((key) => key.startsWith(prefix));
}

/**
 * Drops every pending part of one field, as when the user removes the field.
 * @param invalid The pending texts by key.
 * @param symbol The node symbol.
 * @param field The body field.
 */
export function dropParts(invalid, symbol, field) {
  const next = { ...invalid };
  for (const key of ownParts(invalid, symbol, field)) delete next[key];
  return next;
}

/**
 * Re-keys the pending parts of one field after a row was removed: the removed row's texts go and later rows move up.
 * @param invalid The pending texts by key.
 * @param symbol The node symbol.
 * @param field The body field.
 * @param removed The index of the removed row.
 */
export function shiftParts(invalid, symbol, field, removed) {
  const next = { ...invalid };
  const own = ownParts(invalid, symbol, field);
  for (const key of own) delete next[key];
  for (const key of own) {
    const { index, part } = readPartKey(key);
    if (index === removed) continue;
    next[partKey(symbol, field, index > removed ? index - 1 : index, part)] = invalid[key];
  }
  return next;
}

/**
 * Reads a pending name of a row: it must not be empty and no other row may use it when the rows are named entries.
 * @param text The edited text.
 * @param others The names the other rows hold.
 * @param noun The word for one row.
 */
export function parseRowName(text, others, noun) {
  if (text.trim() === "") return { ok: false, empty: true, error: `Empty. Type a name for the ${noun}.` };
  if (others.includes(text)) return { ok: false, error: `Another ${noun} is already called ${text}. Choose a different name.` };
  return { ok: true, name: text };
}

/**
 * Reads the predicate of a transition as a path and an expected value when the form can show it: an object with a text path and an equals key.
 * @param row The transition row, with its predicate or null.
 * @param pending The text typed into the predicate that does not hold yet, or undefined.
 */
export function whenParts(row, pending) {
  const source = pending !== undefined ? safeParse(pending) : row.when;
  if (pending !== undefined && pending.trim() === "") return { ok: true, path: "", equals: "" };
  if (isObject(source) && typeof source.path === "string" && Object.hasOwn(source, "equals") && Object.keys(source).length === 2) return { ok: true, path: source.path, equals: source.equals };
  return { ok: false, path: "", equals: "" };
}

function safeParse(text) {
  try {
    return JSON.parse(text);
  } catch {
    return undefined;
  }
}

/**
 * Gives what a form field starts with when the user adds it: the value, the control to focus and the parts that wait empty until the user fills them.
 * Returns null for a shape that has no form, which is added as an empty text area instead.
 * @param shape The shape the catalogue names for the field.
 * @param field The body field.
 * @param members How many data members the process holds, which decides whether a memory target draws its pickers.
 */
export function starterOf(shape, field, members = 0) {
  if (shape === "binding-map" || shape === "binding-value") return { value: {}, focus: partId(field, "add", "entry"), empty: [] };
  if (shape === "context-list") return { value: [], focus: partId(field, "add", "item"), empty: [] };
  if (shape === "model-name") return { value: undefined, focus: partId(field, 0, "text"), empty: [[0, "text"]] };
  if (shape === "thinking") return { value: false, focus: partId(field, 0, "kind"), empty: [] };
  if (shape === "memory-target") return { value: {}, focus: partId(field, 0, members > 0 ? "root" : "type"), empty: [] };
  return null;
}

/**
 * Re-keys the pending parts of one field after a row was inserted: the rows from the insertion point on move down.
 * @param invalid The pending texts by key.
 * @param symbol The node symbol.
 * @param field The body field.
 * @param at The index the restored row takes.
 */
export function unshiftParts(invalid, symbol, field, at) {
  const next = { ...invalid };
  const own = ownParts(invalid, symbol, field);
  for (const key of own) delete next[key];
  for (const key of own) {
    const { index, part } = readPartKey(key);
    next[partKey(symbol, field, index >= at ? index + 1 : index, part)] = invalid[key];
  }
  return next;
}

/**
 * Lists the body fields of a node that hold pending parts, in key order and without repeats.
 * @param invalid The pending texts by key.
 * @param symbol The node symbol.
 */
export function partFieldsOf(invalid, symbol) {
  const prefix = `part:${symbol}:`;
  return [...new Set(Object.keys(invalid).filter((key) => key.startsWith(prefix)).map((key) => readPartKey(key).field))];
}

/**
 * Says why a field cannot be shown as JSON yet: its form holds text that is empty or text that is not valid.
 * Returns an empty text when the field holds no pending part.
 * @param invalid The pending texts by key.
 * @param symbol The node symbol.
 * @param field The body field.
 */
export function holdReason(invalid, symbol, field) {
  const keys = ownParts(invalid, symbol, field);
  if (keys.length === 0) return "";
  return keys.every((key) => invalid[key].trim() === "") ? "Fill in or remove the empty entries first; the field cannot be shown as JSON while they are empty." : "Fix the entries marked invalid first; the field cannot be shown as JSON while they are not valid.";
}

/**
 * Names the article that goes before a word, an before a vowel and a otherwise.
 * @param word The word that follows.
 */
export function articleFor(word) {
  return /^[aeiou]/i.test(word) ? "an" : "a";
}
