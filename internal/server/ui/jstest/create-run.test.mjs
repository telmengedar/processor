import test from "node:test";
import assert from "node:assert/strict";
import { readFileSync } from "node:fs";
import { echoBlueprint, addStep, removeStep } from "../static/js/createmodel.js";
import { createClient, ApiError } from "../static/js/api.js";
import { createDraftStore } from "../static/js/draftstore.js";
import { parseRoute } from "../static/js/router.js";
import { findAll, installFakeDom } from "./fakedom.mjs";
import { argumentValue, runForm } from "../static/js/runform.js";
import { editorView } from "../static/js/editor.js";
import { loopsView } from "../static/js/loops.js";
import { processListView } from "../static/js/views.js";

installFakeDom();
const catalogue = JSON.parse(readFileSync(new URL("./catalogue.json", import.meta.url)));
const valid = { valid: true, lint: [], warnings: [] };
const byId = (root, id) => findAll(root, (node) => node.getAttribute("id") === id)[0];
const button = (root, label) => findAll(root, (node) => node.tag === "button" && node.textContent === label)[0];
const tick = () => new Promise((resolve) => setTimeout(resolve, 5));
const submit = (root) => root.listeners.get("submit")({ preventDefault() {} });
function clientWith(reply) {
  const calls = [];
  const store = { value: "synthetic", get() { return this.value; }, forget() { this.value = ""; } };
  const client = createClient({ tokenStore: store, fetch: async (url, init) => { calls.push({ url, init }); return reply(url, init); } });
  return { client, calls, store };
}
function response(status, body) { return { ok: status < 300, status, statusText: "synthetic", json: async () => body }; }

test("CreateProcessFromLists: normal and empty lists expose creation without writes", async () => {
  for (const empty of [true, false]) {
    const client = { loops: async () => ({ loops: empty ? [] : [{ id: 2, name: "Saved", current: { id: 3 }, revisions: 1 }], hasMore: false }), processes: async () => ({ processes: empty ? [] : [{ id: 3, name: "Saved" }], hasMore: false }) };
    for (const view of [await loopsView({ client }), await processListView({ client })]) assert.ok(findAll(view, (node) => node.tag === "a" && node.getAttribute("href") === "#/processes/new").length > 0);
  }
  assert.deepEqual(parseRoute("#/processes/new"), { name: "create", select: "" });
});

test("EchoStarter has explicit native v2 identity, exact input/output binding and no model/tool", () => {
  const b = echoBlueprint();
  assert.equal(b.version, 2);
  assert.equal(b.entry, "return_result");
  assert.deepEqual(b.nodes[0].body, { version: 2, key: "return_result", kind: "return", output: { text: { source: "argument", path: "text" } } });
  assert.equal(b.nodes.length, 1);
  assert.deepEqual(b.edges, []);
  assert.deepEqual(b.inputs, b.outputs);
});

test("AddConnectEditSaveReopen structural model keeps Entry and references; remove never leaves dangling Entry", () => {
  const b = echoBlueprint();
  const next = addStep(b, { key: "select_data", kind: "action", references: [{ role: "tool", type: "process-tool", body: { builtin: "select" } }] });
  assert.equal(next.entry, b.entry);
  assert.equal(b.nodes.length, 1);
  assert.deepEqual(next.edges, [{ from: "select_data_tool", to: "select_data", role: "tool" }]);
  assert.deepEqual(next.nodes.find((node) => node.symbol === "select_data").body.input, {});
  next.edges.push({ from: "select_data", to: b.entry, default: true });
  next.entry = "select_data";
  next.exception = "select_data";
  assert.throws(() => removeStep(next, "select_data", "missing"), /surviving/);
  const removed = removeStep(next, "select_data", b.entry);
  assert.equal(removed.entry, b.entry);
  assert.equal(removed.exception, undefined);
  assert.deepEqual(removed.edges, []);
  assert.ok(removed.nodes.some((node) => node.symbol === "select_data_tool"));
  assert.throws(() => removeStep(b, b.entry, ""));
  assert.throws(() => addStep(b, { key: "return_result", kind: "return" }));
});

