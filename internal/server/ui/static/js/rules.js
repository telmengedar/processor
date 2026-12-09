const STEP_IDENTITY = new Set(["version", "key", "kind"]);

function kindsOf(catalogue, version) {
  const table = catalogue && catalogue.stepKinds ? catalogue.stepKinds[String(version)] : null;
  return Array.isArray(table) ? table : null;
}

/**
 * Names the step kinds the catalogue lists for a blueprint version, or null when the catalogue lists none.
 * @param catalogue The catalogue the server published.
 * @param version The blueprint version.
 */
export function stepKindNames(catalogue, version) {
  const kinds = kindsOf(catalogue, version);
  return kinds ? kinds.map((entry) => entry.kind) : null;
}

/**
 * Derives from the catalogue which fields a step body may carry: every field any kind names, minus the fields the step's kind forbids.
 * Returns null when the catalogue lists no kinds for the version, so no rule is known; an unknown kind yields no allowed field.
 * @param catalogue The catalogue the server published.
 * @param version The blueprint version.
 * @param kind The step kind in the body.
 */
export function stepFieldPlan(catalogue, version, kind) {
  const kinds = kindsOf(catalogue, version);
  if (!kinds) return null;
  const named = [];
  for (const entry of kinds) for (const field of [...entry.required, ...entry.forbidden]) if (!named.includes(field) && !STEP_IDENTITY.has(field)) named.push(field);
  const found = kinds.find((entry) => entry.kind === kind);
  if (!found) return { known: false, named, required: [], allowed: [], forbidden: [] };
  const forbidden = new Set(found.forbidden);
  const allowed = named.filter((field) => !forbidden.has(field));
  const required = found.required.filter((field) => allowed.includes(field));
  return { known: true, named, required, allowed: [...required, ...allowed.filter((field) => !required.includes(field))], forbidden: named.filter((field) => forbidden.has(field)) };
}

/**
 * Lists the builtin tools the catalogue offers for a blueprint version, or null when the catalogue lists none.
 * @param catalogue The catalogue the server published.
 * @param version The blueprint version.
 */
export function builtinsOf(catalogue, version) {
  const tools = catalogue && Array.isArray(catalogue.builtinTools) ? catalogue.builtinTools : null;
  return tools ? tools.filter((tool) => tool.versions.includes(version)) : null;
}

/**
 * Describes the builtin a tool body names: its catalogue entry, description and the badges that warn about it.
 * Returns null when the catalogue is absent or the body names no builtin the catalogue knows.
 * @param catalogue The catalogue the server published.
 * @param body The body of a tool member.
 */
export function toolFacts(catalogue, body) {
  const tools = catalogue && Array.isArray(catalogue.builtinTools) ? catalogue.builtinTools : null;
  const name = body && typeof body === "object" ? body.builtin : "";
  const builtin = tools && name ? tools.find((tool) => tool.name === name) : null;
  if (!builtin) return null;
  const badges = [];
  if (builtin.effectful) badges.push({ text: "effectful", title: "Changes something outside the run when it is used." });
  if (builtin.needsCaller) badges.push({ text: "needs caller", title: "Needs an authenticated caller to answer." });
  if (builtin.operatorOnly) badges.push({ text: "operator only", title: "Only the task operator may use it." });
  return { builtin, description: builtin.description, badges };
}

/**
 * Tells whether the tool form or the step form can describe a node of this type with the catalogue at hand.
 * @param catalogue The catalogue the server published.
 * @param version The blueprint version.
 * @param type The node type.
 */
export function formOffered(catalogue, version, type) {
  if (type === "process-step") return kindsOf(catalogue, version) !== null;
  if (type === "process-tool") return builtinsOf(catalogue, version) !== null;
  return false;
}

/**
 * Tells where the memory field of a tool is placed: not allowed when it holds a value other than null and the tool names a builtin the catalogue knows other than memorize, the loader's own test.
 * It only places the field and never judges the draft; the server is the only judge.
 * @param catalogue The catalogue the server published.
 * @param body The body of a tool member.
 */
export function memoryNotAllowed(catalogue, body) {
  const facts = toolFacts(catalogue, body);
  return facts !== null && facts.builtin.name !== "memorize" && body.memory !== undefined && body.memory !== null;
}

/**
 * Lists the types the catalogue offers for an input or output declaration, or null when the catalogue lists none.
 * @param catalogue The catalogue the server published.
 */
export function declarationTypesOf(catalogue) {
  const types = catalogue && Array.isArray(catalogue.declarationTypes) ? catalogue.declarationTypes : null;
  return types && types.length > 0 ? types : null;
}

/** The declaration type that names a node of a given node type, the only one that carries a node type. */
export const NODE_REF = "nodeRef";

/**
 * Picks the type a new declaration starts with: string when the catalogue offers it, otherwise the first type listed.
 * @param types The declaration types the catalogue offers.
 */
export function defaultDeclarationType(types) {
  return types.includes("string") ? "string" : types[0];
}
