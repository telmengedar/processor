import { fieldKey, parseFieldText, pendingFieldsOf } from "./draftmodel.js";
import { h } from "./dom.js";
import { fieldError, setError, toolBadges } from "./parts.js";
import { stepFieldPlan, toolFacts } from "./rules.js";

const IDENTITY = new Set(["version", "key", "kind"]);

function present(body, field) {
  return Object.hasOwn(body, field);
}

function shown(body, invalid, symbol, skip) {
  const names = Object.keys(body).filter((field) => !skip.has(field));
  return [...names, ...pendingFieldsOf(invalid, symbol).filter((field) => !names.includes(field) && !skip.has(field))];
}

function fieldArea({ symbol, field, body, invalid, disabled, handlers, note }) {
  const key = fieldKey(symbol, field);
  const pending = invalid[key];
  const text = pending !== undefined ? pending : JSON.stringify(body[field], null, 2);
  const error = fieldError(`nf-${field}-error`, pending !== undefined ? parseFieldText(pending).error || "" : "");
  const area = h("textarea", { id: `nf-${field}`, "data-focus": `nf-${field}`, class: "field-edit", spellcheck: "false", rows: String(Math.min(12, Math.max(3, text.split("\n").length))), disabled, "aria-describedby": `nf-${field}-error`, oninput: () => setError(error, handlers.onNodeField(symbol, field, area.value)) });
  area.value = text;
  return h("div", { class: "field-area" }, h("label", { for: `nf-${field}` }, field, note ? h("span", { class: "muted" }, ` ${note}`) : null), area, error, h("button", { type: "button", disabled, "aria-label": `Remove field ${field}`, onclick: () => handlers.onFieldRemove(symbol, field) }, "Remove"));
}

function addButtons(symbol, fields, disabled, handlers) {
  if (fields.length === 0) return null;
  return h("div", { class: "field-add" }, h("h4", {}, "Add field"), h("div", { class: "actions" }, ...fields.map((field) => h("button", { type: "button", disabled, "data-focus": `add-${field}`, onclick: () => handlers.onFieldAdd(symbol, field) }, `Add ${field}`))));
}

function section(title, hint, areas) {
  if (areas.length === 0) return null;
  return h("div", { class: "field-section" }, h("h4", {}, title), hint ? h("p", { class: "muted" }, hint) : null, ...areas);
}

/**
 * The form of a step body built from the catalogue: the kind, every field the kind may carry with the required ones marked, and every other field the body holds.
 * Nothing is added or dropped on its own: a field the kind does not allow stays under its own heading until the user removes it.
 * @param options The inputs.
 * @param options.entry The model entry of the step.
 * @param options.catalogue The catalogue the server published.
 * @param options.version The blueprint version.
 * @param options.kinds The kind names to offer.
 * @param options.invalid The pending texts that are not valid yet, by key.
 * @param options.disabled Whether the controls are held.
 * @param options.handlers The callbacks that change the draft.
 */
export function stepForm({ entry, catalogue, version, kinds, invalid, disabled, handlers }) {
  const { symbol, body } = entry;
  const kind = typeof body.kind === "string" ? body.kind : "";
  const plan = stepFieldPlan(catalogue, version, kind);
  const area = (field, note) => fieldArea({ symbol, field, body, invalid, disabled, handlers, note });
  const have = shown(body, invalid, symbol, IDENTITY);
  const select = h("select", { id: "node-kind", "data-focus": "node-kind", disabled, onchange: () => handlers.onKind(symbol, select.value) }, ...[...(kinds.includes(kind) ? [] : [kind]), ...kinds].map((name) => h("option", { value: name, selected: name === kind }, name === "" ? "Choose a kind" : name)));
  select.value = kind;
  const inForm = plan.known ? have.filter((field) => plan.allowed.includes(field)) : [];
  const blocked = plan.known ? have.filter((field) => plan.forbidden.includes(field)) : [];
  const others = have.filter((field) => !inForm.includes(field) && !blocked.includes(field));
  const rows = plan.allowed.flatMap((field) => {
    if (inForm.includes(field)) return [area(field, plan.required.includes(field) ? "(required)" : "")];
    if (!plan.required.includes(field)) return [];
    return [h("div", { class: "field-area missing" }, h("span", { class: "label" }, field, h("span", { class: "muted" }, " (required)")), h("p", { class: "muted" }, "Required, not set."), h("button", { type: "button", disabled, "data-focus": `add-${field}`, onclick: () => handlers.onFieldAdd(symbol, field) }, `Add ${field}`))];
  });
  const optional = plan.allowed.filter((field) => !plan.required.includes(field) && !inForm.includes(field));
  return h(
    "div",
    { class: "node-form", role: "group", "aria-label": `Fields of step ${symbol}` },
    h("p", { class: "muted" }, "Key: ", h("code", {}, symbol), ", fixed."),
    h("div", { class: "form-row" }, h("label", { for: "node-kind" }, "Kind"), select),
    section("Fields", plan.known ? "" : "This kind is not in the catalogue, so no field can be offered for it.", rows),
    addButtons(symbol, optional, disabled, handlers),
    section(`Not allowed for ${kind}`, "The loader rejects these fields for this kind. They stay until you remove them.", blocked.map((field) => area(field))),
    section("Other fields", "The catalogue does not name these fields for any kind.", others.map((field) => area(field))),
  );
}

