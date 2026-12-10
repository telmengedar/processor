import { EMPTY_HINT, fieldId, fieldKey, parseFieldText, pendingFieldsOf, sameValue } from "./draftmodel.js";
import { h, mount } from "./dom.js";
import { fieldError, setError, toolBadges } from "./parts.js";
import { fieldFacts, kindDescription, referenceNeeds, sourcesFor, stepFieldPlan, toolFacts, toolFieldBlocked, toolFieldPlan } from "./rules.js";
import { contextForm, mapForm, memoryForm, modelForm, singleForm, thinkingForm } from "./shapeforms.js";
import { articleFor, bindingOf, expressible, fieldHoldsParts, holdReason, partFieldsOf, starterOf } from "./shapemodel.js";

const IDENTITY = new Set(["version", "key", "kind"]);
const TOOL_OWN = new Set(["version", "name", "description", "builtin"]);
const FORMS = new Set(["binding-value", "binding-map", "context-list", "model-name", "thinking", "memory-target"]);
const TITLES = { input: "Input", output: "Output", exports: "Exports", context: "Context", model: "Model", thinking: "Thinking", schema: "Schema", memory: "Memory target" };

function shown(body, invalid, symbol, skip) {
  const names = Object.keys(body).filter((field) => !skip.has(field));
  return [...names, ...[...pendingFieldsOf(invalid, symbol), ...partFieldsOf(invalid, symbol)].filter((field, at, all) => !names.includes(field) && !skip.has(field) && all.indexOf(field) === at)];
}

function shapeBody({ shape, symbol, field, value, invalid, shapes, disabled, handlers }) {
  const sources = shapes.sources(field);
  const base = { symbol, field, value, invalid, sources, disabled, handlers };
  if (shape === "binding-map") return mapForm(base);
  if (shape === "binding-value") return bindingOf(value) || value === null || typeof value !== "object" || Array.isArray(value) ? singleForm(base) : mapForm(base);
  if (shape === "context-list") return contextForm({ ...base, memberList: shapes.members });
  if (shape === "model-name") return modelForm(base);
  if (shape === "thinking") return thinkingForm(base);
  return memoryForm({ ...base, memberList: shapes.members || [] });
}

function refusalNote(field) {
  return h("p", { class: "refusal-note", role: "status", id: `${fieldId(field)}-refusal` });
}

function marked(shapes, field, area, note, missing = false) {
  shapes.marks.push({ field, area, note, missing });
  return area;
}

