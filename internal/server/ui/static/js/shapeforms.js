import { EMPTY_HINT, parseFieldText } from "./draftmodel.js";
import { h } from "./dom.js";
import { fieldError, setError } from "./parts.js";
import { LITERALS, bindingOf, entriesOf, literalKind, mapOf, parseNumberText, parseRowName, partId, partKey, startLiteral } from "./shapemodel.js";

const NODE_KIND = "node";
const BINDING_KIND = "binding";
const PATH_HELP = "Keys joined by dots, for example reply.text.";
const ACCESS_SET = "Who besides the owner may use the notes it writes.";
const ACCESS_UNSET = "Not set: the stored node gets the memory store's default access.";
const ACCESS = [
  ["", "not set"],
  ["0", "0: only the owner of the node"],
  ["1", "1: others may read it"],
  ["2", "2: others may write it"],
  ["3", "3: others may read and write it"],
];

function control(tag, attrs, value) {
  const element = h(tag, attrs);
  if (value !== undefined) element.value = value;
  return element;
}

function field(label, id, input, extra) {
  return h("div", { class: "sf-part" }, h("label", { for: id }, label), input, extra);
}

function copy(value) {
  return value === undefined ? undefined : structuredClone(value);
}

function sourceSelect(id, current, sources, disabled, onchange) {
  const listed = sources || [];
  const offered = listed.some((entry) => entry.source === current);
  const options = [...(offered || current === "" ? [] : [{ source: current, where: "" }]), ...listed];
  const select = control("select", { id, "data-focus": id, disabled, onchange: () => onchange(select.value) }, current);
  for (const entry of options) select.append(h("option", { value: entry.source, selected: entry.source === current }, entry.source === current && !offered ? `${entry.source} (not offered here)` : entry.where ? `${entry.source} (${entry.where})` : entry.source));
  select.value = current;
  return select;
}

/**
 * The control of one value that is a binding, a member node or a literal: a choice of what it is and the control for that choice.
 * @param options The inputs.
 * @param options.id The element id every control of this value starts with.
 * @param options.label What the value is called, for assistive technology.
 * @param options.value The value in the draft when the control was built.
 * @param options.read Returns the value in the draft now, since the control is not built again while the user types.
 * @param options.remember The values this row held in each shape in this visit, so that choosing a shape again brings the old value back.
 * @param options.bindable Whether a binding may be chosen.
 * @param options.sources The binding sources legal here, or null when the catalogue lists none.
 * @param options.members Whether a member node may be chosen at all.
 * @param options.isNode Whether the value is a member node.
 * @param options.memberList The data members a node may name.
 * @param options.pending The text typed into the number or JSON control that does not hold yet, or undefined.
 * @param options.disabled Whether the controls are held.
 * @param options.onValue Called with the new value, the id to focus when the control must be drawn again, and whether the value is a member node.
 * @param options.onText Called with the pending text of the number or JSON control.
 * @param options.helpId Shared field-level binding guidance; absent keeps standalone guidance.
 */