function builtinLabel(tool) {
  const flags = [tool.effectful ? "effectful" : "", tool.needsCaller ? "needs caller" : "", tool.operatorOnly ? "operator only" : ""].filter(Boolean);
  return flags.length > 0 ? `${tool.name} (${flags.join(", ")})` : tool.name;
}

function textRow(symbol, body, field, label, disabled, handlers) {
  const input = h("input", { type: "text", id: `nf-${field}`, "data-focus": `nf-${field}`, autocomplete: "off", spellcheck: "false", disabled, oninput: () => handlers.onNodeText(symbol, field, input.value) });
  input.value = typeof body[field] === "string" ? body[field] : "";
  return h("div", { class: "form-row" }, h("label", { for: `nf-${field}` }, label), input);
}

/**
 * The form of a tool body: its name and description, the builtin it runs with its warning badges, and every other field the body holds.
 * @param options The inputs.
 * @param options.entry The model entry of the tool.
 * @param options.catalogue The catalogue the server published.
 * @param options.builtins The builtin tools the catalogue offers for the version.
 * @param options.invalid The pending texts that are not valid yet, by key.
 * @param options.disabled Whether the controls are held.
 * @param options.handlers The callbacks that change the draft.
 */
export function toolForm({ entry, catalogue, builtins, invalid, disabled, handlers }) {
  const { symbol, body } = entry;
  const chosen = typeof body.builtin === "string" ? body.builtin : "";
  const facts = toolFacts(catalogue, body);
  const area = (field) => fieldArea({ symbol, field, body, invalid, disabled, handlers });
  const options = [...(chosen === "" ? [["", "Choose a builtin"]] : []), ...builtins.map((tool) => [tool.name, builtinLabel(tool)]), ...(chosen !== "" && !builtins.some((tool) => tool.name === chosen) ? [[chosen, `${chosen} (not offered here)`]] : [])];
  const select = h("select", { id: "nf-builtin", "data-focus": "nf-builtin", disabled, onchange: () => handlers.onBuiltin(symbol, select.value) }, ...options.map(([value, text]) => h("option", { value, selected: value === chosen }, text)));
  select.value = chosen;
  const have = shown(body, invalid, symbol, new Set(["version", "name", "description", "builtin"]));
  const open = (field) => have.includes(field);
  const published = facts && facts.builtin.schema ? h("button", { type: "button", disabled, onclick: () => handlers.onPublishedSchema(symbol) }, "Use the published schema") : null;
  const extra = have.filter((field) => field !== "schema" && field !== "memory");
  const absent = ["schema", "memory"].filter((field) => !open(field));
  return h(
    "div",
    { class: "node-form", role: "group", "aria-label": `Fields of tool ${symbol}` },
    textRow(symbol, body, "name", "Name", disabled, handlers),
    textRow(symbol, body, "description", "Description", disabled, handlers),
    h("div", { class: "form-row" }, h("label", { for: "nf-builtin" }, "Builtin"), select),
    h("p", { class: "muted builtin-note" }, facts ? facts.description : chosen === "" ? "A version 2 tool needs a builtin." : "The catalogue does not list this builtin.", " ", ...toolBadges(facts)),
    open("schema") ? area("schema") : null,
    published,
    open("memory") ? area("memory") : null,
    addButtons(symbol, absent, disabled, handlers),
    section("Other fields", "The catalogue does not describe these fields for a tool.", extra.map((field) => area(field))),
  );
}
