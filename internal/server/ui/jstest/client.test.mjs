import test from "node:test";
import assert from "node:assert/strict";
import { ApiError, classify, createClient, describe } from "../static/js/api.js";
import { createTokenStore } from "../static/js/token.js";

function memoryStorage(initial = {}) {
  const data = new Map(Object.entries(initial));
  return {
    getItem: (k) => (data.has(k) ? data.get(k) : null),
    setItem: (k, v) => data.set(k, v),
    removeItem: (k) => data.delete(k),
    size: () => data.size,
  };
}

function reply(status, body) {
  return { ok: status >= 200 && status < 300, status, statusText: "text", json: async () => body };
}

function setup(responder) {
  const calls = [];
  const storage = memoryStorage();
  const tokenStore = createTokenStore(storage);
  tokenStore.set("secret");
  const fetch = async (url, init) => {
    calls.push({ url, init });
    return responder(url, init);
  };
  return { calls, storage, tokenStore, client: createClient({ fetch, tokenStore }) };
}

const envelope = (code, message = "m") => ({ error: { code, message } });

test("requests go to the same-origin /workflow/ prefix with the Bearer header", async () => {
  const { client, calls } = setup(() => reply(200, { processes: [] }));
  await client.processes({ count: 20, cursor: 40, prefix: "gang" });
  assert.equal(calls.length, 1);
  assert.equal(calls[0].url, "/workflow/processes?count=20&continue=40&prefix=gang");
  assert.equal(calls[0].init.headers.Authorization, "Bearer secret");
  assert.equal(calls[0].init.credentials, "omit");
});

test("the token never appears in a URL", async () => {
  const { client, calls } = setup(() => reply(200, {}));
  await client.process(12);
  await client.processes();
  assert.equal(calls.length, 2);
  for (const call of calls) {
    assert.ok(call.url.startsWith("/workflow/"));
    assert.ok(!call.url.includes("secret"));
  }
});

test("verify stores the token only after the catalogue accepts it", async () => {
  const { client, storage, tokenStore } = setup((url, init) => (init.headers.Authorization === "Bearer good" ? reply(200, { tools: [] }) : reply(401, envelope("unauthorized"))));
  tokenStore.forget();
  await assert.rejects(client.verify("bad"), (e) => e.kind === "unauthorized");
  assert.equal(storage.size(), 0);
  await client.verify("good");
  assert.equal(tokenStore.get(), "good");
});

test("a 401 clears the stored token", async () => {
  const { client, tokenStore } = setup(() => reply(401, envelope("unauthorized")));
  await assert.rejects(client.processes(), (e) => e instanceof ApiError && e.kind === "unauthorized");
  assert.equal(tokenStore.get(), "");
});

test("a 503 workflow_api_unavailable keeps the token", async () => {
  const { client, tokenStore } = setup(() => reply(503, envelope("workflow_api_unavailable")));
  await assert.rejects(client.processes(), (e) => e.kind === "unavailable");
  assert.equal(tokenStore.get(), "secret");
});

test("every status of the error table maps to its kind", () => {
  const rows = [
    [401, "unauthorized", "unauthorized"],
    [503, "workflow_api_unavailable", "unavailable"],
    [503, "runs_unavailable", "runs_unavailable"],
    [404, "not_found", "not_found"],
    [502, "graph_unavailable", "graph_unavailable"],
    [500, "export_failed", "internal"],
    [500, "internal_error", "internal"],
    [400, "invalid_request", "invalid_request"],
    [418, "teapot", "other"],
    [502, "something_else", "other"],
  ];
  for (const [status, code, kind] of rows) assert.equal(classify(status, code), kind, `${status} ${code}`);
});

test("a transport failure becomes the network kind and an unreadable body keeps the status", async () => {
  const down = setup(() => {
    throw new TypeError("failed");
  });
  await assert.rejects(down.client.processes(), (e) => e.kind === "network");
  const odd = setup(() => ({ ok: false, status: 500, statusText: "broken", json: async () => ({}) }));
  await assert.rejects(odd.client.processes(), (e) => e.kind === "internal" && e.message === "broken");
});

test("describe words each kind and offers a retry only where it can help", () => {
  const kinds = ["unauthorized", "unavailable", "runs_unavailable", "not_found", "graph_unavailable", "internal", "invalid_request", "network", "other"];
  const retry = kinds.filter((kind) => describe(new ApiError(kind, 0, "c", "msg"), "process").retry);
  assert.deepEqual(retry, ["graph_unavailable", "network"]);
  assert.equal(describe(new ApiError("not_found", 404, "not_found", "x"), "process").message, "No such process.");
  assert.match(describe(new ApiError("unavailable", 503, "", "")).message, /not configured/);
  assert.match(describe(new ApiError("network", 0, "", "")).message, /tunnel/);
  assert.equal(describe(new ApiError("other", 418, "teapot", "short")).title, "teapot");
});

test("the token store survives a throwing storage", () => {
  const broken = { getItem: () => { throw new Error("x"); }, setItem: () => { throw new Error("x"); }, removeItem: () => { throw new Error("x"); } };
  const store = createTokenStore(broken);
  assert.equal(store.get(), "");
  assert.equal(store.set("t"), false);
  assert.equal(store.forget(), undefined);
});

test("verify keeps the token out of storage when the catalogue answers 503, 502 or the network fails", async () => {
  const answers = [
    () => reply(503, envelope("workflow_api_unavailable")),
    () => reply(502, envelope("graph_unavailable")),
    () => {
      throw new TypeError("failed");
    },
  ];
  for (const answer of answers) {
    const { client, storage, tokenStore } = setup(answer);
    tokenStore.forget();
    await assert.rejects(client.verify("candidate"));
    assert.equal(storage.size(), 0);
    assert.equal(tokenStore.get(), "");
  }
});

test("verify fails visibly when the token cannot be kept", async () => {
  const blocked = { getItem: () => null, setItem: () => { throw new Error("blocked"); }, removeItem: () => {} };
  const tokenStore = createTokenStore(blocked);
  const client = createClient({ fetch: async () => reply(200, {}), tokenStore });
  await assert.rejects(client.verify("good"), (e) => e instanceof ApiError && e.kind === "storage");
  assert.match(describe(new ApiError("storage", 0, "", "")).message, /session storage/);
});
