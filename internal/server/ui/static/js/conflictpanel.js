import { h } from "./dom.js";
import { bodyText } from "./format.js";

function sideText(value, absent) {
  if (absent) return "(absent)";
  return bodyText(value && typeof value === "object" && "body" in value ? value.body : value);
}

function side(conflict, which, disabled, onChoose) {
  const absent = which === "mine" ? conflict.mineAbsent : conflict.theirsAbsent;
  const value = which === "mine" ? conflict.mine : conflict.theirs;
  const title = which === "mine" ? "Mine" : "Theirs";
  const chosen = conflict.choice === which;
  return h(
    "div",
    { class: "conflict-side" },
    h("h4", {}, which === "mine" ? "Your change" : "The new revision"),
    h("pre", { tabindex: "0", "aria-label": `${title} for ${conflict.label}` }, sideText(value, absent)),
    h("button", { type: "button", "aria-pressed": chosen ? "true" : "false", disabled, onclick: () => onChoose(conflict, which) }, which === "mine" ? "Keep mine" : "Keep theirs"),
  );
}

/**
 * The list of clashes after a reapply: each is shown with both sides and a choice. Nothing is chosen for the user.
 * @param options The inputs.
 * @param options.conflicts The conflicts of the draft.
 * @param options.disabled Whether the choices are held.
 * @param options.onChoose Called with a conflict and mine or theirs.
 */
export function conflictPanel({ conflicts, disabled, onChoose }) {
  const open = conflicts.filter((c) => !c.choice).length;
  return h(
    "section",
    { class: "panel conflicts", "aria-labelledby": "conflicts-title" },
    h("h2", { id: "conflicts-title", tabindex: "-1" }, `Changes that clash (${conflicts.length})`),
    h("p", {}, open === 0 ? "Every clash is settled. Check the result, then validate and publish." : `${open} of ${conflicts.length} still need a choice. Nothing can be published until each one has.`),
    h("ul", { class: "conflict-list" }, ...conflicts.map((conflict) => h("li", { class: "conflict" }, h("h3", {}, conflict.label, " ", h("span", { class: conflict.choice ? "badge ok" : "badge warn" }, conflict.choice ? `kept ${conflict.choice}` : "undecided")), h("div", { class: "conflict-sides" }, side(conflict, "mine", disabled, onChoose), side(conflict, "theirs", disabled, onChoose))))),
  );
}
