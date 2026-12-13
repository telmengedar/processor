import { cloneBlueprint, parseName } from "./draftmodel.js";

let creationSequence = 0;

/** Mints nonsecret local draft ownership metadata, including on ordinary HTTP origins.
 * @param loadedId An existing identity to avoid; this is not server idempotency or authentication.
 */
export function newCreationId(loadedId = "") {
  let id;
  do { id = `${Date.now().toString(36)}-${Math.random().toString(36).slice(2)}-${++creationSequence}`; } while (id === loadedId);
  return id;
}

/** Makes the model-free starter; no definition is allocated until the user saves. */
export function echoBlueprint() {
  return { version: 2, name: "New process", entry: "return_result", inputs: { text: { type: "string" } }, outputs: { text: { type: "string" } }, nodes: [{ symbol: "return_result", name: "Return input text", type: "process-step", body: { version: 2, key: "return_result", kind: "return", output: { text: { source: "argument", path: "text" } } } }], edges: [] };
}

/** Adds one explicitly configured step and its required catalogue references, without rewiring the draft.
 * @param blueprint The working definition.
 * @param spec The key, kind and explicitly chosen references.
 */
export function addStep(blueprint, { key, kind, references = [] }) {
  const parsed = parseName(key);
  if (!parsed.ok || blueprint.nodes.some((node) => node.symbol === key)) throw new Error("Choose a unique step key starting with a letter or underscore.");
  const next = cloneBlueprint(blueprint);
  const body = { version: 2, key, kind };
  if (kind === "return") body.output = Object.fromEntries(Object.keys(next.outputs || {}).filter((name) => next.inputs?.[name]?.type === next.outputs[name].type).map((name) => [name, { source: "argument", path: name }]));
  if (kind === "code" || kind === "action") body.input = {};
  next.nodes.push({ symbol: key, name: key, type: "process-step", body });
  for (const ref of references) {
    let symbol = `${key}_${ref.role}`;
    while (next.nodes.some((node) => node.symbol === symbol)) symbol += "_";
    next.nodes.push({ symbol, name: symbol, type: ref.type, body: ref.body });
    next.edges.push({ from: symbol, to: key, role: ref.role });
  }
  return next;
}

/** Removes a draft step and its incident edges, requiring a surviving entry; published members are untouched.
 * @param blueprint The working definition.
 * @param key The step to remove.
 * @param replacement The explicitly selected new entry when removing Entry.
 */
export function removeStep(blueprint, key, replacement) {
  const survivors = blueprint.nodes.filter((node) => node.type === "process-step" && node.symbol !== key);
  if (!survivors.length || (blueprint.entry === key && !survivors.some((node) => node.symbol === replacement))) throw new Error("Choose a surviving entry step before removing this step.");
  const next = cloneBlueprint(blueprint);
  next.nodes = next.nodes.filter((node) => node.symbol !== key);
  next.edges = next.edges.filter((edge) => edge.from !== key && edge.to !== key);
  if (next.entry === key) next.entry = replacement;
  if (next.exception === key) delete next.exception;
  return next;
}