test("KnownFailedRunRetainsIdentity: failed native envelope survives non2xx, exact saved ID/args and no override", async () => {
  const answer = { runId: "synthetic-run", response: { status: "failed", error: { code: "invalid_binding", message: "missing" }, trace: [{ ordinal: 1 }] } };
  const env = clientWith(() => response(422, answer));
  assert.deepEqual(await env.client.startRun(71, { text: "synthetic" }), answer);
  assert.equal(env.calls.length, 1);
  assert.equal(env.calls[0].url, "/workflow/runs");
  assert.deepEqual(JSON.parse(env.calls[0].init.body), { processId: 71, arguments: { text: "synthetic" } });
  assert.equal(env.calls[0].init.credentials, "omit");
  assert.equal(env.calls[0].init.headers.Authorization, "Bearer synthetic");
});

test("Run auth refusal clears token; unreadable answer is unknown without replay", async () => {
  const auth = clientWith(() => response(401, { error: { code: "unauthorized", message: "refused" } }));
  await assert.rejects(auth.client.startRun(71, {}), (e) => e.kind === "unauthorized");
  assert.equal(auth.store.value, "");
  const lost = clientWith(() => ({ ok: true, status: 200, json: async () => { throw Error("lost"); } }));
  await assert.rejects(lost.client.startRun(71, {}), (e) => e.kind === "network");
  assert.equal(lost.calls.length, 1);
});

test("Run argument controls preserve types, false, zero and explicit JSON; invalid values are not defaulted", () => {
  for (const [type, text, want] of [["string", "", ""], ["boolean", "false", false], ["number", "0", 0], ["integer", "2", 2], ["nodeRef", "12", 12], ["array", "[]", []], ["object", "{}", {}]]) assert.deepEqual(argumentValue({ type }, text), want);
  for (const [type, text] of [["boolean", ""], ["integer", "1.5"], ["nodeRef", "0"], ["object", "[]"], ["array", "{}"], ["number", ""]]) assert.throws(() => argumentValue({ type }, text));
});

test("UnknownRunNeverReplayed: pending double submit and lost response keep exact entered arguments", async () => {
  let reject;
  const calls = [];
  const root = runForm({ client: { startRun: (id, args) => { calls.push({ id, args }); return new Promise((_, no) => { reject = no; }); } }, revision: { process: { id: 71, name: "Echo" }, blueprint: echoBlueprint() } });
  byId(root, "run-argument-text").value = "synthetic";
  const form = root.querySelector("form");
  const running = submit(form);
  await submit(form);
  assert.equal(calls.length, 1);
  assert.equal(button(root, "Run process").disabled, true);
  reject(new ApiError("network", 0, "", "lost"));
  await running;
  await submit(form);
  assert.equal(calls.length, 1);
  assert.match(root.textContent, /Run outcome unknown/);
  assert.equal(byId(root, "run-argument-text").value, "synthetic");
});

test("Failed run UI retains returned trace/output when async recording is not available", async () => {
  const root = runForm({ client: { startRun: async () => ({ runId: "synthetic-run", response: { status: "failed", output: { retained: true }, trace: [{ key: "bad_binding" }], error: { code: "invalid_binding", message: "missing" } } }), run: async () => { throw new ApiError("not_found", 404, "", ""); } }, revision: { process: { id: 71 }, blueprint: echoBlueprint() } });
  await submit(root.querySelector("form"));
  assert.match(root.textContent, /Failed/);
  assert.match(root.textContent, /bad_binding/);
  assert.match(root.textContent, /invalid_binding/);
  await button(root, "Check run record").click();
  assert.match(root.textContent, /Run record not available yet/);
  assert.match(root.textContent, /retained/);
});

