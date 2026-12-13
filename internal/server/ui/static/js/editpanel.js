import { bodyMode, bodyToText, nodeHoldsPending, parseBody, parseMaxVisits, parseName, parseWhen, rowMode } from "./draftmodel.js";
import { countText, countsOf, rowFindings } from "./findings.js";
import { h, mount } from "./dom.js";
import { stepForm, toolForm } from "./nodeform.js";
import { definition, fieldError, setError, toolBadges } from "./parts.js";
import { builtinsOf, conditionFacts, dataMembersOf, formOffered, sourcesFor, stepKindNames, toolFacts } from "./rules.js";
import { conditionForm, conditionHelp } from "./shapeforms.js";
import { fieldHoldsParts, holdReason, whenParts } from "./shapemodel.js";

function findingItems(found) {
  return found.map((finding) => h("li", { class: finding.group === "lint" ? "finding lint" : "finding warning" }, h("strong", {}, finding.group === "lint" ? "Error " : "Warning "), h("code", {}, finding.code), `: ${finding.message}`));
}

function refusalItem(refusal) {
  return h("li", { class: "finding lint refusal" }, h("strong", {}, "Refused "), h("code", {}, refusal.code), `: ${refusal.message}`, h("p", { class: "muted" }, refusal.text));
}

function controlOf(area) {
  for (const tag of ["textarea", "input", "select", "button"]) {
    const found = area.querySelectorAll(tag)[0];
    if (found) return { element: found, tag };
  }
  return null;
}

function symbolFindings(mapped, symbol) {
  const found = mapped.bySymbol.get(symbol);
  return found ? [...found.lint, ...found.warnings] : [];
}

function chip(member, role, mapped, edited, select, catalogue) {
  const counts = countsOf(mapped, member.symbol);
  const marks = countText(counts);
  const glyphs = [counts.lint > 0 ? `✕${counts.lint}` : "", counts.warnings > 0 ? `▲${counts.warnings}` : ""].filter(Boolean).join(" ");
  const facts = role === "tool" ? toolFacts(catalogue, member.body) : null;
  const label = [`${role}: ${member.symbol}`, ...(facts ? facts.badges.map((badge) => badge.text) : []), edited.has(member.symbol) ? "edited" : "", marks].filter(Boolean).join(", ");
  return h("li", {}, h("button", { type: "button", "aria-pressed": "false", "aria-label": label, "data-symbol": member.symbol, onclick: () => select(member.symbol) }, `${role}: ${member.symbol}`, ...toolBadges(facts), edited.has(member.symbol) ? h("span", { class: "chip-edited" }, " ✎ edited") : null, h("span", { class: "chip-mark", "aria-hidden": "true" }, glyphs)), facts ? h("span", { class: "chip-note muted" }, facts.description) : null);
}

const MODES = [
  ["default", "Default", "Taken when no other transition matches."],
  ["when", "Condition", "Taken when the step's output matches the condition."],
  ["name", "Name", "Taken when the step's code picks this name."],
];

