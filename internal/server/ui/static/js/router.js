const STATUSES = ["completed", "failed", "running", "interrupted", "unknown"];
const DAY = /^\d{4}-\d{2}-\d{2}$/;

function validDay(day) {
  if (!DAY.test(day)) return "";
  const parsed = new Date(`${day}T00:00:00Z`);
  return !Number.isNaN(parsed.getTime()) && parsed.toISOString().slice(0, 10) === day ? day : "";
}

function runFilter(params) {
  const status = params.get("status") || "";
  const from = params.get("from") || "";
  const to = params.get("to") || "";
  return { status: STATUSES.includes(status) ? status : "", from: validDay(from), to: validDay(to) };
}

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
  if (parts.length === 0 || (parts.length === 1 && parts[0] === "loops")) return { name: "loops" };
  if (parts.length === 2 && parts[0] === "processes" && parts[1] === "new") return { name: "create", select };
  if (parts.length === 1 && parts[0] === "processes") return { name: "processes" };
  if (parts.length === 2 && parts[0] === "loops" && /^[1-9]\d*$/.test(parts[1])) return { name: "loop", id: parts[1] };
  if (parts.length === 3 && parts[0] === "loops" && /^[1-9]\d*$/.test(parts[1]) && parts[2] === "edit") return { name: "edit", id: parts[1], select };
  if (parts[0] === "processes" && /^[1-9]\d*$/.test(parts[1] || "")) {
    if (parts.length === 2) return { name: "process", id: parts[1], select, run: params.get("run") || "" };
    if (parts.length === 3 && parts[2] === "runs") return { name: "runs", id: parts[1], ...runFilter(params) };
  }
  if (parts.length === 1 && parts[0] === "runs") return { name: "runs", id: "", ...runFilter(params) };
  if (parts.length === 2 && parts[0] === "runs") return { name: "run", runId: parts[1], step: /^[1-9]\d*$/.test(params.get("step") || "") ? params.get("step") : "" };
  return { name: "unknown" };
}

/**
 * Builds the hash for the process view, optionally with a selected symbol and a run laid over the graph.
 * @param id The process id.
 * @param select The symbol to select, empty for none.
 * @param overlay The run to lay over the graph; an empty run is left out.
 */
export function processHash(id, select = "", overlay = {}) {
  const base = `#/processes/${id}`;
  const params = new URLSearchParams();
  if (select) params.set("select", select);
  if (overlay.run) params.set("run", overlay.run);
  const query = params.toString();
  return query ? `${base}?${query}` : base;
}

/**
 * Builds the hash for a runs list, optionally narrowed to a process and filtered.
 * @param id The process id, empty for all runs.
 * @param filter The status and the from and to days; empty values are left out.
 */
export function runsHash(id, filter = {}) {
  const base = id ? `#/processes/${id}/runs` : "#/runs";
  const params = new URLSearchParams();
  for (const key of ["status", "from", "to"]) if (filter[key]) params.set(key, filter[key]);
  const query = params.toString();
  return query ? `${base}?${query}` : base;
}

/**
 * Builds the hash for a run, optionally with a selected trace ordinal.
 * @param runId The run id.
 * @param step The trace ordinal to select, empty for none.
 */
export function runHash(runId, step = "") {
  const base = `#/runs/${encodeURIComponent(runId)}`;
  return step ? `${base}?step=${step}` : base;
}

/**
 * Builds the hash for a loop page.
 * @param id The loop id.
 */
export function loopHash(id) {
  return `#/loops/${id}`;
}

/**
 * Builds the hash for the editor of a loop, optionally with a selected symbol.
 * @param id The loop id.
 * @param select The symbol to select, empty for none.
 */
export function editHash(id, select = "") {
  const base = `#/loops/${id}/edit`;
  return select ? `${base}?select=${encodeURIComponent(select)}` : base;
}
