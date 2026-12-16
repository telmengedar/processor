import test from "node:test";
import assert from "node:assert/strict";
import { createClient, ApiError } from "../static/js/api.js";
import { installFakeDom, findAll } from "./fakedom.mjs";

const reply = (status, body) => ({ status, ok: status >= 200 && status < 300, json: async () => body });
const tick = () => new Promise((resolve) => setImmediate(resolve));
let entry = 0;

function storage(token = "") {
  const data = new Map(token ? [["processor.workflowToken", token]] : []);
  const writes = [];
  return { data, writes, get length() { return data.size; }, key: (i) => [...data.keys()][i], getItem: (key) => data.get(key) || null, setItem: (key, value) => { writes.push(key); data.set(key, value); }, removeItem: (key) => data.delete(key) };
}

async function open({ session = reply(200, { mode: "cookie" }), saved = "", blocked = false, catalogue = reply(200, {}), loops = reply(200, { loops: [], hasMore: false }) } = {}) {
  installFakeDom();
  const app = document.createElement("main"), forget = document.createElement("button");
  document.getElementById = (id) => ({ app, forget })[id];
  const store = storage(saved), calls = [], events = new Map();
  globalThis.window = {
    location: { hash: "#/loops" },
    get sessionStorage() { if (blocked) throw new Error("blocked"); return store; },
    addEventListener: (name, listener) => events.set(name, listener),
    fetch: async (url, init) => {
      calls.push({ url, init });
      if (url === "/ui/session") { if (session instanceof Error) throw session; return session; }
      if (url === "/workflow/catalogue") return catalogue;
      if (url.startsWith("/workflow/loops")) return loops;
      throw new Error(`Unexpected request ${url}`);
    },
  };
  await import(`../static/js/main.js?session-test=${entry++}`);
  await tick();
  return { app, forget, store, calls, events };
}

test("setup first use opens the empty loops view without a token or storage access, with main focus", async () => {
  const env = await open({ blocked: true });
  assert.deepEqual(env.calls.map((call) => call.url), ["/ui/session", "/workflow/catalogue", "/workflow/loops?count=50"]);
  assert.match(env.app.textContent, /No loops yet/);
  assert.equal(document.activeElement, env.app);
  assert.deepEqual(env.app.focusOptions, { preventScroll: true });
  assert.equal(findAll(env.app, (node) => node.getAttribute("id") === "token").length, 0);
  assert.equal(env.forget.hidden, true);
  assert.equal(env.store.writes.length, 0);
  for (const { init } of env.calls) {
    assert.equal(init.credentials, "same-origin");
    assert.equal(init.headers.Authorization, undefined);
    assert.ok(!init.method || init.method === "GET");
  }
});

test("positive setup mode ignores a stale saved Bearer and navigation keeps the cookie mode", async () => {
  const env = await open({ saved: "stale" });
  assert.match(env.app.textContent, /No loops yet/);
  await env.events.get("hashchange")();
  assert.equal(env.calls.filter((call) => call.url === "/ui/session").length, 1);
  assert.equal(env.calls.filter((call) => call.url === "/workflow/catalogue").length, 1);
  assert.equal(env.store.data.get("processor.workflowToken"), "stale");
  assert.equal(env.store.writes.length, 0);
  for (const { init } of env.calls) assert.equal(init.headers.Authorization, undefined);
});

test("ordinary mode keeps the accessible Bearer form and verifies and stores a manually entered token", async () => {
  const env = await open({ session: reply(404, {}) });
  assert.deepEqual(env.calls.map((call) => call.url), ["/ui/session"]);
  const input = findAll(env.app, (node) => node.getAttribute("id") === "token")[0];
  assert.equal(input.getAttribute("type"), "password");
  assert.equal(input.getAttribute("aria-describedby"), "token-help");
  assert.equal(findAll(env.app, (node) => node.tag === "label")[0].getAttribute("for"), "token");
  input.value = "manual";
  await env.app.querySelector("form").listeners.get("submit")({ preventDefault() {} });
  await tick();
  assert.match(env.app.textContent, /No loops yet/);
  assert.equal(env.store.data.get("processor.workflowToken"), "manual");
  assert.equal(env.forget.hidden, false);
  for (const { init } of env.calls.slice(1)) {
    assert.equal(init.headers.Authorization, "Bearer manual");
    assert.equal(init.credentials, "omit");
  }
  env.forget.click();
  await tick();
  assert.match(env.app.textContent, /Workflow token/);
  assert.equal(env.store.data.has("processor.workflowToken"), false);
});