function fieldArea({ symbol, field, body, invalid, disabled, handlers, note, onType, owner, shapes }) {
  const pending = invalid[fieldKey(symbol, field)];
  const text = pending !== undefined ? pending : JSON.stringify(body[field], null, 2);
  const id = fieldId(field);
  const typed = pending !== undefined && pending.trim() !== "";
  const facts = shapes ? fieldFacts(shapes.catalogue, owner, field) : null;
  const held = fieldHoldsParts(invalid, symbol, field);
  const shaped = facts !== null && FORMS.has(facts.shape) && pending === undefined && (Object.hasOwn(body, field) || held);
  const value = Object.hasOwn(body, field) ? body[field] : starterOf(facts ? facts.shape : "", field)?.value;
  const verdict = shaped ? (value === undefined ? { ok: true } : expressible(facts.shape, value)) : null;
  const wantsJson = shaped && shapes.json.has(`${symbol}:${field}`) && !held;
  const asForm = shaped && verdict.ok && !wantsJson;
  const title = TITLES[field] || field;
  const about = facts ? h("p", { class: "muted field-hint", id: `${id}-about` }, facts.description) : null;
  const heading = [title, h("code", { class: "muted field-key" }, ` ${field}`), note ? h("span", { class: "muted" }, ` ${note}`) : null];
  const refusal = refusalNote(field);
  const remove = h("button", { type: "button", disabled, "aria-label": `Remove field ${field}`, onclick: () => handlers.onFieldRemove(symbol, field) }, "Remove");
  if (asForm) {
    const switchJson = h("button", { type: "button", id: `${id}-switch`, "data-focus": `${id}-switch`, "data-switch": field, disabled: disabled || held, "aria-label": `Edit ${field} as JSON`, onclick: () => handlers.onFieldJson(symbol, field, true) }, "Edit as JSON");
    return marked(shapes, field, h("div", { class: "field-area shaped", role: "group", "aria-labelledby": `${id}-title`, "aria-describedby": `${id}-about` }, h("span", { class: "label", id: `${id}-title` }, ...heading), refusal, about, shapeBody({ shape: facts.shape, symbol, field, value, invalid, shapes, disabled, handlers }), h("div", { class: "actions" }, switchJson, remove), h("p", { class: "muted field-hint", "data-hold-hint": field }, holdReason(invalid, symbol, field))), refusal);
  }
  const error = fieldError(`${id}-error`, typed ? parseFieldText(pending).error : "");
  const hint = h("p", { class: "muted field-hint", id: `${id}-hint`, hidden: pending === undefined || typed }, EMPTY_HINT);
  const area = h("textarea", {
    id,
    "data-focus": id,
    class: "field-edit",
    spellcheck: "false",
    rows: String(Math.min(12, Math.max(3, text.split("\n").length))),
    disabled,
    "aria-describedby": `${id}-error ${id}-hint ${id}-about`,
    oninput: () => {
      setError(error, handlers.onNodeField(symbol, field, area.value));
      hint.hidden = area.value.trim() !== "";
      if (onType) onType(area.value);
    },
  });
  area.value = text;
  const reason = shaped && !verdict.ok && verdict.reason ? h("p", { class: "muted field-hint", id: `${id}-reason` }, verdict.reason) : null;
  const switchForm = shaped && verdict.ok ? h("button", { type: "button", id: `${id}-switch`, "data-focus": `${id}-switch`, disabled, "aria-label": `Edit ${field} as a form`, onclick: () => handlers.onFieldJson(symbol, field, false) }, "Edit as form") : null;
  return marked(shapes, field, h("div", { class: "field-area" }, h("label", { for: id }, ...heading), refusal, about, area, hint, error, reason, h("div", { class: "actions" }, switchForm, remove)), refusal);
}

function removedCard({ symbol, field, disabled, handlers }) {
  const id = fieldId(field);
  return h("div", { class: "field-area removed" }, h("span", { class: "label" }, field), h("p", { class: "muted" }, `The field ${field} was removed.`), h("button", { type: "button", id: `restore-${id}`, "data-focus": `restore-${id}`, disabled, onclick: () => handlers.onFieldRestore(symbol, field) }, `Restore ${field}`));
}

function addButtons(symbol, fields, disabled, handlers) {
  if (fields.length === 0) return null;
  return h("div", { class: "field-add" }, h("h4", {}, "Add field"), h("div", { class: "actions" }, ...fields.map((field) => h("button", { type: "button", disabled, "data-focus": `add-${fieldId(field)}`, onclick: () => handlers.onFieldAdd(symbol, field) }, `Add ${field}`))));
}

function section(title, hint, areas) {
  if (areas.length === 0) return null;
  return h("div", { class: "field-section" }, h("h4", {}, title), hint ? h("p", { class: "muted" }, hint) : null, ...areas);
}

/**
 * The form of a step body built from the catalogue: the kind, every field the kind may carry with the required ones marked, and every other field the body holds.
 * Nothing is added or dropped on its own: a field the kind does not allow stays under its own heading until the user removes it, and a removed field can be restored.
 * @param options The inputs.
 * @param options.entry The model entry of the step.
 * @param options.catalogue The catalogue the server published.
 * @param options.version The blueprint version.
 * @param options.kinds The kind names to offer.
 * @param options.shapes What the field forms need: the catalogue, the fields shown as JSON, the legal sources of a field, the data members and `marks`, the list every field control adds itself to so a refusal can mark it.
 * @param options.invalid The pending texts that are not valid yet, by key.
 * @param options.removed The fields removed from this step in this visit, by field name, that can still be restored.
 * @param options.disabled Whether the controls are held.
 * @param options.handlers The callbacks that change the draft.
 */
