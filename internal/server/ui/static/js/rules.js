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
 * Tells which fields the builtin a tool names requires and forbids, from the catalogue's own list for that builtin.
 * Returns null when the catalogue is absent or the body names no builtin it knows, so no placement is known.
 * It only places fields and never judges the draft; the server is the only judge.
 * @param catalogue The catalogue the server published.
 * @param body The body of a tool member.
 */
export function toolFieldPlan(catalogue, body) {
  const facts = toolFacts(catalogue, body);
  if (facts === null) return null;
  return { required: facts.builtin.required || [], forbidden: facts.builtin.forbidden || [] };
}

/**
 * Tells whether a tool field is placed under "not allowed": the builtin forbids it and the body holds a value other than null, which is the loader's own test.
 * @param catalogue The catalogue the server published.
 * @param body The body of a tool member.
 * @param field The tool body field.
 */
export function toolFieldBlocked(catalogue, body, field) {
  const plan = toolFieldPlan(catalogue, body);
  return plan !== null && plan.forbidden.includes(field) && body[field] !== undefined && body[field] !== null;
}

/**
 * Describes a step kind in one sentence, or returns an empty text when the catalogue has none.
 * @param catalogue The catalogue the server published.
 * @param version The blueprint version.
 * @param kind The step kind.
 */
export function kindDescription(catalogue, version, kind) {
  const found = kindsOf(catalogue, version);
  const entry = found ? found.find((candidate) => candidate.kind === kind) : null;
  return entry && typeof entry.description === "string" ? entry.description : "";
}

/**
 * Names the shape and the description the catalogue gives one body field of a step or a tool, or null when it says nothing about it.
 * @param catalogue The catalogue the server published.
 * @param owner Step or tool.
 * @param field The body field.
 */
export function fieldFacts(catalogue, owner, field) {
  const list = catalogue && catalogue.fieldShapes ? catalogue.fieldShapes[owner] : null;
  const entry = Array.isArray(list) ? list.find((candidate) => candidate.field === field) : null;
  return entry ? { shape: entry.shape, description: entry.description } : null;
}

/**
 * Lists the binding sources the catalogue marks legal in a body field of a step: the exception source only on the exception handler, the local source only on a step with code.
 * Returns null when the catalogue lists no sources for the version.
 * @param catalogue The catalogue the server published.
 * @param version The blueprint version.
 * @param field The step body field.
 * @param where The step: whether it has step code and whether it is the exception handler.
 * @param where.scripted Whether the step has a code member.
 * @param where.handler Whether the step is the exception handler.
 */
export function sourcesFor(catalogue, version, field, { scripted, handler }) {
  const table = catalogue && catalogue.bindingSources ? catalogue.bindingSources[String(version)] : null;
  if (!Array.isArray(table)) return null;
  return table.filter((entry) => entry.fields.includes(field) && (!entry.scriptedOnly || scripted) && (!entry.handlerOnly || handler)).map((entry) => ({ source: entry.source, where: entry.where }));
}

/**
 * Lists the data members of a draft: the members whose type the catalogue has no behaviour for, which a context item or a memory target may name.
 * Returns null when the catalogue lists no member types.
 * @param catalogue The catalogue the server published.
 * @param members The non-step members of the model.
 */
export function dataMembersOf(catalogue, members) {
  const known = catalogue && Array.isArray(catalogue.memberTypes) ? catalogue.memberTypes.map((entry) => entry.type) : null;
  if (!known || !catalogue.dataMembers) return null;
  const excluded = catalogue.dataMembers.excluded || [];
  return members.filter((member) => !known.includes(member.type) && !excluded.includes(member.type));
}

/**
 * Describes the two parts of a transition condition as the catalogue words them, or returns null when it says nothing about conditions for the version.
 * @param catalogue The catalogue the server published.
 * @param version The blueprint version.
 */
export function conditionFacts(catalogue, version) {
  const rules = catalogue && catalogue.transitionRules ? catalogue.transitionRules[String(version)] : null;
  const condition = rules && rules.condition ? rules.condition : null;
  return condition && typeof condition.path === "string" && typeof condition.equals === "string" ? { path: condition.path, equals: condition.equals } : null;
}

const ROLE_WORDS = { prompt: "prompt template", tool: "tool", code: "step code" };

/**
 * Lists what a step of a kind needs attached, from the catalogue's reference rules: the role, a word for it and the least number it takes.
 * @param catalogue The catalogue the server published.
 * @param kind The step kind.
 */
export function referenceNeeds(catalogue, kind) {
  const rules = catalogue && Array.isArray(catalogue.referenceRules) ? catalogue.referenceRules : [];
  return rules.flatMap((rule) => rule.targets.filter((target) => target.kind === kind && target.min > 0).map((target) => ({ role: rule.role, word: ROLE_WORDS[rule.role] || rule.role, min: target.min })));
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
