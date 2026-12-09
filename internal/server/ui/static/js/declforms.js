import { declKey, declNodeKey, declarationEntries } from "./draftmodel.js";
import { h } from "./dom.js";
import { fieldError, setError } from "./parts.js";
import { NODE_REF, defaultDeclarationType } from "./rules.js";

const SECTIONS = [
  { map: "inputs", noun: "input", title: "Inputs", about: "What a caller gives the loop when it runs, each under a name." },
  { map: "outputs", noun: "output", title: "Outputs", about: "What the loop gives back when it finishes, each under a name." },
];

function typeOf(declaration) {
  return declaration && typeof declaration === "object" && typeof declaration.type === "string" ? declaration.type : "";
}

function nodeTypeOf(declaration) {
  return declaration && typeof declaration === "object" && typeof declaration.nodeType === "string" ? declaration.nodeType : "";
}

function nameControls({ section, index, name, pending, disabled, handlers }) {
  const { map, noun } = section;
  const id = `decl-${map}-${index}-name`;
  const typed = pending !== undefined && pending.trim() !== "";
  const error = fieldError(`${id}-error`, typed ? handlers.explainName(map, index, pending) : "");
  const hint = h("p", { class: "muted field-hint", id: `${id}-hint`, hidden: pending === undefined || typed }, `Empty. Type a name for the ${noun}, for example message.`);
  const input = h("input", { type: "text", id, "data-focus": id, autocomplete: "off", spellcheck: "false", disabled, "aria-label": `${noun[0].toUpperCase()}${noun.slice(1)} name, ${name === "" ? "new row" : `row ${index + 1}`}`, "aria-describedby": `${id}-error ${id}-hint`, oninput: () => {
    setError(error, handlers.onName(map, index, input.value));
    hint.hidden = input.value.trim() !== "";
  } });
  input.value = pending !== undefined ? pending : name;
  return [h("label", { for: id }, `${noun[0].toUpperCase()}${noun.slice(1)} name`), input, hint, error];
}

function typeControls({ map, noun, name, index, declaration, types, disabled, handlers }) {
  const id = `decl-${map}-${index}-type`;
  const current = typeOf(declaration);
  const listed = types.includes(current) ? types : [current, ...types];
  const select = h("select", { id, "data-focus": id, disabled, "aria-label": `Type of ${noun} ${name}`, onchange: () => handlers.onType(map, index, select.value) }, ...listed.map((type) => h("option", { value: type, selected: type === current }, type === "" ? "Choose a type" : types.includes(type) ? type : `${type} (not offered here)`)));
  select.value = current;
  return [h("label", { for: id }, "Type"), select];
}

function nodeTypeControls({ map, noun, name, index, declaration, pending, disabled, handlers }) {
  const id = `decl-${map}-${index}-nodetype`;
  const input = h("input", { type: "text", id, "data-focus": id, autocomplete: "off", spellcheck: "false", disabled, "aria-required": "true", "aria-label": `Node type of ${noun} ${name}, required`, "aria-describedby": `${id}-explain`, oninput: () => handlers.onNodeType(map, index, input.value) });
  input.value = pending !== undefined ? pending : nodeTypeOf(declaration);
  return [h("label", { for: id }, "Node type (required)"), input, h("p", { class: "muted field-hint", id: `${id}-explain` }, "Required. The type of node this reference points at.")];
}

function declarationRow({ section, index, entry, pending, pendingNode, types, disabled, handlers }) {
  const { map, noun } = section;
  const name = entry ? entry[0] : "";
  const declaration = entry ? entry[1] : null;
  const controls = [
    ...nameControls({ section, index, name, pending, disabled, handlers }),
    ...(entry ? typeControls({ map, noun, name, index, declaration, types, disabled, handlers }) : [h("p", { class: "muted field-hint decl-new" }, `Once the ${noun} has a name it starts as ${defaultDeclarationType(types)}; you can then choose its type.`)]),
    ...(entry && typeOf(declaration) === NODE_REF ? nodeTypeControls({ map, noun, name, index, declaration, pending: pendingNode, disabled, handlers }) : []),
  ];
  return h("div", { class: "row decl-row", role: "group", "aria-label": entry ? `${noun} ${name}` : `new ${noun}` }, ...controls, h("button", { type: "button", disabled, "aria-label": entry ? `Remove ${noun} ${name}` : `Remove the new ${noun}`, onclick: () => handlers.onRemove(map, index) }, "Remove"));
}

function removedCard({ section, name, taken, disabled, handlers }) {
  const { map, noun } = section;
  const reason = taken ? ` Another ${noun} is called ${name} now, so it cannot be restored.` : "";
  return h("div", { class: "field-area removed" }, h("span", { class: "label" }, name), h("p", { class: "muted" }, `The ${noun} ${name} was removed.${reason}`), h("button", { type: "button", id: `decl-${map}-restore-${name}`, "data-focus": `decl-${map}-restore-${name}`, disabled: disabled || taken, onclick: () => handlers.onRestore(map, name) }, `Restore ${name}`));
}

