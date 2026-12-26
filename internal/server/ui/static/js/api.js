const PREFIX = "/workflow/";

/**
 * A failed API call, reduced to the kind the views understand.
 * @param kind The failure kind, such as unauthorized or network.
 * @param status The HTTP status, 0 when no response arrived.
 * @param code The error code from the response envelope, empty when absent.
 * @param message The message to show.
 * @param details The structured facts the error envelope carries, such as the current revision of a conflict; empty when absent.
 * @param body The parsed validation body of a 422 answer that is not an error envelope; null otherwise.
 */
export class ApiError extends Error {
  constructor(kind, status, code, message, details = {}, body = null) {
    super(message);
    this.kind = kind;
    this.status = status;
    this.code = code;
    this.details = details;
    this.body = body;
  }
}

/**
 * Maps an HTTP status and the error envelope to an ApiError kind.
 * @param status The HTTP status code.
 * @param code The error code from the response envelope, empty when absent.
 */
export function classify(status, code) {
  if (status === 401) return "unauthorized";
  if (status === 503 && code === "runs_unavailable") return "runs_unavailable";
  if (status === 503 && code === "loops_unavailable") return "loops_unavailable";
  if (status === 503) return "unavailable";
  if (status === 404) return "not_found";
  if (status === 502 && code === "graph_unavailable") return "graph_unavailable";
  if (status === 502 && (code === "publication_incomplete" || code === "publication_unverified")) return "publication_failed";
  if (status === 409 && code === "revision_conflict") return "conflict";
  if (status === 409 && code === "loop_name_taken") return "name_taken";
  if (status === 409 && code === "revision_in_loop") return "revision_in_loop";
  if (status === 409 && code === "operator_managed") return "operator_managed";
  if (status === 422) return code === "invalid_request" || code === "script_sandbox_unavailable" ? "rejected" : "invalid_draft";
  if (status === 400) return "invalid_request";
  if (status === 500) return "internal";
  return "other";
}

/**
 * Turns an ApiError into the title, message and retry flag the UI shows.
 * @param error The failure to describe.
 * @param subject What was requested, used in the not-found wording.
 */
export function describe(error, subject = "item") {
  switch (error.kind) {
    case "unauthorized":
      return { title: "Token rejected", message: "The token was rejected.", retry: false };
    case "unavailable":
      return { title: "API not configured", message: "The workflow API is not configured on this instance.", retry: false };
    case "runs_unavailable":
      return { title: "Runs not recorded", message: "Run recording is not configured on this instance.", retry: false };
    case "loops_unavailable":
      return { title: "Loops not available", message: "Loops need a configured workflow root, and this instance has none.", retry: false };
    case "conflict":
      return { title: "The loop changed", message: "The loop changed meanwhile. Nothing was changed.", retry: false };
    case "name_taken":
      return { title: "Name taken", message: "Another loop already carries this name.", retry: false };
    case "revision_in_loop":
      return { title: "Already in a loop", message: error.message || "This revision already belongs to a loop.", retry: false };
    case "operator_managed":
      return { title: "Operator-managed", message: "This revision belongs to the task operator and cannot join a loop.", retry: false };
    case "rejected":
      return { title: "Not accepted", message: error.message, retry: false };
    case "invalid_draft":
      return { title: "Draft not valid", message: "The server refused the draft as not valid.", retry: false };
    case "publication_failed":
      return { title: "Publication did not complete", message: error.message, retry: false };
    case "not_found":
      return { title: "Not found", message: `No such ${subject}.`, retry: false };
    case "graph_unavailable":
      return { title: "Graph unreachable", message: "The graph is unreachable. Retry in a moment.", retry: true };
    case "internal":
      return { title: "Cannot be displayed", message: `This cannot be displayed (internal error). ${error.message}`.trim(), retry: false };
    case "invalid_request":
      return { title: "Invalid request", message: error.message, retry: false };
    case "storage":
      return { title: "Token not kept", message: "This browser blocks session storage, so the token cannot be kept for this tab.", retry: false };
    case "network":
      return { title: "Service unreachable", message: "Cannot reach the service; is the tunnel open?", retry: true };
    default:
      return { title: error.code || `HTTP ${error.status}`, message: error.message, retry: false };
  }
}

async function failure(response) {
  let body = null;
  try {
    body = await response.json();
  } catch {
    body = null;
  }
  const envelope = body && typeof body === "object" && body.error && typeof body.error === "object" ? body.error : null;
  const code = envelope && typeof envelope.code === "string" ? envelope.code : "";
  const message = envelope && typeof envelope.message === "string" ? envelope.message : response.statusText;
  const details = envelope && envelope.details && typeof envelope.details === "object" ? envelope.details : {};
  const validation = response.status === 422 && !envelope && body && typeof body === "object" ? body : null;
  return new ApiError(classify(response.status, code), response.status, code, message, details, validation);
}

/**
 * Creates the same-origin API client with Bearer authentication or an explicitly enabled local session cookie.
 * The catalogue is read once per page for the token in use: the token check, the editor and the read-only views share that answer, and a failed read is not kept.
 * @param options The client dependencies.
 * @param options.fetch The fetch function to send requests with.
 * @param options.tokenStore The store that holds the workflow token.
 */