export function stepForm({ entry, catalogue, version, kinds, shapes, invalid, removed, disabled, handlers }) {
  const { symbol, body } = entry;
  const kind = typeof body.kind === "string" ? body.kind : "";
  const plan = stepFieldPlan(catalogue, version, kind);
  const area = (field, note) => fieldArea({ symbol, field, body, invalid, disabled, handlers, note, owner: "step", shapes });
  const card = (field) => removedCard({ symbol, field, disabled, handlers });
  const have = shown(body, invalid, symbol, IDENTITY);
  const gone = [...removed.keys()].filter((field) => !have.includes(field));
  const select = h("select", { id: "node-kind", "data-focus": "node-kind", disabled, onchange: () => handlers.onKind(symbol, select.value) }, ...[...(kinds.includes(kind) ? [] : [kind]), ...kinds].map((name) => h("option", { value: name, title: kindDescription(catalogue, version, name), selected: name === kind }, name === "" ? "Choose a kind" : name)));
  select.value = kind;
  const inForm = plan.known ? have.filter((field) => plan.allowed.includes(field)) : [];
  const blocked = plan.known ? have.filter((field) => plan.forbidden.includes(field)) : [];
  const others = have.filter((field) => !inForm.includes(field) && !blocked.includes(field));
  const rows = plan.allowed.flatMap((field) => {
    if (inForm.includes(field)) return [area(field, plan.required.includes(field) ? "(required)" : "")];
    if (gone.includes(field)) return [card(field)];
    if (!plan.required.includes(field)) return [];
    return [missingCard(symbol, field, shapes, disabled, handlers)];
  });
  const optional = plan.allowed.filter((field) => !plan.required.includes(field) && !inForm.includes(field) && !gone.includes(field));
  return h(
    "div",
    { class: "node-form", role: "group", "aria-label": `Fields of step ${symbol}` },
    h("p", { class: "muted" }, "Step key ", h("code", {}, symbol), ": fixed, it is the symbol above."),
    kindRow(shapes, select),
    kindNote({ catalogue, version, kind, kinds, entry }),
    section("Fields", plan.known ? "" : "This kind is not in the catalogue, so no field can be offered for it.", rows),
    addButtons(symbol, optional, disabled, handlers),
    section(`Not allowed for ${kind}`, "The server rejects these fields for this kind. They stay until you remove them.", [...blocked.map((field) => area(field)), ...gone.filter((field) => plan.known && plan.forbidden.includes(field)).map(card)]),
    section("Other fields", "The catalogue does not name these fields for any kind.", [...others.map((field) => area(field)), ...gone.filter((field) => !plan.known || !plan.named.includes(field)).map(card)]),
  );
}

function kindRow(shapes, select) {
  const refusal = refusalNote("kind");
  return marked(shapes, "kind", h("div", { class: "form-row" }, h("label", { for: "node-kind" }, "Kind"), select, refusal), refusal);
}

