import { bodyToText, parseBody, parseMaxVisits, parseWhen } from "./draftmodel.js";
import { countText, countsOf, rowFindings } from "./findings.js";
import { h, mount } from "./dom.js";
import { definition } from "./parts.js";

function findingItems(found) {
  return found.map((finding) => h("li", { class: finding.group === "lint" ? "finding lint" : "finding warning" }, h("strong", {}, finding.group === "lint" ? "Error " : "Warning "), h("code", {}, finding.code), `: ${finding.message}`));
}

function symbolFindings(mapped, symbol) {
  const found = mapped.bySymbol.get(symbol);
  return found ? [...found.lint, ...found.warnings] : [];
}

function fieldError(id, text) {
  return h("p", { class: "field-error", id, role: "alert", hidden: text === "" }, text);
}

function setError(element, text) {
  element.textContent = text;
  element.hidden = text === "";
}

function chip(member, role, mapped, select) {
  const counts = countsOf(mapped, member.symbol);
  const marks = countText(counts);
  return h("li", {}, h("button", { type: "button", "aria-pressed": "false", "data-symbol": member.symbol, onclick: () => select(member.symbol) }, `${role}: ${member.symbol}`, marks ? ` — ${marks}` : ""));
}

/**
 * The editable detail panel of one node: its findings, the steps and members it uses, its transitions with controls, and its body in a text area.
 * The symbol, the node type and the name are shown but fixed.
 * Typing updates the draft through the handlers and never rebuilds the panel, so focus stays where it is.
 * @param options The panel inputs.
 * @param options.entry The model entry of the node.
 * @param options.model The model derived from the working blueprint.
 * @param options.steps The symbols of the steps a transition may lead to.
 * @param options.rows The transition rows of the step, empty for a member.
 * @param options.mapped The findings mapped to symbols.
 * @param options.invalid The pending texts that are not valid yet, by key.
 * @param options.disabled Whether the controls are held, as while a publish is in flight.
 * @param options.handlers The callbacks that change the draft.
 * @param options.handlers.select Called with a symbol to select.
 * @param options.handlers.onBody Called with the symbol and the edited body text; returns the error text, empty when the text is valid.
 * @param options.handlers.onWhen Called with the symbol, the row index and the predicate text; returns the error text, empty when valid.
 * @param options.handlers.onRow Called with the symbol, the row index and a patch of that row.
 * @param options.handlers.onAdd Called with the symbol to add a transition row.
 * @param options.handlers.onRemove Called with the symbol and the row index to remove.
 */
