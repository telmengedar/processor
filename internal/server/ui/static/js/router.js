/**
 * Parses a location hash into a route; the hash never carries the token.
 * @param hash The location hash, with or without the leading number sign.
 */
export function parseRoute(hash) {
  const raw = hash.startsWith("#") ? hash.slice(1) : hash;
  const [path, query = ""] = raw.split("?");
  const params = new URLSearchParams(query);
  const parts = path.split("/").filter((part) => part !== "");
  const select = params.get("select") || "";
  if (parts.length === 0 || (parts.length === 1 && parts[0] === "processes")) return { name: "processes" };
  if (parts[0] === "processes" && /^[1-9]\d*$/.test(parts[1] || "")) {
    if (parts.length === 2) return { name: "process", id: parts[1], select };
    if (parts.length === 3 && parts[2] === "runs") return { name: "runs", id: parts[1] };
  }
  if (parts.length === 1 && parts[0] === "runs") return { name: "runs", id: "" };
  if (parts.length === 2 && parts[0] === "runs") return { name: "run", runId: parts[1] };
  return { name: "unknown" };
}

/**
 * Builds the hash for the process view, optionally with a selected symbol.
 * @param id The process id.
 * @param select The symbol to select, empty for none.
 */
export function processHash(id, select = "") {
  const base = `#/processes/${id}`;
  return select ? `${base}?select=${encodeURIComponent(select)}` : base;
}