export function valueControl({ id, label, value, read, remember, bindable, sources, members, isNode, memberList, pending, disabled, onValue, onText, helpId }) {
  const nodes = members && (memberList.length > 0 || isNode);
  const kind = isNode ? NODE_KIND : bindable && bindingOf(value) ? BINDING_KIND : literalKind(value);
  const kinds = [...(bindable ? [[BINDING_KIND, "a binding"]] : []), ...(nodes ? [[NODE_KIND, "a member node"]] : []), ...LITERALS];
  const choose = control("select", { id: `${id}-kind`, "data-focus": `${id}-kind`, disabled, "aria-label": `${label}: what the value is`, onchange: () => change(choose.value) }, kind);
  for (const [name, text] of kinds) choose.append(h("option", { value: name, selected: name === kind }, text));
  choose.value = kind;
  const error = fieldError(`${id}-error`, "");
  const hint = h("p", { class: "muted field-hint", id: `${id}-hint`, hidden: true });

  function start(next) {
    if (next === BINDING_KIND) return { source: sources && sources.length > 0 ? sources[0].source : "", path: "" };
    if (next === NODE_KIND) return { nodeRef: memberList.length > 0 ? memberList[0].symbol : "" };
    return startLiteral(next);
  }

  function change(next) {
    remember.set(kind, copy(read()));
    onValue(remember.has(next) ? copy(remember.get(next)) : start(next), `${id}-kind`, next === NODE_KIND);
  }

  function typed(text, parse, next) {
    const parsed = parse(text);
    if (parsed.ok) {
      setError(error, "");
      hint.hidden = true;
      onValue(next(parsed), undefined, false);
      return;
    }
    onText(text);
    setError(error, parsed.empty ? "" : parsed.error);
    hint.hidden = !parsed.empty;
  }

  const parts = [h("div", { class: "sf-part" }, h("label", { for: `${id}-kind` }, "Value is"), choose)];
  if (members && !nodes && !helpId) parts.push(h("p", { class: "muted field-hint" }, "A member node cannot be chosen: no member of this process can be used here."));
  if (kind === BINDING_KIND) {
    const binding = bindingOf(value);
    const path = control("input", { type: "text", id: `${id}-path`, "data-focus": `${id}-path`, autocomplete: "off", spellcheck: "false", disabled, "aria-describedby": helpId || `${id}-path-hint`, oninput: () => onValue({ source: bindingOf(read()).source, path: path.value }, undefined, false) }, binding.path);
    parts.push(field("Source", `${id}-source`, sourceSelect(`${id}-source`, binding.source, sources, disabled, (source) => onValue({ source, path: bindingOf(read()).path }, undefined, false))), field("Path", `${id}-path`, path, helpId ? null : h("p", { class: "muted field-hint", id: `${id}-path-hint` }, `${PATH_HELP} Leave it empty for the whole value. It is not checked here.`)));
  } else if (kind === NODE_KIND) {
    const current = value.nodeRef;
    const names = memberList.map((member) => member.symbol);
    const pick = control("select", { id: `${id}-node`, "data-focus": `${id}-node`, disabled, "aria-label": `${label}: member node`, onchange: () => onValue({ nodeRef: pick.value }, undefined, true) }, current);
    for (const name of [...(names.includes(current) ? [] : [current]), ...names]) pick.append(h("option", { value: name, selected: name === current }, name === "" ? "Choose a member" : names.includes(name) ? name : `${name} (not a data member)`));
    pick.value = current;
    parts.push(field("Member", `${id}-node`, pick, h("p", { class: "muted field-hint" }, current === "" ? "Empty. Choose the member this item shows." : "The member whose text this item shows.")));
  } else if (kind === "text") {
    const input = control("input", { type: "text", id: `${id}-text`, "data-focus": `${id}-text`, autocomplete: "off", spellcheck: "false", disabled, "aria-label": `${label}: text`, oninput: () => onValue(input.value, undefined, false) }, value);
    parts.push(field("Text", `${id}-text`, input));
  } else if (kind === "number") {
    const input = control("input", { type: "text", inputmode: "decimal", id: `${id}-number`, "data-focus": `${id}-number`, autocomplete: "off", spellcheck: "false", disabled, "aria-label": `${label}: number`, "aria-describedby": `${id}-error ${id}-hint`, oninput: () => typed(input.value, parseNumberText, (parsed) => parsed.value) }, pending !== undefined ? pending : String(value));
    parts.push(field("Number", `${id}-number`, input, [hint, error]));
    if (pending !== undefined && pending.trim() === "") hint.textContent = "Empty. Type a number such as 5 or 0.5.";
    hint.hidden = pending === undefined || pending.trim() !== "";
    if (pending !== undefined && pending.trim() !== "") setError(error, parseNumberText(pending).error || "");
  } else if (kind === "boolean") {
    const pick = control("select", { id: `${id}-bool`, "data-focus": `${id}-bool`, disabled, "aria-label": `${label}: true or false`, onchange: () => onValue(pick.value === "true", undefined, false) }, String(value));
    for (const name of ["true", "false"]) pick.append(h("option", { value: name, selected: name === String(value) }, name));
    pick.value = String(value);
    parts.push(field("Value", `${id}-bool`, pick));
  } else {
    const area = control("textarea", { id: `${id}-json`, "data-focus": `${id}-json`, class: "field-edit", spellcheck: "false", rows: "3", disabled, "aria-label": `${label}: JSON`, "aria-describedby": `${id}-error ${id}-hint`, oninput: () => typed(area.value, parseFieldText, (parsed) => parsed.value) }, pending !== undefined ? pending : JSON.stringify(value, null, 2));
    parts.push(field("JSON", `${id}-json`, area, [hint, error]));
    hint.textContent = EMPTY_HINT;
    hint.hidden = pending === undefined || pending.trim() !== "";
    if (pending !== undefined && pending.trim() !== "") setError(error, parseFieldText(pending).error || "");
  }
  return h("div", { class: "sf-value" }, ...parts);
}