export function editPanel({ entry, model, steps, rows, mapped, invalid, disabled, handlers }) {
  const symbol = entry.symbol;
  const own = h("ul", { class: "finding-list" });
  const rowSlots = [];
  const chipSlot = h("ul", { class: "chips-list" });
  const refList = entry.isStep ? [["prompt", entry.prompts], ["tool", entry.tools], ["code", entry.codes]].flatMap(([role, list]) => list.map((member) => [member, role])) : [];

  function refreshFindings(next) {
    const found = symbolFindings(next, symbol);
    mount(own, found.length === 0 ? h("li", { class: "muted" }, "No findings for this node.") : findingItems(found));
    if (!entry.isStep) return;
    mount(chipSlot, refList.map(([member, role]) => chip(member, role, next, handlers.select)));
    const perRow = rowFindings(next, symbol, rows);
    rowSlots.forEach((slot, index) => mount(slot, perRow[index].map((finding) => h("span", {}, h("strong", {}, "Error "), `${finding.message}`))));
  }

  const parts = [
    h("h2", { tabindex: "-1" }, symbol),
    definition(["Type", entry.type], ["Name", entry.name], ["Kind", entry.isStep ? entry.kind : ""], symbol === model.entry ? ["Role", "entry"] : null, symbol === model.exception ? ["Role", "exception handler"] : null),
    h("p", { class: "muted" }, "The symbol, the node type and the name are fixed in this editor."),
    h("h3", {}, "Findings"),
    own,
  ];

  if (entry.isStep) {
    if (refList.length > 0) parts.push(h("h3", {}, "Uses"), chipSlot);
    parts.push(h("h3", {}, "Transitions out"));
    const targets = [...new Set([...steps, ...rows.map((row) => row.to)])];
    const list = h("div", { class: "rows" });
    rows.forEach((row, index) => {
      const slot = h("p", { class: "row-finding", role: "status" });
      rowSlots.push(slot);
      const to = h(
        "select",
        { id: `row-${index}-to`, "data-focus": `row-${index}-to`, disabled, onchange: () => handlers.onRow(symbol, index, { to: to.value }) },
        ...targets.map((target) => h("option", { value: target, selected: target === row.to }, target)),
      );
      to.value = row.to;
      const name = h("input", { type: "text", id: `row-${index}-name`, autocomplete: "off", disabled, oninput: () => handlers.onRow(symbol, index, { name: name.value }, true) });
      name.value = row.name;
      const pending = invalid[`when:${symbol}:${index}`];
      const whenText = pending !== undefined ? pending : row.when ? JSON.stringify(row.when) : "";
      const whenError = fieldError(`row-${index}-when-error`, pending !== undefined ? parseWhen(pending).error || "" : "");
      const when = h("input", { type: "text", id: `row-${index}-when`, "data-focus": `row-${index}-when`, autocomplete: "off", spellcheck: "false", placeholder: '{"path": "…", "equals": …}', disabled, "aria-describedby": `row-${index}-when-error`, oninput: () => setError(whenError, handlers.onWhen(symbol, index, when.value)) });
      when.value = whenText;
      const isDefault = h("input", { type: "checkbox", id: `row-${index}-default`, "data-focus": `row-${index}-default`, checked: row.default, disabled, onchange: () => handlers.onRow(symbol, index, { default: isDefault.checked }) });
      isDefault.checked = row.default;
      list.append(
        h(
          "div",
          { class: "row", role: "group", "aria-label": `Transition ${index + 1}` },
          h("label", { for: `row-${index}-to` }, "Target"),
          to,
          h("label", { for: `row-${index}-name` }, "Label"),
          name,
          h("label", { for: `row-${index}-when` }, "Condition (JSON)"),
          when,
          whenError,
          h("label", { class: "check", for: `row-${index}-default` }, isDefault, " Default"),
          h("button", { type: "button", disabled, "aria-label": `Remove transition ${index + 1} to ${row.to}`, onclick: () => handlers.onRemove(symbol, index) }, "Remove"),
          slot,
        ),
      );
    });
    parts.push(rows.length === 0 ? h("p", { class: "muted" }, "None; the process ends here.") : null, list, h("button", { type: "button", "data-focus": "add-row", disabled: disabled || targets.length === 0, onclick: () => handlers.onAdd(symbol) }, "Add transition"));
  } else {
    const users = model.steps.filter((step) => [...step.prompts, ...step.tools, ...step.codes].includes(entry));
    parts.push(h("h3", {}, "Used by"), users.length === 0 ? h("p", { class: "muted" }, "No step references this member.") : h("ul", { class: "chips-list" }, ...users.map((step) => h("li", {}, h("button", { type: "button", onclick: () => handlers.select(step.symbol) }, step.symbol)))));
  }

  const pendingBody = invalid[`body:${symbol}`];
  const bodyError = fieldError("body-error", pendingBody !== undefined ? parseBody(entry.body, pendingBody, entry.type).error || "" : "");
  const body = h("textarea", { id: "body-edit", class: "body-edit", spellcheck: "false", rows: "16", disabled, "aria-describedby": "body-error", oninput: () => setError(bodyError, handlers.onBody(symbol, body.value)) });
  body.value = pendingBody !== undefined ? pendingBody : bodyToText(entry.body);
  parts.push(h("h3", {}, entry.isStep ? "Step definition" : "Body"), h("label", { for: "body-edit", class: "sr-only" }, `Body of ${symbol}`), body, bodyError);

  const element = h("div", { class: "panel edit-panel", "aria-live": "polite" }, ...parts);
  refreshFindings(mapped);
  return { element, refreshFindings };
}

function selectOf(id, options, value, disabled, onchange) {
  const select = h("select", { id, disabled, onchange: () => onchange(select.value) }, ...options.map(([v, text]) => h("option", { value: v, selected: v === value }, text)));
  select.value = value;
  return select;
}

/**
 * The process-level fields that may be edited: the entry step, the exception handler and the visit limit.
 * @param options The inputs.
 * @param options.blueprint The working blueprint.
 * @param options.steps The step symbols.
 * @param options.invalid The pending texts that are not valid yet, by key.
 * @param options.disabled Whether the controls are held.
 * @param options.onField Called with the field name and a value; for maxVisits the value is the edited text, and the call returns the error text, empty when valid.
 */
export function processFields({ blueprint, steps, invalid, disabled, onField }) {
  const pending = invalid["field:maxVisits"];
  const error = fieldError("max-visits-error", pending !== undefined ? parseMaxVisits(pending).error || "" : "");
  const max = h("input", { type: "text", inputmode: "numeric", id: "max-visits", autocomplete: "off", disabled, "aria-describedby": "max-visits-error", oninput: () => setError(error, onField("maxVisits", max.value)) });
  max.value = pending !== undefined ? pending : blueprint.maxVisits ? String(blueprint.maxVisits) : "";
  return h(
    "div",
    { class: "panel process-fields" },
    h("h2", {}, "Process"),
    h("div", { class: "fields" }, h("label", { for: "entry-step" }, "Entry step"), selectOf("entry-step", steps.map((s) => [s, s]), blueprint.entry, disabled, (value) => onField("entry", value)), h("label", { for: "exception-step" }, "Exception handler"), selectOf("exception-step", [["", "none"], ...steps.map((s) => [s, s])], blueprint.exception || "", disabled, (value) => onField("exception", value)), h("label", { for: "max-visits" }, "Max visits"), max, error),
  );
}
