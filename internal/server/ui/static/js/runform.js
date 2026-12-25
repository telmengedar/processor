import { ApiError, describe } from "./api.js";
import { h, mount } from "./dom.js";
import { runHash } from "./router.js";

/** Reads a declared argument without inventing defaults or coercing an empty field.
 * @param declaration The process declaration.
 * @param text The user's field value.
 */
export function argumentValue(declaration, text) {
  if (declaration.type === "string") return text;
  if (text.trim() === "") throw new Error("Enter a value.");
  if (declaration.type === "boolean") {
    if (!["true", "false"].includes(text)) throw new Error("Choose true or false.");
    return text === "true";
  }
  if (["number", "integer", "nodeRef"].includes(declaration.type)) {
    const value = Number(text);
    if (!Number.isFinite(value) || (["integer", "nodeRef"].includes(declaration.type) && !Number.isSafeInteger(value)) || (declaration.type === "nodeRef" && value <= 0)) throw new Error("Enter a valid number or positive node ID of the declared type.");
    return value;
  }
  const value = JSON.parse(text);
  if (declaration.type === "array" && !Array.isArray(value)) throw new Error("Enter a JSON array.");
  if (declaration.type === "object" && (value === null || typeof value !== "object" || Array.isArray(value))) throw new Error("Enter a JSON object.");
  return value;
}

/** Runs only the supplied saved revision, retaining immediate results independently of asynchronous recording.
 * @param options The client, saved revision, auth-failure handler and view-liveness predicate.
 */
export function runForm({ client, revision, fail, alive = () => true }) {
  const id = revision.process.id;
  const declarations = revision.blueprint.inputs || {};
  const fields = [];
  const output = h("div", { "aria-live": "polite" });
  const report = h("p", { role: "alert", class: "field-error" });
  let pending = false;
  let unknown = false;
  const submit = h("button", { type: "submit", class: "primary" }, "Run process");
  for (const [name, declaration] of Object.entries(declarations)) {
    const fieldId = `run-argument-${name}`;
    const structured = ["object", "array"].includes(declaration.type);
    const input = declaration.type === "boolean"
      ? h("select", { id: fieldId }, h("option", { value: "" }, "Choose…"), h("option", { value: "true" }, "true"), h("option", { value: "false" }, "false"))
      : h(structured ? "textarea" : "input", { id: fieldId, type: "text", autocomplete: "off", placeholder: declaration.type === "string" ? "Enter text" : declaration.type, "aria-describedby": `${fieldId}-error` });
    input.value = "";
    const error = h("span", { id: `${fieldId}-error`, class: "field-error" });
    fields.push({ name, declaration, input, error, element: h("div", { class: "run-argument" }, h("label", { for: fieldId }, `${name} (${declaration.type}${declaration.nodeType ? `: ${declaration.nodeType}` : ""})`), input, error) });
  }
  const form = h("form", { onsubmit: async (event) => {
    event.preventDefault();
    if (pending || unknown) return;
    const args = {};
    let first = null;
    for (const field of fields) {
      try { args[field.name] = argumentValue(field.declaration, field.input.value); field.error.textContent = ""; field.input.removeAttribute("aria-invalid"); }
      catch { field.error.textContent = `Enter ${field.name} as ${field.declaration.type}.`; field.input.setAttribute("aria-invalid", "true"); first ||= field.input; }
    }
    if (first) { first.focus(); return; }
    pending = true;
    submit.disabled = true;
    report.textContent = "Running… Navigation does not cancel server execution.";
    try {
      const answer = await client.startRun(id, args);
      if (!alive()) return;
      const response = answer.response;
      const trace = h("details", {}, h("summary", {}, "Returned trace"), h("pre", {}, JSON.stringify(response.trace || [], null, 2)));
      const recorded = h("p");
      const check = h("button", { type: "button", onclick: async () => {
        check.disabled = true;
        const waiting = "Run record not available yet. The execution result above is retained.";
        try {
          const complete = (await client.run(answer.runId)).status !== "running";
          recorded.textContent = complete ? "Run record is available. " : waiting;
          if (complete) recorded.append(h("a", { href: runHash(answer.runId) }, "View trace"));
        }
        catch (error) { if (error instanceof ApiError && error.kind === "unauthorized") fail(error); else recorded.textContent = waiting; }
        finally { check.disabled = false; }
      } }, "Check run record");
      mount(output, h("h3", {}, response.status === "completed" ? "Completed" : "Failed"), h("pre", {}, JSON.stringify(response.output ?? {}, null, 2)), response.error ? h("p", { class: "error" }, `${response.error.code}: ${response.error.message}`) : null, h("p", {}, `Revision ${id} · run ${answer.runId}`), h("a", { href: runHash(answer.runId) }, "View trace"), trace, recorded, check);
      report.textContent = "";
    } catch (error) {
      if (error instanceof ApiError && error.kind === "unauthorized") fail(error);
      else if (!(error instanceof ApiError) || error.kind === "network") { unknown = true; report.textContent = "Run outcome unknown — it may have executed. Inspect Runs before deciding what to do; it will not be replayed automatically."; }
      else report.textContent = describe(error).message;
    } finally { pending = false; submit.disabled = unknown; }
  } }, ...fields.map((field) => field.element), submit, report);
  return h("details", { class: "panel run-form" }, h("summary", {}, `Run ${revision.process.name || "process"} · revision ${id}`), h("p", {}, "Executes this saved definition and its authored tools. It does not change callers."), revision.blueprint.nodes.every((node) => node.type === "process-step" && node.body.kind === "return") ? h("p", {}, "No model or tools.") : null, form, output);
}