function nameInput({ id, label, text, hint, disabled, onText }) {
  const typed = text !== undefined && text.trim() !== "";
  const error = fieldError(`${id}-error`, typed ? onText.explain(text) : "");
  const empty = h("p", { class: "muted field-hint", id: `${id}-hint`, hidden: text === undefined || typed }, hint);
  const input = control("input", { type: "text", id, "data-focus": id, autocomplete: "off", spellcheck: "false", disabled, "aria-label": label, "aria-describedby": `${id}-error ${id}-hint`, oninput: () => {
    setError(error, onText(input.value));
    empty.hidden = input.value.trim() !== "";
  } }, text);
  return [h("label", { for: id }, label), input, empty, error];
}

function removeButton(label, disabled, onclick) {
  return h("button", { type: "button", disabled, "aria-label": label, onclick }, "Remove");
}

function rowFrame(label, ...children) {
  return h("div", { class: "sf-row", role: "group", "aria-label": label }, ...children);
}

function goneCard({ noun, name, id, taken, disabled, onRestore }) {
  const reason = taken ? ` Another ${noun} is called ${name} now, so it cannot be restored.` : "";
  return h("div", { class: "field-area removed" }, h("span", { class: "label" }, name), h("p", { class: "muted" }, `The ${noun} ${name} was removed.${reason}`), h("button", { type: "button", id, "data-focus": id, disabled: disabled || taken, onclick: onRestore }, `Restore ${name}`));
}

function withGone(rows, gone, build) {
  const slots = [];
  for (let at = 0; at <= rows.length; at += 1) {
    for (const card of gone.filter((entry) => Math.min(entry.index, rows.length) === at)) slots.push(build(card));
    if (at < rows.length) slots.push(rows[at]);
  }
  return slots;
}

/**
 * The form of a set of named values: one row per entry with a name and a value that is a binding or a literal, a row being named that is not in the draft yet, and a Restore where an entry was removed.
 * @param options The inputs.
 * @param options.symbol The node symbol.
 * @param options.field The body field.
 * @param options.value The map in the draft.
 * @param options.invalid The pending texts by key.
 * @param options.sources The binding sources legal in this field on this step, or null.
 * @param options.disabled Whether the controls are held.
 * @param options.handlers The callbacks that change the draft.
 */
