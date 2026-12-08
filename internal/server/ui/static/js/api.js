const PREFIX = "/workflow/";

/**
 * A failed API call, reduced to the kind the views understand.
 * @param kind The failure kind, such as unauthorized or network.
 * @param status The HTTP status, 0 when no response arrived.
 * @param code The error code from the response envelope, empty when absent.
 * @param message The message to show.
 */
export class ApiError extends Error {
  constructor(kind, status, code, message) {
    super(message);
    this.kind = kind;
    this.status = status;
    this.code = code;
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
  if (status === 503) return "unavailable";
  if (status === 404) return "not_found";
  if (status === 502 && code === "graph_unavailable") return "graph_unavailable";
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
  let code = "";
  let message = response.statusText;
  try {
    const body = await response.json();
    code = body.error.code;
    message = body.error.message;
  } catch {
    code = "";
  }
  return new ApiError(classify(response.status, code), response.status, code, message);
}

/**
 * Creates the API client. The token only ever travels in the Authorization header of same-origin /workflow/ requests.
 * @param options The client dependencies.
 * @param options.fetch The fetch function to send requests with.
 * @param options.tokenStore The store that holds the workflow token.
 */
export function createClient({ fetch, tokenStore }) {
  async function request(path, query, token) {
    const params = new URLSearchParams();
    for (const [key, value] of Object.entries(query || {})) {
      if (value !== undefined && value !== null && value !== "") params.set(key, String(value));
    }
    const suffix = params.size > 0 ? `?${params}` : "";
    let response;
    try {
      response = await fetch(`${PREFIX}${path}${suffix}`, {
        method: "GET",
        headers: { Authorization: `Bearer ${token}`, Accept: "application/json" },
        credentials: "omit",
        referrerPolicy: "no-referrer",
      });
    } catch {
      throw new ApiError("network", 0, "", "network failure");
    }
    if (!response.ok) {
      const error = await failure(response);
      if (error.kind === "unauthorized") tokenStore.forget();
      throw error;
    }
    return response.json();
  }

  return {
    async verify(token) {
      const catalogue = await request("catalogue", {}, token);
      if (!tokenStore.set(token)) throw new ApiError("storage", 0, "", "session storage is unavailable");
      return catalogue;
    },
    processes({ count = 50, cursor, prefix } = {}) {
      return request("processes", { count, continue: cursor, prefix }, tokenStore.get());
    },
    process(id) {
      return request(`processes/${encodeURIComponent(id)}`, {}, tokenStore.get());
    },
    runs({ count = 20, cursor, process, status, from, to } = {}) {
      return request("runs", { count, continue: cursor, process, status, from, to }, tokenStore.get());
    },
    run(runId) {
      return request(`runs/${encodeURIComponent(runId)}`, {}, tokenStore.get());
    },
  };
}