test("ordinary 401 returns to Bearer login while setup 401 asks to reload the local session", async () => {
  const unauthorized = reply(401, { error: { code: "unauthorized", message: "rejected" } });
  const normal = await open({ session: reply(404, {}), saved: "bad", loops: unauthorized });
  assert.ok(normal.calls.some((call) => call.url.startsWith("/workflow/loops")));
  assert.match(normal.app.textContent, /The token was rejected/);
  assert.match(normal.app.textContent, /Workflow token/);
  const setup = await open({ catalogue: unauthorized, saved: "old" });
  assert.ok(setup.calls.some((call) => call.url === "/workflow/catalogue"));
  assert.equal(setup.store.data.get("processor.workflowToken"), "old");
  assert.match(setup.app.textContent, /Local session expired/);
  assert.match(setup.app.textContent, /Reload this page/);
  assert.equal(findAll(setup.app, (node) => node.getAttribute("id") === "token").length, 0);
});

test("session discovery failure is visible and retryable; unknown mode never enables cookies for workflow calls", async () => {
  const failed = await open({ session: new Error("offline") });
  assert.deepEqual(failed.calls.map((call) => call.url), ["/ui/session"]);
  assert.match(failed.app.textContent, /Service unreachable/);
  assert.equal(failed.app.querySelector("button").textContent, "Retry");
  assert.equal(document.activeElement, failed.app);
  const unknown = await open({ session: reply(200, { mode: "unexpected" }), saved: "manual" });
  assert.deepEqual(unknown.calls.map((call) => call.url), ["/ui/session"]);
  assert.match(unknown.app.textContent, /unknown authentication mode/);
});

test("cookie writes and execution use only same-origin cookie credentials with blocked token storage", async () => {
  const calls = [];
  const client = createClient({
    tokenStore: { get() { throw new Error("must ignore saved token"); }, set() { throw new Error("must not save token"); }, forget() {} },
    fetch: async (url, init) => {
      calls.push({ url, init });
      if (url === "/ui/session") return reply(200, { mode: "cookie" });
      if (url === "/workflow/runs") return reply(200, { runId: "r1", response: { status: "completed" } });
      return reply(200, {});
    },
  });
  assert.equal(await client.initialize(), true);
  await client.catalogue();
  await client.processes();
  await client.process(2);
  await client.runs();
  await client.run("r1");
  await client.loops();
  await client.loop(1);
  await client.validate({ version: 2 });
  await client.publish(1, { baseRevision: 1, blueprint: { version: 2 }, note: "" });
  await client.createLoop({ name: "Auth", adopt: 1 });
  await client.setCurrent(1, { revisionId: 2, baseRevision: 1 });
  await client.startRun(2, {});
  assert.equal(calls.length, 13);
  assert.equal(calls[10].init.method, "POST");
  assert.equal(calls[11].init.method, "PUT");
  assert.equal(calls[12].init.method, "POST");
  for (const { init } of calls) {
    assert.equal(init.credentials, "same-origin");
    assert.equal(init.headers.Authorization, undefined);
  }
});

test("failed discovery retries and ordinary 404 does not parse a response body", async () => {
  let count = 0;
  const client = createClient({ tokenStore: {}, fetch: async () => ++count === 1 ? reply(503, { error: { code: "unavailable", message: "wait" } }) : { status: 404 } });
  await assert.rejects(client.initialize(), (error) => error instanceof ApiError && error.status === 503);
  assert.equal(await client.initialize(), false);
  assert.equal(await client.initialize(), false);
  assert.equal(count, 2);
});
