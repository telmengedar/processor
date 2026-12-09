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
