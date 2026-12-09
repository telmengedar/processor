import { sameValue } from "./draftmodel.js";
import { h } from "./dom.js";
import { bodyText } from "./format.js";
import { collapseRows, combinedText, linesOf, threeWay } from "./textdiff.js";

function sideText(value, absent) {
  if (absent) return "(absent)";
  return bodyText(value && typeof value === "object" && "body" in value ? value.body : value);
}

function textOf(value, absent) {
  if (absent) return null;
  return bodyText(value && typeof value === "object" && "body" in value ? value.body : value);
}

const GUTTER = { same: "", mine: "you +", theirs: "they +", both: "both +", "mine-del": "you −", "theirs-del": "they −", "both-del": "both −" };

function diffList(conflict, current) {
  const rows = collapseRows(threeWay(linesOf(textOf(conflict.base, conflict.baseAbsent)), linesOf(textOf(current.value, current.absent)), linesOf(textOf(conflict.theirs, conflict.theirsAbsent))));
  return h(
    "ul",
    { class: "diff", "aria-label": `What differs in ${conflict.label}` },
    ...rows.map((row) =>
      row.tag === "gap"
        ? h("li", { class: "diff-gap" }, `⋯ ${row.count} unchanged ${row.count === 1 ? "line" : "lines"}`)
        : h("li", { class: `diff-line ${row.tag}` }, h("span", { class: "gutter" }, GUTTER[row.tag]), h("span", { class: "line-text" }, row.text === "" ? " " : row.text)),
    ),
  );
}

function fullText(conflict, current, which) {
  const absent = which === "mine" ? current.absent : conflict.theirsAbsent;
  const value = which === "mine" ? current.value : conflict.theirs;
  const theirName = conflict.theirsRevision ? conflict.theirsRevision.name || `revision ${conflict.theirsRevision.id}` : "";
  return h("div", { class: "conflict-side" }, h("h5", {}, which === "mine" ? "Your value now, in full" : `${theirName || "The new revision"} in full`), h("pre", { tabindex: "0", "aria-label": `${which === "mine" ? "Mine" : "Theirs"} for ${conflict.label}` }, sideText(value, absent)));
}

const HELD_REASON = "Fix or clear the fields marked invalid first; taking theirs or combining needs every field to read as valid.";

function samePresence(conflict, current) {
  if (current.absent || conflict.theirsAbsent) return current.absent === conflict.theirsAbsent;
  return sameValue(current.value, conflict.theirs);
}

function pillText(conflict, current) {
  if (conflict.choice === "theirs") return samePresence(conflict, current) ? "kept theirs" : "kept theirs, then edited";
  return conflict.touched ? "used your result" : "kept mine";
}

/**
 * Tells whether a clash can be combined line by line: a node whose base, current and newer bodies are all text.
 * @param conflict The conflict.
 * @param current The user's current value of the key.
 */
export function combinable(conflict, current) {
  return conflict.kind === "node" && !conflict.baseAbsent && !conflict.theirsAbsent && !current.absent && [conflict.base, current.value, conflict.theirs].every((node) => typeof node.body === "string");
}

/**
 * Builds the text that holds both sides' lines of a combinable clash, the user's first.
 * @param conflict The conflict, which must be combinable.
 * @param current The user's current value of the key.
 */
export function proposalOf(conflict, current) {
  return combinedText(threeWay(linesOf(conflict.base.body), linesOf(current.value.body), linesOf(conflict.theirs.body)));
}

/**
 * The list of clashes after a reapply: each shows the lines that differ from the common base, marked by whose they are, and the choices. Nothing is chosen for the user, and a settled clash's pill is worded from the value it holds now.
 * @param options The inputs.
 * @param options.conflicts The conflicts of the draft.
 * @param options.currentOf Returns the user's value now for a conflict, as a value and an absent flag.
 * @param options.disabled Whether the choices are held.
 * @param options.pending Whether a field holds text that does not parse, which holds Keep theirs and Combine both.
 * @param options.onChoose Called with a conflict and mine or theirs.
 * @param options.onCombine Called with a conflict to write the proposal that holds both sides' lines once; the clash stays open.
 * @param options.onEdit Called with a conflict to move focus to the field that holds the user's value.
 * @param options.onReopen Called with a settled conflict to make it undecided again.
 */
export function conflictPanel({ conflicts, currentOf, disabled, pending = false, onChoose, onCombine, onEdit, onReopen }) {
  const open = conflicts.filter((c) => !c.choice).length;
  const actions = (conflict, current) => {
    if (conflict.choice) return [h("button", { type: "button", disabled, onclick: () => onReopen(conflict) }, "Decide again")];
    const edit = h("button", { type: "button", onclick: () => onEdit(conflict) }, "Edit your value");
    const choices = [h("button", { type: "button", "aria-pressed": "false", disabled, onclick: () => onChoose(conflict, "mine") }, conflict.touched ? "Use this result" : "Keep mine"), h("button", { type: "button", "aria-pressed": "false", disabled: disabled || pending, "aria-describedby": pending ? "clash-held" : null, onclick: () => onChoose(conflict, "theirs") }, "Keep theirs")];
    if (!combinable(conflict, current)) return [...choices, edit];
    const done = Boolean(conflict.combined);
    return [...choices, h("button", { type: "button", disabled: disabled || pending || done, "aria-describedby": pending && !done ? "clash-held" : null, onclick: () => onCombine(conflict) }, done ? "Already combined" : "Combine both"), edit];
  };
  return h(
    "section",
    { class: "panel conflicts", "aria-labelledby": "conflicts-title" },
    h("h2", { id: "conflicts-title", tabindex: "-1" }, `Changes that clash (${conflicts.length})`),
    h("p", { id: "conflicts-summary", tabindex: "-1", "data-open": String(open) }, open === 0 ? "Every clash is settled. Check the result, then validate and publish." : `${open} of ${conflicts.length} still need a choice. Nothing can be published until each one has.`),
    h("p", { class: "muted" }, "Marked lines: “you” is your change, “they” came with the new revision, and a minus is a line that side removed. Keep mine keeps your value as it is now, including edits made after the clash opened; once you have edited it, the same button reads Use this result. Combine both writes your lines first, then theirs, once per clash, and leaves the clash open for you to review and edit. A settled clash can be decided again."),
    pending && open > 0 ? h("p", { id: "clash-held", class: "muted", role: "status" }, HELD_REASON) : null,
    h(
      "ul",
      { class: "conflict-list" },
      ...conflicts.map((conflict, index) => {
        const current = currentOf(conflict);
        const baseName = conflict.baseRevision ? conflict.baseRevision.name || `revision ${conflict.baseRevision.id}` : "";
        return h(
          "li",
          { class: "conflict", "data-conflict": String(index) },
          h("h3", { tabindex: "-1" }, conflict.label, " ", h("span", { class: conflict.choice ? "badge ok" : "badge warn" }, conflict.choice ? pillText(conflict, current) : "undecided")),
          baseName ? h("p", { class: "muted" }, `Marked against the common base, ${baseName}.`) : null,
          diffList(conflict, current),
          h("details", { class: "conflict-full" }, h("summary", {}, "Show both texts in full"), h("div", { class: "conflict-sides" }, fullText(conflict, current, "mine"), fullText(conflict, current, "theirs"))),
          h("div", { class: "actions" }, ...actions(conflict, current)),
        );
      }),
    ),
  );
}