export function mapForm({ symbol, field: name, value, invalid, sources, disabled, handlers }) {
  const helpId = partId(name, "help", "path");
  const entries = entriesOf(value);
  const live = () => entriesOf(handlers.valueOf(symbol, name));
  const pendingNew = Object.keys(invalid).filter((key) => key.startsWith(`part:${symbol}:${name}:`) && key.endsWith(":name")).map((key) => Number(key.split(":")[3])).filter((index) => index >= entries.length);
  const write = (next, opts) => handlers.onValue(symbol, name, mapOf(next), opts);
  const rows = entries.map(([entryName, entryValue], index) => {
    const id = partId(name, index, "name");
    const others = entries.filter((_, i) => i !== index).map(([other]) => other);
    const pendingName = invalid[partKey(symbol, name, index, "name")];
    const text = (typedName) => {
      const parsed = parseRowName(typedName, others, "entry");
      if (!parsed.ok) {
        handlers.onPart(symbol, name, index, "name", typedName);
        return parsed.empty ? "" : parsed.error;
      }
      write(live().map(([existing, existingValue], i) => [i === index ? parsed.name : existing, existingValue]), { clear: [[index, "name"]] });
      return "";
    };
    text.explain = (typedName) => parseRowName(typedName, others, "entry").error || "";
    return rowFrame(
      `Entry ${entryName}`,
      ...nameInput({ id, label: "Name", text: pendingName !== undefined ? pendingName : entryName, hint: "Empty. Type a name for the entry.", disabled, onText: text }),
      valueControl({
        id: partId(name, index, "value"),
        label: `Entry ${entryName}`,
        helpId,
        value: entryValue,
        read: () => live()[index][1],
        remember: handlers.memoryOf(symbol, name, index),
        bindable: true,
        sources,
        pending: invalid[partKey(symbol, name, index, "value")],
        disabled,
        onValue: (next, focus) => write(live().map(([existing, existingValue], i) => [existing, i === index ? next : existingValue]), { focus, clear: [[index, "value"]] }),
        onText: (typedText) => handlers.onPart(symbol, name, index, "value", typedText),
      }),
      removeButton(`Remove entry ${entryName}`, disabled, () => handlers.onRowRemoved(symbol, name, index, mapOf(entries.filter((_, i) => i !== index)), partId(name, "add", "entry"), { entry: [entryName, entryValue] })),
    );
  });
  const fresh = pendingNew.map((index) => {
    const others = entries.map(([other]) => other);
    const text = (typedName) => {
      const parsed = parseRowName(typedName, others, "entry");
      if (!parsed.ok) {
        handlers.onPart(symbol, name, index, "name", typedName);
        return parsed.empty ? "" : parsed.error;
      }
      write([...live(), [parsed.name, { source: sources && sources.length > 0 ? sources[0].source : "", path: "" }]], { focus: partId(name, index, "name"), clear: [[index, "name"]] });
      return "";
    };
    text.explain = (typedName) => parseRowName(typedName, others, "entry").error || "";
    return rowFrame("New entry", ...nameInput({ id: partId(name, index, "name"), label: "Name", text: invalid[partKey(symbol, name, index, "name")], hint: "Empty. Type a name for the entry.", disabled, onText: text }), h("p", { class: "muted field-hint" }, "Once the entry has a name it starts as a binding; you can then choose what it is."), removeButton("Remove the new entry", disabled, () => handlers.onRowRemoved(symbol, name, index, mapOf(entries), "", null)));
  });
  const gone = handlers.goneOf(symbol, name);
  const cards = withGone(rows, gone, (card) => goneCard({ noun: "entry", name: card.kept.entry[0], id: `restore-${partId(name, "gone", card.id)}`, taken: entries.some(([existing]) => existing === card.kept.entry[0]), disabled, onRestore: () => handlers.onRowRestore(symbol, name, card.id) }));
  return h("div", { class: "sf-rows" }, h("p", { class: "muted field-hint", id: helpId }, `${PATH_HELP} Leave it empty for the whole value. It is not checked here.`), entries.length === 0 && fresh.length === 0 && gone.length === 0 ? h("p", { class: "muted" }, "No entries yet.") : null, ...cards, ...fresh, h("button", { type: "button", id: partId(name, "add", "entry"), "data-focus": partId(name, "add", "entry"), disabled: disabled || fresh.length > 0, onclick: () => handlers.onPart(symbol, name, entries.length, "name", "", partId(name, entries.length, "name")) }, "Add entry"));
}

/**
 * The form of a single binding or literal, as an input that is not a set of named values.
 * @param options The inputs.
 * @param options.symbol The node symbol.
 * @param options.field The body field.
 * @param options.value The value in the draft.
 * @param options.invalid The pending texts by key.
 * @param options.sources The binding sources legal in this field on this step, or null.
 * @param options.disabled Whether the controls are held.
 * @param options.handlers The callbacks that change the draft.
 */
export function singleForm({ symbol, field: name, value, invalid, sources, disabled, handlers }) {
  return valueControl({
    id: partId(name, 0, "value"),
    label: name,
    value,
    read: () => handlers.valueOf(symbol, name),
    remember: handlers.memoryOf(symbol, name, 0),
    bindable: true,
    sources,
    pending: invalid[partKey(symbol, name, 0, "value")],
    disabled,
    onValue: (next, focus) => handlers.onValue(symbol, name, next, { focus, clear: [[0, "value"]] }),
    onText: (text) => handlers.onPart(symbol, name, 0, "value", text),
  });
}

