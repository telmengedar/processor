/** Shortens a hash for display. */
export function shortHash(hash, length = 12) {
  const text = String(hash || "");
  const bare = text.includes(":") ? text.slice(text.indexOf(":") + 1) : text;
  return bare.length > length ? `${bare.slice(0, length)}…` : bare;
}

/** Formats an RFC 3339 timestamp as a UTC date and minute; unparsable input is returned unchanged. */
export function formatTime(value) {
  const date = new Date(value);
  if (!value || Number.isNaN(date.getTime())) return String(value || "");
  return `${date.toISOString().slice(0, 16).replace("T", " ")} UTC`;
}

/** Renders a transition predicate as short text. */
export function predicateText(when) {
  if (!when) return "";
  return `${when.path} = ${JSON.stringify(when.equals)}`;
}

/** Labels a transition: its name, else its predicate, else "default". */
export function transitionLabel(transition) {
  if (transition.name) return transition.name;
  if (transition.when) return predicateText(transition.when);
  return transition.default ? "default" : "";
}

/** Renders a member or step body as readable text: strings verbatim, anything else as indented JSON. */
export function bodyText(body) {
  return typeof body === "string" ? body : JSON.stringify(body, null, 2);
}

/** Shortens text to a length with an ellipsis. */
export function ellipsize(text, length) {
  return text.length > length ? `${text.slice(0, Math.max(0, length - 1))}…` : text;
}