function kindNote({ catalogue, version, kind, kinds, entry }) {
  const about = kindDescription(catalogue, version, kind);
  const attached = { prompt: entry.prompts.length, tool: entry.tools.length, code: entry.codes.length };
  const unmet = referenceNeeds(catalogue, kind).filter((need) => (attached[need.role] || 0) < need.min);
  const needs = unmet.map((need) => `${articleFor(kind)} ${kind} step needs ${need.min === 1 ? "one" : need.min} ${need.word}, and this step has ${attached[need.role] ? attached[need.role] : "none"} attached`);
  const described = kinds.filter((name) => kindDescription(catalogue, version, name) !== "");
  const all = described.length > 0 ? h("details", { class: "kind-list" }, h("summary", {}, "What each kind does"), h("dl", {}, ...described.flatMap((name) => [h("dt", {}, name), h("dd", {}, kindDescription(catalogue, version, name))]))) : null;
  return h("div", { class: "kind-note", role: "status", id: "kind-note" }, about ? h("p", { class: "muted" }, about) : null, all, needs.length > 0 ? h("p", { class: "kind-needs" }, `${needs.join("; ")}. This editor cannot attach members yet.`.replace(/^an? /, (article) => `${article[0].toUpperCase()}${article.slice(1)}`)) : null);
}

function builtinRow(shapes, select) {
  const refusal = refusalNote("builtin");
  return marked(shapes, "builtin", h("div", { class: "form-row" }, h("label", { for: "nf-builtin" }, "What the tool does ", h("code", { class: "muted field-key" }, "builtin")), select, refusal), refusal);
}

function builtinLabel(tool) {
  const flags = [tool.effectful ? "effectful" : "", tool.needsCaller ? "needs caller" : "", tool.operatorOnly ? "operator only" : ""].filter(Boolean);
  return flags.length > 0 ? `${tool.name} (${flags.join(", ")})` : tool.name;
}

function missingCard(symbol, field, shapes, disabled, handlers) {
  const note = refusalNote(field);
  return marked(shapes, field, h("div", { class: "field-area missing" }, h("span", { class: "label" }, TITLES[field] || field, h("code", { class: "muted field-key" }, ` ${field}`), h("span", { class: "muted" }, " (required)")), note, h("p", { class: "muted" }, "Required, not set."), h("button", { type: "button", disabled, "data-focus": `add-${fieldId(field)}`, onclick: () => handlers.onFieldAdd(symbol, field) }, `Add ${field}`)), note, true);
}

function textRow(symbol, body, field, label, explanation, shapes, disabled, handlers) {
  const id = fieldId(field);
  const input = h("input", { type: "text", id, "data-focus": id, autocomplete: "off", spellcheck: "false", disabled, "aria-describedby": `${id}-explain`, oninput: () => handlers.onNodeText(symbol, field, input.value) });
  input.value = typeof body[field] === "string" ? body[field] : "";
  const refusal = refusalNote(field);
  return marked(shapes, field, h("div", { class: "form-row" }, h("label", { for: id }, label), input, refusal, h("p", { class: "muted field-hint", id: `${id}-explain` }, explanation)), refusal);
}

/**
 * The form of a tool body: the name the model sees and its description, the builtin it runs with its warning badges, and every other field the body holds.
 * A field the chosen builtin cannot carry is shown under its own heading and stays until removed; a removed field can be restored.
 * @param options The inputs.
 * @param options.entry The model entry of the tool.
 * @param options.catalogue The catalogue the server published.
 * @param options.builtins The builtin tools the catalogue offers for the version.
 * @param options.shapes What the field forms need: the catalogue, the fields shown as JSON, the legal sources of a field, the data members and `marks`, the list every field control adds itself to so a refusal can mark it.
 * @param options.invalid The pending texts that are not valid yet, by key.
 * @param options.removed The fields removed from this tool in this visit, by field name, that can still be restored.
 * @param options.disabled Whether the controls are held.
 * @param options.handlers The callbacks that change the draft.
 */