export function createClient({ fetch, tokenStore }) {
  let held = null;
  let cookie = false;
  let session = null;

  async function request(path, query, token, write) {
    const params = new URLSearchParams();
    for (const [key, value] of Object.entries(query || {})) {
      if (value !== undefined && value !== null && value !== "") params.set(key, String(value));
    }
    const suffix = params.size > 0 ? `?${params}` : "";
    let response;
    try {
      const headers = { Accept: "application/json" };
      if (!cookie) headers.Authorization = `Bearer ${token}`;
      const init = { method: write ? write.method : "GET", headers, credentials: cookie ? "same-origin" : "omit", referrerPolicy: "no-referrer" };
      if (write) {
        headers["Content-Type"] = "application/json";
        init.body = JSON.stringify(write.body);
      }
      response = await fetch(`${PREFIX}${path}${suffix}`, init);
    } catch {
      throw new ApiError("network", 0, "", "network failure");
    }
    if (write && write.execution && response.status === 401) {
      if (!cookie) tokenStore.forget();
      throw await failure(response);
    }
    if (write && write.execution) {
      let body;
      try { body = await response.json(); } catch { throw new ApiError("network", 0, "", "Run outcome unknown — the execution answer could not be read."); }
      if (body && typeof body.runId === "string" && body.runId && body.response && ["completed", "failed"].includes(body.response.status)) return body;
      if (response.ok || !body?.error || typeof body.error.code !== "string") throw new ApiError("network", 0, "", "Run outcome unknown — the execution answer was incomplete.");
      const error = await failure({ status: response.status, statusText: response.statusText, json: async () => body });
      if (error.kind === "unauthorized" && !cookie) tokenStore.forget();
      throw error;
    }
    if (!response.ok) {
      const error = await failure(response);
      if (error.kind === "unauthorized" && !cookie) tokenStore.forget();
      throw error;
    }
    try { return await response.json(); }
    catch (error) {
      if (write) throw new ApiError("network", 0, "", "Write outcome unknown — the successful answer could not be read.");
      throw error;
    }
  }

  return {
    initialize() {
      if (session) return session;
      session = (async () => {
        let response;
        try {
          response = await fetch("/ui/session", { headers: { Accept: "application/json" }, credentials: "same-origin", referrerPolicy: "no-referrer" });
        } catch {
          throw new ApiError("network", 0, "", "network failure");
        }
        if (response.status === 404) return false;
        if (!response.ok) throw await failure(response);
        const body = await response.json();
        if (body?.mode !== "cookie") throw new ApiError("other", response.status, "Session unavailable", "The service returned an unknown authentication mode.");
        cookie = true;
        return true;
      })();
      session.catch(() => { session = null; });
      return session;
    },
    async verify(token) {
      const catalogue = await request("catalogue", {}, token);
      if (!tokenStore.set(token)) throw new ApiError("storage", 0, "", "session storage is unavailable");
      held = { token, answer: Promise.resolve(catalogue) };
      return catalogue;
    },
    catalogue() {
      const token = cookie ? "" : tokenStore.get();
      if (held && held.token === token) return held.answer;
      const mine = { token, answer: request("catalogue", {}, token) };
      held = mine;
      mine.answer.catch(() => {
        if (held === mine) held = null;
      });
      return mine.answer;
    },
    processes({ count = 50, cursor, prefix } = {}) {
      return request("processes", { count, continue: cursor, prefix }, cookie ? "" : tokenStore.get());
    },
    process(id) {
      return request(`processes/${encodeURIComponent(id)}`, {}, cookie ? "" : tokenStore.get());
    },
    runs({ count = 20, cursor, process, status, from, to } = {}) {
      return request("runs", { count, continue: cursor, process, status, from, to }, cookie ? "" : tokenStore.get());
    },
    run(runId) {
      return request(`runs/${encodeURIComponent(runId)}`, {}, cookie ? "" : tokenStore.get());
    },
    loops({ count = 50, cursor } = {}) {
      return request("loops", { count, continue: cursor }, cookie ? "" : tokenStore.get());
    },
    loop(id) {
      return request(`loops/${encodeURIComponent(id)}`, {}, cookie ? "" : tokenStore.get());
    },
    createLoop({ name, description, adopt, blueprint, note }) {
      return request("loops", {}, cookie ? "" : tokenStore.get(), { method: "POST", body: { name, description, ...(blueprint ? { blueprint } : { adopt }), note } });
    },
    startRun(processId, argumentsValue) {
      return request("runs", {}, cookie ? "" : tokenStore.get(), { method: "POST", body: { processId: Number(processId), arguments: argumentsValue }, execution: true });
    },
    setCurrent(id, { revisionId, baseRevision }) {
      return request(`loops/${encodeURIComponent(id)}/current`, {}, cookie ? "" : tokenStore.get(), { method: "PUT", body: { revisionId, baseRevision } });
    },
    validate(blueprint) {
      return request("validate", {}, cookie ? "" : tokenStore.get(), { method: "POST", body: blueprint });
    },
    publish(id, { baseRevision, blueprint, note }) {
      const body = note ? { baseRevision, blueprint, note } : { baseRevision, blueprint };
      return request(`loops/${encodeURIComponent(id)}/revisions`, {}, cookie ? "" : tokenStore.get(), { method: "POST", body });
    },
  };
}
