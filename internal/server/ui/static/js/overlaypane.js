import { h } from "./dom.js";
import { overlayFacts, summaryText } from "./overlay.js";

function legendItem(kind, text) {
  return h("li", {}, h("span", { class: `swatch ${kind}`, "aria-hidden": "true" }), text);
}

/**
 * The reading aid next to an overlaid graph: a summary line, a key to the marks and the list of transitions the run took, in words, since the graph's edges are not read out.
 * @param model The step graph model.
 * @param placed The layout result.
 * @param overlay The built overlay.
 */
export function overlayInfo(model, placed, overlay) {
  const facts = overlayFacts(model, placed, overlay);
  const taken = facts.list.length === 0 ? h("p", { class: "muted" }, "The run took no recorded transition.") : h("ul", { class: "taken-list" }, ...facts.list.map((item) => h("li", {}, `${item.back ? "↩ " : ""}${item.from} → ${item.to}`, item.count > 1 ? ` ×${item.count}` : "", item.back ? " (loop back)" : "")));
  return h(
    "div",
    { class: "overlay-info" },
    h("p", { class: "summary" }, h("b", {}, summaryText(facts, overlay))),
    h("ul", { class: "legend", "aria-label": "Key" }, legendItem("visited", "visited, with the count"), legendItem("taken", "transition taken, with the count"), legendItem("ended", "where the run ended"), legendItem("failed", "failing step"), legendItem("unvisited", "not visited")),
    overlay.unplaced > 0 ? h("p", { class: "muted" }, `${overlay.unplaced} recorded ${overlay.unplaced === 1 ? "transition" : "transitions"} could not be matched to one transition of the graph and ${overlay.unplaced === 1 ? "is" : "are"} not drawn.`) : null,
    h("details", {}, h("summary", {}, `Transitions taken (${facts.list.length})`), taken),
  );
}

/**
 * The notice that says why a run is shown without a graph.
 * @param verdict The refused verdict or overlay, with its message.
 */
export function overlayNotice(verdict) {
  return h("div", { class: "notice", role: "status" }, h("h3", {}, "This run is shown without its graph"), h("p", {}, verdict.message));
}