/**
 * The editable detail panel of one node: the steps and members it uses, its transitions with controls, its body in a text area and its findings.
 * The symbol, the node type and the name are shown but fixed; typing updates the draft without rebuilding the panel, and findings sit below the controls so a result never moves the field being edited.
 * @param options The panel inputs.
 * @param options.entry The model entry of the node.
 * @param options.model The model derived from the working blueprint.
 * @param options.steps The symbols of the steps a transition may lead to.
 * @param options.rows The transition rows of the step, empty for a member.
 * @param options.mapped The findings mapped to symbols.
 * @param options.clashes The indices of the open clashes that concern this node.
 * @param options.edited Returns the symbols of the nodes whose definition or transitions differ from the base.
 * @param options.invalid The pending texts that are not valid yet, by key.
 * @param options.disabled Whether the controls are held, as while a publish is in flight.
 * @param options.removed The fields removed from this node in this visit, by field name, that can still be restored.
 * @param options.catalogue The catalogue the server published; steps and tools open as a form only when it describes them.
 * @param options.version The blueprint version.
 * @param options.outdated Whether the findings belong to an earlier version of the draft.
 * @param options.mode The tab's choice of how steps and tools are edited, form or json.
 * @param options.json The fields and conditions the user switched to JSON in this visit, as step symbol and field, or step symbol and row.
 * @param options.handlers The callbacks that change the draft.
 * @param options.handlers.select Called with a symbol to select.
 * @param options.handlers.onBody Called with the symbol and the edited body text; returns the error text, empty when the text is valid.
 * @param options.handlers.onWhen Called with the symbol, the row index and the predicate text; returns the error text, empty when valid.
 * @param options.handlers.onName Called with the symbol, the row index and the name; returns the error text, empty when valid.
 * @param options.handlers.onRow Called with the symbol, the row index and a patch of that row.
 * @param options.handlers.toClash Called with the index of a clash to move focus to it.
 * @param options.handlers.onAdd Called with the symbol to add a transition row.
 * @param options.handlers.onRemove Called with the symbol and the row index to remove.
 * @param options.handlers.onMode Called with the mode the user switched to.
 * @param options.handlers.onKind Called with the step symbol and the kind chosen.
 * @param options.handlers.onNodeField Called with the symbol, a body field and its edited text; returns the error text, empty when valid.
 * @param options.handlers.onNodeText Called with the symbol, a body field and the text of a plain text field.
 * @param options.handlers.onFieldAdd Called with the symbol and a body field to open for input.
 * @param options.handlers.onFieldRemove Called with the symbol and a body field to remove.
 * @param options.handlers.onBuiltin Called with the tool symbol and the builtin chosen.
 * @param options.handlers.onPublishedSchema Called with the tool symbol to fill its schema from the builtin.
 * @param options.handlers.onFieldRestore Called with the symbol and a removed body field to bring back with its value.
 * @param options.handlers.valueOf Returns the value a body field holds in the draft now.
 * @param options.handlers.whenOf Returns the path and value the condition of a transition row holds now.
 * @param options.handlers.onFieldJson Called with the symbol, a body field and whether to show the field as JSON.
 * @param options.handlers.onValue Called with the symbol, a body field, the new value and what to clear and focus.
 * @param options.handlers.onPart Called with the symbol, a body field, a row, a part, the pending text or undefined, and an id to focus.
 * @param options.handlers.onRowRemoved Called with the symbol, a body field, the row, the new value and an id to focus.
 * @param options.handlers.onWhenPath Called with the step symbol, the row and the path text; returns the error text, empty when valid.
 * @param options.handlers.onWhenEquals Called with the step symbol, the row, the value the condition expects and an id to focus.
 * @param options.handlers.onWhenText Called with the step symbol, the row and the pending text of the value, or undefined.
 * @param options.handlers.onWhenJson Called with the step symbol, the row and whether to show the condition as JSON.
 */
