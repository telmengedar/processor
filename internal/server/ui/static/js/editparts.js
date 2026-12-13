import { INTERFACE_TEXT, changeLines, interfaceChanged } from "./draftmodel.js";
import { h } from "./dom.js";
import { CALLERS_TEXT } from "./loopmodel.js";

/**
 * The findings of a validation: the loader's own verdict as a banner, then every finding with a way to select its box.
 * Findings whose symbol names no node are marked as draft-level.
 * @param options The inputs.
 * @param options.mapped The findings mapped to symbols.
 * @param options.outdated Whether the findings belong to an earlier version of the draft.
 * @param options.unreachable The steps the graph draws as not reachable from the entry, named when the loader reports an unreachable step.
 * @param options.onSelect Called with a symbol to select, and with "refusal" as the second argument to focus the control the server refused.
 */
export function findingsBlock({ mapped, outdated, unreachable, onSelect }) {
  const named = unreachable.length === 0 ? null : h("p", {}, "The graph shows these steps as not reachable from the entry: ", ...unreachable.flatMap((symbol, index) => [index > 0 ? ", " : null, h("button", { type: "button", class: "link", onclick: () => onSelect(symbol) }, symbol)]), ".");
  const where = mapped.refusal;
  const refusal = where ? h("p", {}, where.text, " ", where.placed ? h("button", { type: "button", class: "link", onclick: () => onSelect(where.symbol, "refusal") }, `Show ${where.symbol}`) : null) : null;
  const banner = mapped.error ? h("section", { class: "error loader-banner", role: "alert" }, h("h2", { tabindex: "-1" }, "The server rejects this draft"), h("p", {}, h("code", {}, mapped.error.code), `: ${mapped.error.message}`), refusal, named) : null;
  if (mapped.all.length === 0) return h("div", {}, banner);
  const items = [...mapped.all].sort((a, b) => (a.group === b.group ? 0 : a.group === "lint" ? -1 : 1)).map((finding) =>
    h(
      "li",
      { class: `finding ${finding.group === "lint" ? "lint" : "warning"}` },
      h("strong", {}, finding.group === "lint" ? "Error " : "Warning "),
      h("code", {}, finding.code),
      `: ${finding.message} `,
      finding.placed ? h("button", { type: "button", class: "link", onclick: () => onSelect(finding.symbol) }, `Show ${finding.symbol}`) : h("span", { class: "badge" }, "draft-level"),
    ),
  );
  return h("div", {}, banner, h("details", { class: "panel findings", open: true }, h("summary", {}, `Findings (${mapped.all.length})`), outdated ? h("p", { class: "muted" }, "These findings belong to an earlier version of the draft; they are checked again after your last change.") : null, h("ul", { class: "finding-list" }, ...items)));
}

/**
 * The confirmation before a publish: what changes, which warnings apply, and the sentence that no caller moves.
 * @param options The inputs.
 * @param options.changes The change set of the draft.
 * @param options.note The note stored with the new revision, empty for none.
 * @param options.warnings The warnings of the latest validation.
 * @param options.baseName The name of the revision the draft is based on.
 * @param options.busy Whether a request is in flight.
 * @param options.onConfirm Called to publish.
 * @param options.onCancel Called to go back.
 */
export function publishConfirm({ changes, note, warnings, baseName, busy, onConfirm, onCancel }) {
  const cancel = h("button", { type: "button", disabled: busy, onclick: onCancel }, "Cancel");
  const element = h(
    "div",
    { class: "panel confirm-publish", role: "group", "aria-label": "Confirm publishing a new revision" },
    h("h3", {}, `Publish a new revision based on ${baseName}?`),
    h("ul", {}, ...changeLines(changes).map((line) => h("li", {}, line))),
    interfaceChanged(changes) ? h("p", { class: "notice caution" }, h("strong", {}, "Interface. "), INTERFACE_TEXT) : null,
    h("p", {}, h("strong", {}, "Note: "), note.trim() === "" ? "No note" : note),
    warnings.length > 0 ? h("h4", {}, "Warnings that apply") : null,
    warnings.length > 0 ? h("ul", { class: "finding-list" }, ...warnings.map((w) => h("li", { class: "finding warning" }, h("strong", {}, `${w.symbol} `), h("code", {}, w.code), `: ${w.message}`))) : null,
    h("p", { class: "muted" }, CALLERS_TEXT),
    h("div", { class: "actions" }, h("button", { type: "button", class: "primary", disabled: busy, onclick: onConfirm }, "Publish revision"), cancel),
  );
  return { element, cancel };
}

/**
 * The confirmation before a draft is thrown away; it names what is lost.
 * @param options The inputs.
 * @param options.count How many changes the draft holds.
 * @param options.creating Whether this is a local creation whose earlier Save may still publish.
 * @param options.onConfirm Called to discard.
 * @param options.onCancel Called to keep the draft.
 */
export function discardConfirm({ count, onConfirm, onCancel, creating = false }) {
  const keep = h("button", { type: "button", onclick: onCancel }, "Keep the draft");
  const element = h(
    "div",
    { class: "panel confirm-discard", role: "group", "aria-label": "Confirm discarding the draft" },
    h("p", {}, h("strong", {}, "Discard this draft? "), `You will lose ${count} ${count === 1 ? "change" : "changes"}. This cannot be undone.`),
    creating ? h("p", {}, "Discarding local work does not cancel an earlier Save; it may still publish.") : null,
    h("div", { class: "actions" }, h("button", { type: "button", class: "primary", onclick: onConfirm }, "Discard draft"), keep),
  );
  return { element, keep };
}
