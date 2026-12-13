import { h, mount } from "./dom.js";
import { addStep, removeStep } from "./createmodel.js";
import { builtinsOf, referenceNeeds, stepKindNames } from "./rules.js";
import { cloneBlueprint } from "./draftmodel.js";

/** Supplies catalogue-required reference inputs without a general member browser.
 * @param catalogue The current catalogue.
 * @param kind The chosen step kind.
 * @param attached Roles already attached to the step.
 * @param disabled Whether editing is held.
 */
function referenceInputs(catalogue, kind, attached, disabled, memory = {}, persist = () => {}) {
  const readers = [];
  const element = h("div");
  for (const need of referenceNeeds(catalogue, kind).filter((need) => !attached.includes(need.role))) {
    const rule = catalogue.referenceRules.find((rule) => rule.role === need.role);
    if (need.role === "tool") {
      const tools = (builtinsOf(catalogue, 2) || []).filter((tool) => !tool.operatorOnly);
      const pick = h("select", { "aria-label": "Required tool", disabled }, h("option", { value: "" }, "Choose a tool explicitly…"), ...tools.map((tool) => h("option", { value: tool.name }, `${tool.name}${tool.effectful ? " — changes external state" : ""}`)));
      pick.value = memory.tool || "";
      pick.addEventListener("change", () => { memory.tool = pick.value; persist(); });
      element.append(h("label", {}, "Required tool ", pick));
      readers.push(() => {
        const tool = tools.find((tool) => tool.name === pick.value);
        if (!tool) throw new Error("Choose the required tool explicitly.");
        return { role: need.role, type: rule.member, body: { version: 2, name: "run_tool", description: tool.description, builtin: tool.name, schema: tool.schema || { type: "object", properties: {}, required: [], additionalProperties: true } } };
      });
    } else {
      const text = h("textarea", { rows: "3", "aria-label": `Required ${need.word}`, disabled });
      text.value = memory[need.role] || "";
      text.addEventListener("input", () => { memory[need.role] = text.value; persist(); });
      element.append(h("label", {}, `Required ${need.word} `, text));
      readers.push(() => { if (!text.value.trim()) throw new Error(`Enter the required ${need.word}.`); return { role: need.role, type: rule.member, body: text.value }; });
    }
  }
  return { element, read: () => readers.map((read) => read()), needed: readers.length > 0 };
}

/** Adds/removes local draft steps and supplies missing required references through the existing editor.
 * @param options The live blueprint, catalogue, selected symbol, pending/disabled flags and owner callbacks.
 */
export function stepControls({ blueprint, catalogue, selected, pending, disabled, change, select, memory = {}, persist = () => {} }) {
  const error = h("p", { role: "alert", class: "field-error" });
  const key = h("input", { type: "text", id: "new-step-key", autocomplete: "off", disabled });
  key.value = memory.key || "";
  key.addEventListener("input", () => { memory.key = key.value; persist(); });
  const kinds = stepKindNames(catalogue, 2) || [];
  const kind = h("select", { id: "new-step-kind", disabled }, ...kinds.map((kind) => h("option", { value: kind, selected: kind === "return" }, kind)));
  kind.value = memory.kind || (kinds.includes("return") ? "return" : kinds[0] || "");
  let refs;
  const referenceSlot = h("div");
  function redrawRefs() { refs = referenceInputs(catalogue, kind.value, [], disabled, memory.refs ||= {}, persist); mount(referenceSlot, refs.element); }
  redrawRefs();
  kind.addEventListener("change", () => { memory.kind = kind.value; persist(); redrawRefs(); });
  const add = h("details", { class: "panel add-step", open: memory.open }, h("summary", {}, "Add step"), h("label", { for: "new-step-key" }, "Unique step key / name"), key, h("label", { for: "new-step-kind" }, "Kind"), kind, referenceSlot, h("button", { type: "button", disabled: disabled || !kinds.length || pending, onclick: () => {
    try { const next = addStep(blueprint, { key: key.value.trim(), kind: kind.value, references: refs.read() }); const selectedKey = key.value.trim(); for (const field of Object.keys(memory)) delete memory[field]; change(next); select(selectedKey); }
    catch (failure) { error.textContent = failure.message; }
  } }, "Add this step"), error);
  add.addEventListener("toggle", () => { memory.open = add.open; });
  const current = blueprint.nodes.find((node) => node.symbol === selected && node.type === "process-step");
  const controls = h("div", { class: "step-controls" }, add);
  if (!current) return controls;
  const roles = blueprint.edges.filter((edge) => edge.to === selected && edge.role).map((edge) => edge.role);
  const missing = referenceInputs(catalogue, current.body.kind, roles, disabled, memory.missing ||= {}, persist);
  if (missing.needed) controls.append(h("details", { class: "panel", open: true }, h("summary", {}, "Attach required references"), missing.element, h("button", { type: "button", disabled: disabled || pending, onclick: () => {
    try {
      const next = cloneBlueprint(blueprint);
      for (const ref of missing.read()) {
        let symbol = `${selected}_${ref.role}`;
        while (next.nodes.some((node) => node.symbol === symbol)) symbol += "_";
        next.nodes.push({ symbol, name: symbol, type: ref.type, body: ref.body });
        next.edges.push({ from: symbol, to: selected, role: ref.role });
      }
      change(next); select(selected);
    } catch (failure) { error.textContent = failure.message; }
  } }, "Attach references"), error));
  const survivors = blueprint.nodes.filter((node) => node.type === "process-step" && node.symbol !== selected);
  const replacement = h("select", { "aria-label": "Replacement entry", disabled }, h("option", { value: "" }, "Choose replacement Entry…"), ...survivors.map((node) => h("option", { value: node.symbol }, node.symbol)));
  replacement.value = "";
  const edges = blueprint.edges.filter((edge) => edge.from === selected || edge.to === selected);
  const removal = h("details", { class: "remove-step" }, h("summary", {}, `Remove step ${selected}`), h("p", {}, `Removes ${selected} and ${edges.length} attached connections/references: ${edges.map((edge) => `${edge.from} → ${edge.to}`).join(", ") || "none"}. Published members are untouched.${blueprint.exception === selected ? " The exception assignment will be cleared." : ""}`), blueprint.entry === selected ? replacement : null, h("button", { type: "button", disabled: disabled || pending || !survivors.length, onclick: () => {
    try { const next = removeStep(blueprint, selected, replacement.value); change(next); select(next.entry); }
    catch (failure) { error.textContent = failure.message; }
  } }, "Confirm remove step"), !survivors.length ? h("p", {}, "The only step cannot be removed.") : null);
  controls.append(h("div", { class: "actions" }, h("button", { type: "button", disabled: disabled || blueprint.entry === selected || pending, onclick: () => change({ ...cloneBlueprint(blueprint), entry: selected }) }, "Make entry")), removal);
  return controls;
}