function itemWith(item, changes) {
  const next = {};
  for (const key of [...Object.keys(item), ...Object.keys(changes).filter((key) => !Object.hasOwn(item, key))]) {
    const value = Object.hasOwn(changes, key) ? changes[key] : item[key];
    if (value !== undefined) next[key] = value;
  }
  return next;
}

function checkbox(id, label, aboutId, checked, disabled, onchange) {
  const box = h("input", { type: "checkbox", id, "data-focus": id, disabled, "aria-describedby": aboutId });
  box.checked = checked;
  box.addEventListener("change", () => onchange(box.checked));
  return h("div", { class: "sf-check" }, box, h("label", { for: id }, label));
}

/**
 * The form of a step's context: one row per item with a key, either a member node or a value, and the flags required and tool result, with a Restore where an item was removed.
 * @param options The inputs.
 * @param options.symbol The node symbol.
 * @param options.field The body field.
 * @param options.value The list in the draft.
 * @param options.invalid The pending texts by key.
 * @param options.sources The binding sources legal in this field on this step, or null.
 * @param options.memberList The data members an item may name, or null when the catalogue lists none.
 * @param options.disabled Whether the controls are held.
 * @param options.handlers The callbacks that change the draft.
 */
export function contextForm({ symbol, field: name, value, invalid, sources, memberList, disabled, handlers }) {
  const helpId = partId(name, "help", "path");
  const requiredHelp = partId(name, "help", "required");
  const toolHelp = partId(name, "help", "toolresult");
  const write = (next, opts) => handlers.onValue(symbol, name, next, opts);
  const live = () => handlers.valueOf(symbol, name);
  const pendingNew = Object.keys(invalid).filter((key) => key.startsWith(`part:${symbol}:${name}:`) && key.endsWith(":name")).map((key) => Number(key.split(":")[3])).filter((index) => index >= value.length);
  const rows = value.map((item, index) => {
    const pendingKey = invalid[partKey(symbol, name, index, "name")];
    const text = (typed) => {
      if (typed.trim() === "") {
        handlers.onPart(symbol, name, index, "name", typed);
        return "";
      }
      write(live().map((existing, i) => (i === index ? itemWith(existing, { key: typed }) : existing)), { clear: [[index, "name"]] });
      return "";
    };
    text.explain = () => "";
    const isNode = Object.hasOwn(item, "node");
    return rowFrame(
      `Context item ${item.key}`,
      ...nameInput({ id: partId(name, index, "name"), label: "Key", text: pendingKey !== undefined ? pendingKey : item.key, hint: "Empty. Type the key the prompt uses for this item.", disabled, onText: text }),
      valueControl({
        id: partId(name, index, "value"),
        label: `Context item ${item.key}`,
        helpId,
        value: isNode ? item.node : item.value,
        read: () => (Object.hasOwn(live()[index], "node") ? live()[index].node : live()[index].value),
        remember: handlers.memoryOf(symbol, name, index),
        bindable: true,
        sources,
        members: memberList !== null,
        isNode,
        memberList: memberList || [],
        pending: invalid[partKey(symbol, name, index, "value")],
        disabled,
        onValue: (next, focus, asNode) => write(live().map((existing, i) => (i === index ? itemWith(existing, asNode ? { node: next, value: undefined } : { value: next, node: undefined }) : existing)), { focus, clear: [[index, "value"]] }),
        onText: (typed) => handlers.onPart(symbol, name, index, "value", typed),
      }),
      checkbox(partId(name, index, "required"), "Required", requiredHelp, item.required === true, disabled, (checked) => write(live().map((existing, i) => (i === index ? itemWith(existing, { required: checked }) : existing)), {})),
      checkbox(partId(name, index, "toolresult"), "Tool result", toolHelp, item.toolResult === true, disabled, (checked) => write(live().map((existing, i) => (i === index ? itemWith(existing, { toolResult: checked ? true : undefined }) : existing)), {})),
      removeButton(`Remove context item ${item.key}`, disabled, () => handlers.onRowRemoved(symbol, name, index, value.filter((_, i) => i !== index), partId(name, "add", "item"), { item })),
    );
  });
  const fresh = pendingNew.map((index) => {
    const text = (typed) => {
      if (typed.trim() === "") {
        handlers.onPart(symbol, name, index, "name", typed);
        return "";
      }
      write([...live(), { key: typed, value: { source: sources && sources.length > 0 ? sources[0].source : "", path: "" }, required: false }], { focus: partId(name, index, "name"), clear: [[index, "name"]] });
      return "";
    };
    text.explain = () => "";
    return rowFrame("New context item", ...nameInput({ id: partId(name, index, "name"), label: "Key", text: invalid[partKey(symbol, name, index, "name")], hint: "Empty. Type the key the prompt uses for this item.", disabled, onText: text }), h("p", { class: "muted field-hint" }, "Once the item has a key it takes a binding; you can then choose what it is."), removeButton("Remove the new context item", disabled, () => handlers.onRowRemoved(symbol, name, index, value, "", null)));
  });
  const gone = handlers.goneOf(symbol, name);
  const cards = withGone(rows, gone, (card) => goneCard({ noun: "context item", name: card.kept.item.key, id: `restore-${partId(name, "gone", card.id)}`, taken: value.some((item) => item.key === card.kept.item.key), disabled, onRestore: () => handlers.onRowRestore(symbol, name, card.id) }));
  return h("div", { class: "sf-rows" }, h("p", { class: "sf-help muted field-hint" }, h("span", { id: helpId }, `${PATH_HELP} Leave it empty for the whole value. It is not checked here.`), " ", h("span", { id: requiredHelp }, "Required: the step cannot run while this item is not available."), " ", h("span", { id: toolHelp }, "Tool result: this item hands the result of a tool call back to the model."), memberList !== null && memberList.length === 0 && !value.some((item) => Object.hasOwn(item, "node")) ? " A member node cannot be chosen: no member of this process can be used here." : ""), value.length === 0 && fresh.length === 0 && gone.length === 0 ? h("p", { class: "muted" }, "No context items yet.") : null, ...cards, ...fresh, h("button", { type: "button", id: partId(name, "add", "item"), "data-focus": partId(name, "add", "item"), disabled: disabled || fresh.length > 0, onclick: () => handlers.onPart(symbol, name, value.length, "name", "", partId(name, value.length, "name")) }, "Add context item"));
}