export function editPanel({ outdated, entry, model, steps, rows, mapped, edited, clashes, invalid, disabled, removed, catalogue, version, mode, json, handlers }) {
  const symbol = entry.symbol;
  const shapes = { marks: [], catalogue, json, members: dataMembersOf(catalogue, model.members), sources: (field) => sourcesFor(catalogue, version, field, { scripted: Boolean(entry.codes) && entry.codes.length > 0, handler: symbol === model.exception }) };
  const own = h("ul", { class: "finding-list" });
  const staleNote = h("div");
  const rowSlots = [];
  const chipSlot = h("ul", { class: "chips-list" });
  const editedTag = h("span");
  const refList = entry.isStep ? [["prompt", entry.prompts], ["tool", entry.tools], ["code", entry.codes]].flatMap(([role, list]) => list.map((member) => [member, role])) : [];

  let modeButton = null;
  let modeHint = null;

  let root = null;

  function refreshHold(pending) {
    if (root) {
      for (const control of root.querySelectorAll("button")) {
        if (control.getAttribute("data-switch")) control.disabled = disabled || fieldHoldsParts(pending, symbol, control.getAttribute("data-switch"));
        if (control.getAttribute("data-when")) control.disabled = disabled || pending[`whenvalue:${symbol}:${control.getAttribute("data-when")}`] !== undefined;
      }
      for (const note of root.querySelectorAll("p")) if (note.getAttribute("data-hold-hint")) note.textContent = holdReason(pending, symbol, note.getAttribute("data-hold-hint"));
    }
    if (!modeButton) return;
    const held = nodeHoldsPending(pending, symbol);
    modeButton.disabled = disabled || held;
    modeHint.textContent = held ? "Fix or clear the fields marked invalid first; the view cannot change while they hold text that is not valid." : "";
  }

  let refusedMark = null;

  function markRefused(field, error) {
    const wanted = field.toLowerCase();
    const hits = shapes.marks.filter((mark) => wanted !== "" && mark.field.toLowerCase() === wanted);
    const real = hits.filter((mark) => !mark.missing);
    const chosen = real.length > 0 ? real : hits;
    refusedMark = chosen[0] || null;
    for (const mark of shapes.marks) {
      const on = chosen.includes(mark);
      mark.area.classList.toggle("refused", on);
      mount(mark.note, on ? `The server refused this field (${error.code}): ${error.message}` : null);
      const found = controlOf(mark.area);
      if (!found) continue;
      const control = found.element;
      if (mark.base === undefined) mark.base = control.getAttribute("aria-describedby");
      const described = on ? [mark.base, mark.note.getAttribute("id")].filter(Boolean).join(" ") : mark.base;
      if (described) control.setAttribute("aria-describedby", described);
      else control.removeAttribute("aria-describedby");
      if (found.tag === "button") continue;
      if (on) control.setAttribute("aria-invalid", "true");
      else control.removeAttribute("aria-invalid");
    }
  }

  function refreshFindings(next, stale) {
    mount(staleNote, stale ? h("p", { class: "muted" }, "These findings belong to an earlier version of the draft; they are checked again after your last change.") : null);
    const found = symbolFindings(next, symbol);
    const refused = next.refusal && next.refusal.placed && next.refusal.symbol === symbol ? next.refusal : null;
    mount(editedTag, edited().has(symbol) ? h("span", { class: "badge warn lead" }, "✎ edited") : null);
    const items = [...(refused ? [refusalItem({ ...refused, ...next.error })] : []), ...findingItems(found)];
    mount(own, items.length > 0 ? items : next.error ? h("li", { class: "muted" }, "The validator rejected the draft; the reason is in the banner \"The server rejects this draft\".") : h("li", { class: "muted" }, "No findings for this node."));
    markRefused(refused ? refused.field : "", next.error);
    if (!entry.isStep) return;
    mount(chipSlot, refList.map(([member, role]) => chip(member, role, next, edited(), handlers.select, catalogue)));
    const perRow = rowFindings(next, symbol, rows);
    rowSlots.forEach((slot, index) => mount(slot, perRow[index].map((finding) => h("span", {}, h("strong", {}, "Error "), `${finding.message}`))));
  }

  const parts = [
    h("h2", { tabindex: "-1" }, symbol, editedTag),
    definition(["Type", entry.type], ["Member name", entry.name], symbol === model.entry ? ["Role", "entry"] : null, symbol === model.exception ? ["Role", "exception handler"] : null),
    h("p", { class: "muted" }, "The symbol, the node type and the member name are fixed in this editor."),
    clashes.length > 0 ? h("p", { class: "notice caution", role: "status" }, h("strong", {}, "Clash. "), "What you edit here clashes with the newer revision and stays open until you choose. ", h("button", { type: "button", class: "link", onclick: () => handlers.toClash(clashes[0]) }, "Go to the clash")) : null,
  ];

  const definitionAt = parts.length;
  if (entry.isStep && entry.kind !== "return") {
    if (refList.length > 0) parts.push(h("h3", {}, "Uses"), chipSlot);
    const coded = entry.codes.length > 0;
    const conditionWords = conditionFacts(catalogue, version);
    parts.push(h("h3", {}, "Next step"), h("p", { class: "muted" }, coded ? "Each transition is the default or carries a name that the step's code picks. A step has at most one default." : "Each transition is the default or holds a condition on the step's output. A step has at most one default."));
    if (!coded && conditionWords) parts.push(conditionHelp(conditionWords));
    const others = steps.filter((step) => step !== symbol);
    const targets = [...new Set([...others, ...rows.map((row) => row.to)])];
    const list = h("div", { class: "rows" });
    const defaultAt = rows.findIndex((row) => row.default);
    rows.forEach((row, index) => {
      const slot = h("p", { class: "row-finding", role: "status" });
      rowSlots.push(slot);
      const to = h(
        "select",
        { id: `row-${index}-to`, "data-focus": `row-${index}-to`, disabled, onchange: () => handlers.onRow(symbol, index, { to: to.value }) },
        ...targets.map((target) => h("option", { value: target, selected: target === row.to }, target)),
      );
      to.value = row.to;
      const pendingWhen = invalid[`when:${symbol}:${index}`];
      const mode = rowMode(row, pendingWhen !== undefined);
      const pick = h(
        "select",
        { id: `row-${index}-mode`, "data-focus": `row-${index}-mode`, disabled, onchange: () => handlers.onRow(symbol, index, { mode: pick.value }) },
        ...MODES.filter(([value]) => value === "default" || (value === "name") === coded || value === mode).map(([value, text]) => {
          const forbidden = value !== "default" && (value === "name") !== coded;
          return h("option", { value, selected: value === mode, disabled: forbidden || (value === "default" && defaultAt >= 0 && defaultAt !== index) }, forbidden ? `${text}: not allowed here, ${coded ? "this step has code and picks a name" : "this step has no code to pick a name"}; choose another` : text);
        }),
      );
      pick.value = mode;
      const detail = [];
      let toggle = null;
      if (mode === "when") {
        const typedWhen = whenParts(row, pendingWhen);
        const pendingEquals = invalid[`whenvalue:${symbol}:${index}`];
        const words = conditionFacts(catalogue, version);
        if (words && typedWhen.ok && (!json.has(`${symbol}:${index}`) || pendingEquals !== undefined)) {
          const pathError = pendingWhen !== undefined && pendingWhen.trim() !== "" ? parseWhen(pendingWhen).error || "" : "";
          detail.push(conditionForm({ symbol, index, path: typedWhen.path, equals: typedWhen.equals, pathError, pending: pendingEquals, words, disabled, handlers, helpId: "condition-help" }));
          toggle = h("button", { type: "button", id: `row-${index}-when-switch`, "data-focus": `row-${index}-when-switch`, "data-when": String(index), disabled: disabled || pendingEquals !== undefined, "aria-label": `Edit condition ${index + 1} as JSON`, onclick: () => handlers.onWhenJson(symbol, index, true) }, "Edit as JSON");
        } else {
          const whenText = pendingWhen !== undefined ? pendingWhen : JSON.stringify(row.when);
          const whenError = fieldError(`row-${index}-when-error`, pendingWhen !== undefined ? parseWhen(pendingWhen).error || "" : "");
          const when = h("input", { type: "text", id: `row-${index}-when`, "data-focus": `row-${index}-when`, autocomplete: "off", spellcheck: "false", placeholder: '{"path": "kind", "equals": "reply"}', disabled, "aria-describedby": `row-${index}-when-error`, oninput: () => setError(whenError, handlers.onWhen(symbol, index, when.value)) });
          when.value = whenText;
          detail.push(h("label", { for: `row-${index}-when` }, "Condition (JSON)"), when, whenError);
          if (words && typedWhen.ok) toggle = h("button", { type: "button", id: `row-${index}-when-switch`, "data-focus": `row-${index}-when-switch`, disabled, "aria-label": `Edit condition ${index + 1} as a form`, onclick: () => handlers.onWhenJson(symbol, index, false) }, "Edit as form");
        }
      } else if (mode === "name") {
        const pendingName = invalid[`name:${symbol}:${index}`];
        const nameError = fieldError(`row-${index}-name-error`, pendingName !== undefined ? parseName(pendingName).error || "" : "");
        const name = h("input", { type: "text", id: `row-${index}-name`, "data-focus": `row-${index}-name`, autocomplete: "off", spellcheck: "false", disabled, "aria-describedby": `row-${index}-name-error`, oninput: () => setError(nameError, handlers.onName(symbol, index, name.value)) });
        name.value = pendingName !== undefined ? pendingName : row.name;
        detail.push(h("label", { for: `row-${index}-name` }, "Name"), name, nameError);
      }
      list.append(
        h(
          "div",
          { class: "row", role: "group", "aria-label": `Transition ${index + 1}` },
          h("label", { for: `row-${index}-to` }, "Target"),
          to,
          h("label", { for: `row-${index}-mode` }, "Taken"),
          pick,
          h("p", { class: "muted field-hint" }, MODES.find(([value]) => value === mode)[2]),
          ...detail,
          h("div", { class: "actions" }, toggle, h("button", { type: "button", disabled, "aria-label": `Remove transition ${index + 1} to ${row.to}`, onclick: () => handlers.onRemove(symbol, index) }, "Remove")),
          slot,
        ),
      );
    });
    parts.push(rows.length === 0 ? h("p", { class: "muted" }, "None; the process ends here.") : null, list, h("button", { type: "button", "data-focus": "add-row", disabled: disabled || others.length === 0, onclick: () => handlers.onAdd(symbol) }, "Add connection"));
  } else if (!entry.isStep) {
    const users = model.steps.filter((step) => [...step.prompts, ...step.tools, ...step.codes].includes(entry));
    parts.push(h("h3", {}, "Used by"), users.length === 0 ? h("p", { class: "muted" }, "No step references this member.") : h("ul", { class: "chips-list" }, ...users.map((step) => h("li", {}, h("button", { type: "button", onclick: () => handlers.select(step.symbol) }, step.symbol)))));
  }

  const definitionEnd = parts.length;
  const offered = entry.body !== null && typeof entry.body === "object" && !Array.isArray(entry.body) && formOffered(catalogue, version, entry.type);
  const shownMode = offered ? bodyMode(invalid, symbol, mode) : "json";
  parts.push(h("h3", {}, entry.isStep ? "Step definition" : "Body"));
  let body = null;
  if (offered) {
    const next = shownMode === "form" ? "json" : "form";
    modeButton = h("button", { type: "button", id: "mode-switch", "data-focus": "mode-switch", "aria-describedby": "mode-hold", onclick: () => handlers.onMode(next) }, shownMode === "form" ? "Edit as JSON" : "Edit as form");
    modeHint = h("p", { class: "muted", id: "mode-hold" });
    refreshHold(invalid);
    parts.push(h("div", { class: "mode-switch" }, modeButton, modeHint));
  }
  if (shownMode === "form") {
    parts.push(entry.type === "process-step" ? stepForm({ entry, catalogue, version, kinds: stepKindNames(catalogue, version), shapes, invalid, removed, disabled, handlers }) : toolForm({ entry, catalogue, builtins: builtinsOf(catalogue, version), shapes, invalid, removed, disabled, handlers }));
  } else {
    const pendingBody = invalid[`body:${symbol}`];
    const bodyError = fieldError("body-error", pendingBody !== undefined ? parseBody(entry.body, pendingBody, entry.type).error || "" : "");
    body = h("textarea", { id: "body-edit", class: "body-edit", spellcheck: "false", rows: "12", disabled, "aria-describedby": "body-error", oninput: () => { setError(bodyError, handlers.onBody(symbol, body.value)); grow(body); } });
    body.value = pendingBody !== undefined ? pendingBody : bodyToText(entry.body);
    parts.push(h("label", { for: "body-edit", class: "sr-only" }, `Body of ${symbol}`), body, bodyError);
  }
  const editable = parts.splice(definitionEnd);
  parts.splice(definitionAt, 0, ...editable);
  parts.push(h("h3", {}, "Findings"), staleNote, own);

  const element = h("div", { class: "panel edit-panel", "aria-live": "polite" }, ...parts);
  root = element;
  refreshFindings(mapped, outdated);
  return { element, refreshFindings, refreshHold, refusedControl: () => (refusedMark && controlOf(refusedMark.area) ? controlOf(refusedMark.area).element : null), fit: () => { if (body) grow(body); } };
}

