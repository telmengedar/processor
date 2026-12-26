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
    [503, "loops_unavailable", "loops_unavailable"],
    [409, "revision_conflict", "conflict"],
    [409, "loop_name_taken", "name_taken"],
    [409, "revision_in_loop", "revision_in_loop"],
    [409, "operator_managed", "operator_managed"],
    [409, "something_else", "other"],
    [422, "invalid_request", "rejected"],
    [422, "script_sandbox_unavailable", "rejected"],
    [422, "", "invalid_draft"],
    [502, "publication_incomplete", "publication_failed"],
    [502, "publication_unverified", "publication_failed"],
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

test("a write carries its method, JSON body and Bearer header, with no credentials", async () => {
  const { client, calls } = setup(() => reply(201, { loop: { id: 3 } }));
  await client.createLoop({ name: "Chat", description: "d", adopt: 7, note: "" });
  await client.setCurrent(3, { revisionId: 5, baseRevision: 9 });
  assert.equal(calls.length, 2);
  assert.equal(calls[0].url, "/workflow/loops");
  assert.equal(calls[0].init.method, "POST");
  assert.deepEqual(JSON.parse(calls[0].init.body), { name: "Chat", description: "d", adopt: 7, note: "" });
  assert.equal(calls[1].url, "/workflow/loops/3/current");
  assert.equal(calls[1].init.method, "PUT");
  assert.deepEqual(JSON.parse(calls[1].init.body), { revisionId: 5, baseRevision: 9 });
  for (const call of calls) {
    assert.equal(call.init.headers.Authorization, "Bearer secret");
    assert.equal(call.init.headers["Content-Type"], "application/json");
    assert.equal(call.init.credentials, "omit");
    assert.ok(!call.url.includes("secret"));
  }
});

test("reads send no body and no content type", async () => {
  const { client, calls } = setup(() => reply(200, { loops: [] }));
  await client.loops({ count: 10, cursor: 20 });
  await client.loop(4);
  assert.equal(calls.length, 2);
  assert.equal(calls[0].url, "/workflow/loops?count=10&continue=20");
  assert.equal(calls[1].url, "/workflow/loops/4");
  for (const call of calls) {
    assert.equal(call.init.method, "GET");
    assert.equal(call.init.body, undefined);
    assert.equal(call.init.headers["Content-Type"], undefined);
  }
});

test("a failed write is never sent a second time", async () => {
  const answers = [() => reply(502, envelope("graph_unavailable")), () => reply(409, envelope("revision_conflict")), () => {
    throw new TypeError("failed");
  }];
  for (const answer of answers) {
    const { client, calls } = setup(answer);
    await assert.rejects(client.setCurrent(3, { revisionId: 5, baseRevision: 9 }));
    await new Promise((resolve) => setTimeout(resolve, 5));
    assert.equal(calls.length, 1);
  }
});

test("a conflict carries the current revision and a publication failure the allocated nodes", async () => {
  const conflict = setup(() => reply(409, { error: { code: "revision_conflict", message: "the loop's current revision is 9", details: { current: 9 } } }));
  await assert.rejects(conflict.client.setCurrent(3, { revisionId: 5, baseRevision: 4 }), (e) => e.kind === "conflict" && e.details.current === 9 && e.status === 409);
  const left = setup(() => reply(502, { error: { code: "publication_incomplete", message: "stopped", details: { allocated: [11, 12] } } }));
  await assert.rejects(left.client.createLoop({ name: "n", adopt: 1 }), (e) => e.kind === "publication_failed" && e.details.allocated.length === 2);
  const plain = setup(() => reply(404, envelope("not_found")));
  await assert.rejects(plain.client.loop(1), (e) => e.kind === "not_found" && Object.keys(e.details).length === 0 && e.body === null);
});