function declarationSection({ section, blueprint, types, invalid, removed, disabled, handlers }) {
  const { map, noun } = section;
  const entries = declarationEntries(blueprint, map);
  const pendingNew = Object.keys(invalid).filter((key) => key.startsWith(declKey(map, "")) && Number(key.slice(declKey(map, "").length)) >= entries.length).map((key) => Number(key.slice(declKey(map, "").length)));
  const rows = [...entries.map((entry, index) => declarationRow({ section, index, entry, pending: invalid[declKey(map, index)], pendingNode: invalid[declNodeKey(map, index)], types, disabled, handlers })), ...pendingNew.map((index) => declarationRow({ section, index, entry: null, pending: invalid[declKey(map, index)], types, disabled, handlers }))];
  const gone = [...removed.keys()].map((name) => removedCard({ section, name, taken: entries.some(([existing]) => existing === name), disabled, handlers }));
  const id = `decl-${map}-title`;
  return h(
    "section",
    { class: "decl-section", "aria-labelledby": id },
    h("h3", { id, "data-focus": id, tabindex: "-1" }, section.title),
    h("p", { class: "muted" }, section.about),
    rows.length === 0 && gone.length === 0 ? h("p", { class: "muted" }, `No ${noun}s are declared.`) : null,
    h("div", { class: "rows" }, ...rows, ...gone),
    h("button", { type: "button", id: `decl-${map}-add`, "data-focus": `decl-${map}-add`, disabled: disabled || pendingNew.length > 0, onclick: () => handlers.onAdd(map) }, `New ${noun}`),
  );
}

function countText(blueprint, map, noun) {
  const count = declarationEntries(blueprint, map).length;
  return `${count} ${noun}${count === 1 ? "" : "s"}`;
}

/**
 * Tells whether a row of the declarations panel holds text that is not valid yet, which keeps the panel open.
 * @param invalid The pending texts that are not valid yet, by key.
 */
export function declarationsNeedAttention(invalid) {
  return Object.keys(invalid).some((key) => key.startsWith("decl:") || key.startsWith("declnode:"));
}

/**
 * The one-line summary of the panel: how many inputs and outputs there are, and whether a row holds text that is not valid yet.
 * @param blueprint The working blueprint.
 * @param invalid The pending texts that are not valid yet, by key.
 */
export function declarationsSummary(blueprint, invalid) {
  return `Inputs and outputs: ${countText(blueprint, "inputs", "input")}, ${countText(blueprint, "outputs", "output")}${declarationsNeedAttention(invalid) ? " (a row needs attention)" : ""}`;
}

/**
 * The panel that edits a loop's inputs and outputs as rows of name and type, with the node type, which is required, only for a node reference; the types come from the catalogue.
 * It is a collapsed one-line summary with the counts, and opens on its own while a row holds text that is not valid yet; without the catalogue's types it only says that they cannot be edited here.
 * @param options The inputs.
 * @param options.blueprint The working blueprint.
 * @param options.types The declaration types the catalogue offers, or null when it lists none.
 * @param options.invalid The pending texts that are not valid yet, by key.
 * @param options.removed The declarations removed in this visit that can still be restored, by map name and then declaration name.
 * @param options.open Whether the user opened the panel.
 * @param options.disabled Whether the controls are held.
 * @param options.handlers The callbacks that change the draft.
 * @param options.handlers.onToggle Called with whether the user opened or closed the panel.
 * @param options.handlers.onName Called with the map, the row index and the edited name; returns the error text, empty when valid.
 * @param options.handlers.explainName Returns the error text for a pending name, empty when it reads as valid.
 * @param options.handlers.onType Called with the map, the row index and the type chosen.
 * @param options.handlers.onNodeType Called with the map, the row index and the node type text.
 * @param options.handlers.onAdd Called with the map to open a new row.
 * @param options.handlers.onRemove Called with the map and the row index to remove.
 * @param options.handlers.onRestore Called with the map and a removed declaration name to bring back.
 */
export function declarationsPanel({ blueprint, types, invalid, removed, open, disabled, handlers }) {
  const attention = declarationsNeedAttention(invalid);
  const body = types === null ? h("p", { class: "muted" }, "The server did not say which types an input or output may have, so they cannot be edited here.") : SECTIONS.map((section) => declarationSection({ section, blueprint, types, invalid, removed: removed[section.map], disabled, handlers }));
  const summary = h("summary", { id: "decl-summary", "data-focus": "decl-summary" }, declarationsSummary(blueprint, invalid));
  const details = h("details", { class: "panel declarations", open: open || attention }, summary, body);
  summary.addEventListener("click", () => handlers.onToggle(!details.open));
  return details;
}
