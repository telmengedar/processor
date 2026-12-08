/**
 * Shortens a hash for display.
 * @param hash The hash, with or without an algorithm prefix.
 * @param length How many characters to keep.
 */
export function shortHash(hash, length = 12) {
  const text = String(hash || "");
  const bare = text.includes(":") ? text.slice(text.indexOf(":") + 1) : text;
  return bare.length > length ? `${bare.slice(0, length)}…` : bare;
}

/**
 * Formats an RFC 3339 timestamp as a UTC date and minute; unparsable input is returned unchanged.
 * @param value The timestamp text.
 */
export function formatTime(value) {
  const date = new Date(value);
  if (!value || Number.isNaN(date.getTime())) return String(value || "");
  return `${date.toISOString().slice(0, 16).replace("T", " ")} UTC`;
}

/**
 * Renders a transition predicate as short text.
 * @param when The predicate with a path and an expected value, or null.
 */
export function predicateText(when) {
  if (!when) return "";
  return `${when.path} = ${JSON.stringify(when.equals)}`;
}

/**
 * Labels a transition: its name, else its predicate, else "default".
 * @param transition The transition to label.
 */
export function transitionLabel(transition) {
  if (transition.name) return transition.name;
  if (transition.when) return predicateText(transition.when);
  return transition.default ? "default" : "";
}

/**
 * Describes a transition in full for the detail panel: its name, its whole predicate and whether it is the default.
 * @param transition The transition to describe.
 */
export function transitionDetail(transition) {
  const parts = [];
  if (transition.name) parts.push(transition.name);
  if (transition.when) parts.push(predicateText(transition.when));
  if (transition.default) parts.push("default");
  return parts.length > 0 ? parts.join(" · ") : "unconditional";
}

/**
 * Renders a member or step body as readable text: strings verbatim, anything else as indented JSON.
 * @param body The body from the blueprint node.
 */
export function bodyText(body) {
  return typeof body === "string" ? body : JSON.stringify(body, null, 2);
}

/**
 * Shortens text to a length with an ellipsis.
 * @param text The text to shorten.
 * @param length The longest result length.
 */
export function ellipsize(text, length) {
  return text.length > length ? `${text.slice(0, Math.max(0, length - 1))}…` : text;
}

/**
 * Formats a duration in milliseconds as milliseconds, seconds or minutes and seconds.
 * @param ms The duration in milliseconds.
 */
export function formatElapsed(ms) {
  if (typeof ms !== "number" || Number.isNaN(ms)) return "";
  if (ms < 1000) return `${ms} ms`;
  if (ms < 59950) return `${(ms / 1000).toFixed(1)} s`;
  const seconds = Math.round(ms / 1000);
  return `${Math.floor(seconds / 60)} min ${seconds % 60} s`;
}

/**
 * Describes the edge a trace row took: the transition name, predicate and default flag from its context, else the raw context.
 * @param edge The edge of a trace row, with its context as the JSON text the graph stores.
 */
export function edgeText(edge) {
  let context;
  try {
    context = JSON.parse(edge.context);
  } catch {
    return edge.context || "unconditional";
  }
  if (context === null || typeof context !== "object" || Array.isArray(context)) return edge.context || "unconditional";
  return transitionDetail({ name: context.name, when: context.when, default: context.default });
}
