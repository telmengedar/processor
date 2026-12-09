import { h } from "./dom.js";

/**
 * A small rounded label.
 * @param text The label text.
 * @param tone The tone class such as ok, warn or bad; empty for neutral.
 */
export function badge(text, tone) {
  return h("span", { class: `badge ${tone || ""}`.trim() }, text);
}

/**
 * A definition list of term and value pairs; pairs that are falsy or whose value is empty are skipped.
 * @param pairs The term and value pairs.
 */
export function definition(...pairs) {
  const dl = h("dl");
  for (const [term, value] of pairs.filter(Boolean)) {
    if (value === "" || value === null || value === undefined) continue;
    dl.append(h("dt", {}, term), h("dd", {}, value));
  }
  return dl;
}

/** The inline notice shown where loops are not configured on this instance. */
export function loopsUnavailable() {
  return h(
    "section",
    { class: "notice", role: "status" },
    h("h2", {}, "Loops are not configured"),
    h("p", {}, "Loops need a configured workflow root, and this instance has none, so there are no loops to show."),
    h("p", {}, h("a", { href: "#/processes" }, "Open the processes")),
  );
}