test("a 422 validation body, which is no error envelope, reaches the failure", async () => {
  const validation = { valid: false, lint: [{ symbol: "a", code: "x", message: "m" }], warnings: [] };
  const { client } = setup(() => reply(422, validation));
  await assert.rejects(client.createLoop({ name: "n", adopt: 1 }), (e) => e.kind === "invalid_draft" && e.body.lint[0].symbol === "a");
  const refused = setup(() => reply(422, envelope("invalid_request", "the revision does not load now")));
  await assert.rejects(refused.client.setCurrent(1, { revisionId: 2, baseRevision: 3 }), (e) => e.kind === "rejected" && e.message === "the revision does not load now" && e.body === null);
});

test("loops_unavailable keeps the token and is not the full-page API-not-configured state", async () => {
  const { client, tokenStore } = setup(() => reply(503, envelope("loops_unavailable")));
  await assert.rejects(client.loops(), (e) => e.kind === "loops_unavailable");
  assert.equal(tokenStore.get(), "secret");
  const info = describe(new ApiError("loops_unavailable", 503, "loops_unavailable", "x"));
  assert.notEqual(info.title, "API not configured");
  assert.match(info.message, /workflow root/);
});

test("describe words the loop refusals", () => {
  const word = (kind, message = "server says") => describe(new ApiError(kind, 409, "c", message), "loop");
  assert.match(word("conflict").message, /Nothing was changed/);
  assert.match(word("name_taken").message, /already carries this name/);
  assert.equal(word("revision_in_loop", "the revision is already a member of loop 5").message, "the revision is already a member of loop 5");
  assert.match(word("operator_managed").message, /task operator/);
  assert.equal(word("rejected").message, "server says");
  assert.equal(word("publication_failed").message, "server says");
  for (const kind of ["conflict", "name_taken", "revision_in_loop", "operator_managed", "rejected", "invalid_draft", "publication_failed", "loops_unavailable"]) assert.equal(word(kind).retry, false, kind);
});

test("validate posts the blueprint and publish posts baseRevision with the blueprint and an optional note, each once", async () => {
  const { client, calls } = setup(() => reply(200, { valid: true }));
  const blueprint = { version: 2, nodes: [], edges: [] };
  await client.validate(blueprint);
  await client.publish(3, { baseRevision: 9, blueprint, note: "tone" });
  await client.publish(3, { baseRevision: 9, blueprint, note: "" });
  assert.deepEqual(calls.map((c) => [c.init.method, c.url]), [["POST", "/workflow/validate"], ["POST", "/workflow/loops/3/revisions"], ["POST", "/workflow/loops/3/revisions"]]);
  assert.deepEqual(JSON.parse(calls[0].init.body), blueprint);
  assert.deepEqual(JSON.parse(calls[1].init.body), { baseRevision: 9, blueprint, note: "tone" });
  assert.deepEqual(JSON.parse(calls[2].init.body), { baseRevision: 9, blueprint });
  for (const call of calls) assert.equal(call.init.headers.Authorization, "Bearer secret");
});

test("a failed publish is never sent again and its refusals reach the caller with their facts", async () => {
  const lost = setup(() => {
    throw new TypeError("offline");
  });
  await assert.rejects(lost.client.publish(3, { baseRevision: 9, blueprint: {} }), (e) => e.kind === "network");
  assert.equal(lost.calls.length, 1);
  const half = setup(() => reply(502, { error: { code: "publication_incomplete", message: "stopped", details: { allocated: [5, 6] } } }));
  await assert.rejects(half.client.publish(3, { baseRevision: 9, blueprint: {} }), (e) => e.kind === "publication_failed" && e.details.allocated.length === 2);
  assert.equal(half.calls.length, 1);
  const invalid = setup(() => reply(422, { valid: false, lint: [{ symbol: "a", code: "c", message: "m" }], warnings: [] }));
  await assert.rejects(invalid.client.publish(3, { baseRevision: 9, blueprint: {} }), (e) => e.kind === "invalid_draft" && e.body.lint.length === 1);
});