async function newEditor(over = {}) {
  globalThis.window = { location: { hash: "#/processes/new" } };
  const store = over.store || createDraftStore(null);
  const sent = [];
  const client = { catalogue: async () => catalogue, validate: async () => valid, createLoop: async (body) => { sent.push(body); return { loop: { id: 81 }, revision: { id: 82, name: "Echo r1" } }; }, ...over.client };
  const context = { client, store, schedule: () => () => {}, fail: (e) => { throw e; } };
  const view = await editorView(context, { name: "create", id: 0 });
  await tick();
  return { view, store, client, sent, context };
}
function typeName(view, value) { const field = byId(view, "process-name"); field.value = value; field.listeners.get("input")(); }
async function validate(env) { await button(env.view, "Validate").click(); }
async function save(env) { button(env.view, "Save process…").click(); await button(env.view, "Save process").click(); await tick(); }

test("NewDraftRecoveryAndSave: no allocation before Save; draft survives reopen; exact blueprint creation clears only observed success", async () => {
  const env = await newEditor();
  assert.equal(env.sent.length, 0);
  assert.equal(button(env.view, "Save process…").disabled, true);
  typeName(env.view, "Synthetic echo");
  await validate(env);
  const recovered = await newEditor({ store: env.store });
  assert.equal(byId(recovered.view, "process-name").value, "Synthetic echo");
  await validate(recovered);
  await save(recovered);
  assert.equal(recovered.sent.length, 1);
  assert.equal(recovered.sent[0].name, "Synthetic echo");
  assert.equal(recovered.sent[0].blueprint.nodes[0].body.kind, "return");
  assert.equal(recovered.store.load(0), null);
  assert.equal(window.location.hash, "#/processes/82");
});

test("Unknown first Save is retained across reload and cannot be sent again automatically or by the held action", async () => {
  let writes = 0;
  const env = await newEditor({ client: { createLoop: async () => { writes++; throw new ApiError("network", 0, "", "lost"); } } });
  typeName(env.view, "Synthetic lost");
  await validate(env);
  await save(env);
  assert.equal(writes, 1);
  assert.ok(env.store.load(0).outcomeUnknown);
  assert.equal(button(env.view, "Save process…").disabled, true);
  const recovered = await newEditor({ store: env.store });
  assert.ok(recovered.store.load(0).outcomeUnknown);
  assert.equal(button(recovered.view, "Save process…").disabled, true);
  assert.equal(recovered.sent.length, 0);
});


test("A lost first Save answered after leaving still marks the matching stored draft unknown", async () => {
  let reject;
  const env = await newEditor({ client: { createLoop: () => new Promise((_, no) => { reject = no; }) } });
  typeName(env.view, "Synthetic late loss");
  await validate(env);
  let live = true;
  env.context.live = () => live;
  const view = await editorView(env.context, { name: "create", id: 0 });
  env.view = view;
  await tick();
  button(view, "Save process…").click();
  button(view, "Save process").click();
  live = false;
  reject(new ApiError("network", 0, "", "lost"));
  await tick();
  assert.ok(env.store.load(0).outcomeUnknown);
});

test("Malformed success never clears a new draft or guesses the saved identity", async () => {
  const env = await newEditor({ client: { createLoop: async () => ({}) } });
  typeName(env.view, "Synthetic malformed answer");
  await validate(env);
  await save(env);
  assert.ok(env.store.load(0).outcomeUnknown);
  assert.equal(button(env.view, "Save process…").disabled, true);
});

test("InvalidDraftCorrectionRetainsWork: late green does not release a newer invalid name", async () => {
  let resolve;
  const env = await newEditor();
  typeName(env.view, "Synthetic old valid");
  env.client.validate = () => new Promise((yes) => { resolve = yes; });
  const validating = button(env.view, "Validate").click();
  typeName(env.view, "");
  resolve(valid);
  await validating;
  assert.equal(button(env.view, "Save process…").disabled, true);
  assert.equal(env.store.load(0).processName, "");
});