function textPart({ id, label, hintText, emptyText, current, pending, disabled, onEmpty, onText }) {
  const empty = pending !== undefined || current === "";
  const input = control("input", { type: "text", id, "data-focus": id, autocomplete: "off", spellcheck: "false", disabled, "aria-describedby": `${id}-hint`, oninput: () => {
    note.textContent = input.value.trim() === "" ? emptyText : hintText;
    if (input.value.trim() === "") onEmpty();
    else onText(input.value);
  } }, pending !== undefined ? pending : current);
  const note = h("p", { class: "muted field-hint", id: `${id}-hint` }, empty ? emptyText : hintText);
  return field(label, id, input, note);
}

/**
 * The form of a model name: one text control that waits empty until the user types, with the note that the provider is not checked.
 * @param options The inputs.
 * @param options.symbol The node symbol.
 * @param options.field The body field.
 * @param options.value The text in the draft, or undefined while it waits.
 * @param options.invalid The pending texts by key.
 * @param options.disabled Whether the controls are held.
 * @param options.handlers The callbacks that change the draft.
 */
export function modelForm({ symbol, field: name, value, invalid, disabled, handlers }) {
  const id = partId(name, 0, "text");
  return h("div", { class: "sf-value" }, textPart({
    id,
    label: "Model",
    hintText: "The name the provider knows the model by. Whether the provider offers it is not checked here.",
    emptyText: "Empty. Type the name of the model, or remove the field.",
    current: typeof value === "string" ? value : "",
    pending: invalid[partKey(symbol, name, 0, "text")],
    disabled,
    onEmpty: () => handlers.onValue(symbol, name, undefined, { set: [[0, "text", ""]] }),
    onText: (typed) => handlers.onValue(symbol, name, typed, { clear: [[0, "text"]] }),
  }));
}