export function toolForm({ entry, catalogue, builtins, shapes, invalid, removed, disabled, handlers }) {
  const { symbol, body } = entry;
  const chosen = typeof body.builtin === "string" ? body.builtin : "";
  const facts = toolFacts(catalogue, body);
  const plan = toolFieldPlan(catalogue, body);
  const card = (field) => removedCard({ symbol, field, disabled, handlers });
  const fillSlot = h("div", { class: "fill-slot" });
  const fillFor = (matches) => (!facts || !facts.builtin.schema ? null : matches ? h("p", { class: "muted" }, `The schema is the one ${chosen} comes with.`) : h("div", { class: "tool-actions" }, h("button", { type: "button", disabled, onclick: () => handlers.onPublishedSchema(symbol) }, `Fill the schema from ${chosen}`)));
  const sameAsBuiltin = (text) => {
    const parsed = parseFieldText(text);
    return parsed.ok && sameValue(parsed.value, facts.builtin.schema);
  };
  const area = (field) => fieldArea({ symbol, field, body, invalid, disabled, handlers, owner: "tool", shapes, note: plan && plan.required.includes(field) ? "(required)" : "", onType: field === "schema" && facts && facts.builtin.schema ? (text) => mount(fillSlot, fillFor(sameAsBuiltin(text))) : undefined });
  const options = [...(chosen === "" ? [["", "Choose a builtin"]] : []), ...builtins.map((tool) => [tool.name, builtinLabel(tool)]), ...(chosen !== "" && !builtins.some((tool) => tool.name === chosen) ? [[chosen, `${chosen} (not offered here)`]] : [])];
  const select = h("select", { id: "nf-builtin", "data-focus": "nf-builtin", disabled, "aria-describedby": "nf-builtin-note", onchange: () => handlers.onBuiltin(symbol, select.value) }, ...options.map(([value, text]) => h("option", { value, selected: value === chosen }, text)));
  select.value = chosen;
  const have = shown(body, invalid, symbol, TOOL_OWN);
  const memoryShaped = fieldFacts(shapes.catalogue, "tool", "memory") !== null;
  const open = (field) => have.includes(field) && !(field === "memory" && body.memory === null && memoryShaped);
  const gone = [...removed.keys()].filter((field) => !have.includes(field));
  const blocked = (field) => open(field) && toolFieldBlocked(catalogue, body, field);
  const missing = (field) => !open(field) && !gone.includes(field) && plan !== null && plan.required.includes(field);
  const slot = (field) => (blocked(field) ? null : open(field) ? area(field) : gone.includes(field) ? card(field) : missing(field) ? missingCard(symbol, field, shapes, disabled, handlers) : null);
  const schemaPending = invalid[fieldKey(symbol, "schema")];
  mount(fillSlot, fillFor(Boolean(facts && facts.builtin.schema && schemaPending === undefined && Object.hasOwn(body, "schema") && sameValue(body.schema, facts.builtin.schema))));
  const named = ["schema", "memory"];
  const extra = have.filter((field) => !named.includes(field) && !blocked(field));
  const notAllowed = [...named.filter(blocked), ...have.filter((field) => !named.includes(field) && blocked(field))];
  const absent = named.filter((field) => !open(field) && !gone.includes(field) && !missing(field));
  return h(
    "div",
    { class: "node-form", role: "group", "aria-label": `Fields of tool ${symbol}` },
    textRow(symbol, body, "name", "Tool name", "The name the model uses to call this tool. It is not the member name shown above.", shapes, disabled, handlers),
    textRow(symbol, body, "description", "Description", "What the model is told this tool does.", shapes, disabled, handlers),
    builtinRow(shapes, select),
    h("p", { class: "muted builtin-note", id: "nf-builtin-note" }, facts ? facts.description : chosen === "" ? "A version 2 tool needs a builtin." : "The catalogue does not list this builtin.", " ", ...toolBadges(facts)),
    slot("schema"),
    fillSlot,
    slot("memory"),
    addButtons(symbol, absent, disabled, handlers),
    section(`Not allowed for ${chosen}`, "This builtin cannot carry this field, and the server rejects the draft while it stays. It stays until you remove it.", notAllowed.map((field) => area(field))),
    section("Other fields", "The catalogue does not describe these fields for a tool.", [...extra.map((field) => area(field)), ...gone.filter((field) => !TOOL_OWN.has(field) && !named.includes(field)).map(card)]),
  );
}