function grow(area) {
  if (!area.scrollHeight) return;
  area.style.height = "auto";
  area.style.height = `${area.scrollHeight + 2}px`;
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
 * @param options.limits The lowest visit limit the engine allows and the default it applies when the field is left out.
 * @param options.invalid The pending texts that are not valid yet, by key.
 * @param options.disabled Whether the controls are held.
 * @param options.onField Called with the field name and a value; for maxVisits the value is the edited text, and the call returns the error text, empty when valid.
 */
export function processFields({ blueprint, steps, limits, invalid, disabled, onField }) {
  const pending = invalid["field:maxVisits"];
  const error = fieldError("max-visits-error", pending !== undefined ? parseMaxVisits(pending, limits).error || "" : "");
  const max = h("input", { type: "text", inputmode: "numeric", id: "max-visits", autocomplete: "off", disabled, "aria-describedby": "max-visits-hint max-visits-error", oninput: () => setError(error, onField("maxVisits", max.value)) });
  max.value = pending !== undefined ? pending : blueprint.maxVisits ? String(blueprint.maxVisits) : "";
  return h(
    "div",
    { class: "panel process-fields" },
    h("h2", {}, "Process"),
    h("div", { class: "fields" }, h("label", { for: "entry-step" }, "Entry step"), selectOf("entry-step", steps.map((s) => [s, s]), blueprint.entry, disabled, (value) => onField("entry", value)), h("label", { for: "exception-step" }, "Exception handler"), selectOf("exception-step", [["", "none"], ...steps.map((s) => [s, s])], blueprint.exception || "", disabled, (value) => onField("exception", value)), h("label", { for: "max-visits" }, `Max visits (at least ${limits.low})`), max, h("p", { class: "muted field-hint", id: "max-visits-hint" }, `How often one step may run in one run: a whole number of at least ${limits.low}. Leave it blank to leave the field out; the engine then allows ${limits.byDefault}.`), error),
  );
}