/**
 * The form of the thinking setting: off, on, or a name, where a name that is still empty is held as pending text.
 * @param options The inputs.
 * @param options.symbol The node symbol.
 * @param options.field The body field.
 * @param options.value The setting in the draft.
 * @param options.invalid The pending texts by key.
 * @param options.disabled Whether the controls are held.
 * @param options.handlers The callbacks that change the draft.
 */
export function thinkingForm({ symbol, field: name, value, invalid, disabled, handlers }) {
  const pending = invalid[partKey(symbol, name, 0, "name")];
  const kind = pending !== undefined || typeof value === "string" ? "name" : value ? "on" : "off";
  const id = partId(name, 0, "kind");
  const pick = control("select", { id, "data-focus": id, disabled, onchange: () => {
    if (pick.value === "name") handlers.onPart(symbol, name, 0, "name", "", partId(name, 0, "name"));
    else handlers.onValue(symbol, name, pick.value === "on", { focus: id, clear: [[0, "name"]] });
  } }, kind);
  for (const [option, text] of [["off", "off"], ["on", "on"], ["name", "a named level"]]) pick.append(h("option", { value: option, selected: option === kind }, text));
  pick.value = kind;
  const parts = [field("Thinking", id, pick)];
  if (kind === "name") {
    const nameId = partId(name, 0, "name");
    const text = (typed) => {
      if (typed.trim() === "") {
        handlers.onPart(symbol, name, 0, "name", typed);
        return "";
      }
      handlers.onValue(symbol, name, typed, { clear: [[0, "name"]] });
      return "";
    };
    text.explain = () => "";
    parts.push(h("div", { class: "sf-part" }, ...nameInput({ id: nameId, label: "Level name", text: pending !== undefined ? pending : value, hint: "Empty. Type the name of the level the model understands.", disabled, onText: text })));
  }
  return h("div", { class: "sf-value" }, ...parts);
}

function nodePart({ id, label, about, current, memberList, disabled, onPick }) {
  if (memberList.length === 0 && current === "") return h("div", { class: "sf-part" }, h("span", { class: "label" }, label), h("p", { class: "muted field-hint" }, `No member of this process can be used here, so there is nothing to choose for the ${label.toLowerCase()}.`));
  const names = memberList.map((member) => member.symbol);
  const pick = control("select", { id, "data-focus": id, disabled, "aria-describedby": `${id}-hint`, onchange: () => {
    note.textContent = pick.value === "" ? `Empty. Choose the member for the ${label.toLowerCase()}. ${about}` : about;
    onPick(pick.value);
  } }, current);
  for (const name of [...(current === "" || names.includes(current) ? [] : [current]), ...(current === "" ? [""] : []), ...names]) pick.append(h("option", { value: name, selected: name === current }, name === "" ? "Choose a member" : names.includes(name) ? name : `${name} (not a data member)`));
  pick.value = current;
  const note = h("p", { class: "muted field-hint", id: `${id}-hint` }, current === "" ? `Empty. Choose the member for the ${label.toLowerCase()}. ${about}` : about);
  return field(label, id, pick, note);
}

/**
 * The form of a memory target: the root and anchor as data members, the type of node to write as text and an optional access, an unchosen part being left out of the target, never held.
 * @param options The inputs.
 * @param options.symbol The node symbol.
 * @param options.field The body field.
 * @param options.value The target in the draft.
 * @param options.memberList The data members the root and anchor may name.
 * @param options.disabled Whether the controls are held.
 * @param options.handlers The callbacks that change the draft.
 */
export function memoryForm({ symbol, field: name, value, memberList, disabled, handlers }) {
  const write = (changes, opts) => handlers.onValue(symbol, name, itemWith(handlers.valueOf(symbol, name) || {}, changes), opts);
  const ref = (part) => (value[part] ? value[part].nodeRef : "");
  const pickRef = (part) => (picked) => write({ [part]: picked === "" ? undefined : { nodeRef: picked } }, {});
  const accessId = partId(name, 0, "access");
  const current = Object.hasOwn(value, "access") ? String(value.access) : "";
  const access = control("select", { id: accessId, "data-focus": accessId, disabled, "aria-describedby": `${accessId}-hint`, onchange: () => {
    accessNote.textContent = access.value === "" ? ACCESS_UNSET : ACCESS_SET;
    write({ access: access.value === "" ? undefined : Number(access.value) }, {});
  } }, current);
  const accessNote = h("p", { class: "muted field-hint", id: `${accessId}-hint` }, current === "" ? ACCESS_UNSET : ACCESS_SET);
  for (const [option, text] of [...(ACCESS.some(([known]) => known === current) ? [] : [[current, current]]), ...ACCESS]) access.append(h("option", { value: option, selected: option === current }, text));
  access.value = current;
  return h(
    "div",
    { class: "sf-value" },
    nodePart({ id: partId(name, 0, "root"), label: "Root", about: "The node every note is stored under.", current: ref("root"), memberList, disabled, onPick: pickRef("root") }),
    nodePart({ id: partId(name, 0, "anchor"), label: "Anchor", about: "The node each new note is attached to.", current: ref("anchor"), memberList, disabled, onPick: pickRef("anchor") }),
    textPart({
      id: partId(name, 0, "type"),
      label: "Node type",
      hintText: "The type of node a memorized note is written as.",
      emptyText: "Empty. Type the type of node a memorized note is written as.",
      current: typeof value.type === "string" ? value.type : "",
      disabled,
      onEmpty: () => write({ type: undefined }, {}),
      onText: (typed) => write({ type: typed }, {}),
    }),
    field("Access (optional)", accessId, access, accessNote),
  );
}

/**
 * The form of a transition condition: the path into the step's result and the value it must equal, which is a literal.
 * The path control keeps the id of the old condition line, so a pending condition still links to it.
 * @param options The inputs.
 * @param options.symbol The step symbol.
 * @param options.index The transition row.
 * @param options.path The path the predicate holds, or what is typed.
 * @param options.equals The value the predicate expects.
 * @param options.pathError The explanation of a path that does not read as valid, empty for none.
 * @param options.pending The text typed into the number or JSON control of the value that does not hold yet, or undefined.
 * @param options.words What the catalogue says the value is.
 * @param options.disabled Whether the controls are held.
 * @param options.handlers The callbacks that change the draft.
 * @param options.helpId Shared connection guidance; absent keeps standalone guidance.
 */
export function conditionForm({ symbol, index, path, equals, pathError, pending, words, disabled, handlers, helpId }) {
  const id = `row-${index}-when`;
  const error = fieldError(`${id}-error`, pathError);
  const input = control("input", { type: "text", id, "data-focus": id, autocomplete: "off", spellcheck: "false", disabled, "aria-describedby": `${id}-error ${helpId || `${id}-hint`}`, oninput: () => setError(error, handlers.onWhenPath(symbol, index, input.value)) }, path);
  return h(
    "div",
    { class: "sf-value condition-fields", role: "group", "aria-label": `Condition of transition ${index + 1}` },
    field("Path", id, input, [helpId ? null : h("p", { class: "muted field-hint", id: `${id}-hint` }, `${PATH_HELP} It points into the step's result.`), error]),
    helpId ? null : h("p", { class: "muted field-hint" }, words.equals),
    valueControl({
      id: `row-${index}-equals`,
      label: "Value the result must equal",
      value: equals,
      read: () => handlers.whenOf(symbol, index).equals,
      remember: handlers.memoryOf(symbol, "when", index),
      bindable: false,
      pending,
      disabled,
      onValue: (next, focus) => handlers.onWhenEquals(symbol, index, next, focus),
      onText: (text) => handlers.onWhenText(symbol, index, text),
    }),
  );
}


/** Explains conditional connections once per selected step, shared by every path control.
 * @param words The catalogue's equality explanation.
 */
export function conditionHelp(words) {
  return h("p", { class: "muted field-hint", id: "condition-help" }, `${PATH_HELP} It points into the step's result. ${words.equals}`);
}
