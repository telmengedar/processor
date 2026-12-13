import test from "node:test";
import assert from "node:assert/strict";
import { readFileSync } from "node:fs";
import { installFakeDom, findAll } from "./fakedom.mjs";
import { editorView } from "../static/js/editor.js";
import { createDraftStore } from "../static/js/draftstore.js";
import { newCreationId, echoBlueprint } from "../static/js/createmodel.js";
import { newDraft } from "../static/js/editmodel.js";
import { ApiError } from "../static/js/api.js";

installFakeDom();
const catalogue = JSON.parse(readFileSync(new URL("./catalogue.json", import.meta.url)));
const VALID = { valid: true, lint: [], warnings: [] };
const tick = () => new Promise((resolve) => setTimeout(resolve, 5));
const byId = (root, id) => findAll(root, (node) => node.getAttribute("id") === id)[0];
const button = (root, text) => findAll(root, (node) => node.tag === "button" && node.textContent === text)[0];
function type(view, id, value) { const field = byId(view, id); field.value = value; field.listeners.get("input")(); }
function storage() {
  const data = new Map();
  return { get length() { return data.size; }, key: (i) => [...data.keys()][i] ?? null, getItem: (key) => data.get(key) ?? null, setItem: (key, value) => data.set(key, value), removeItem: (key) => data.delete(key) };
}
function setup(store = createDraftStore(null)) {
  globalThis.window = { location: { hash: "#/processes/new" } };
  const requests = [], pending = [], flashes = [], failures = [];
  const context = { store, schedule: () => () => {}, fail: (error) => failures.push(error), flash: { set: (...args) => flashes.push(args) }, client: {
    catalogue: async () => catalogue, validate: async () => VALID,
    createLoop: (body) => { requests.push(body); return new Promise((resolve, reject) => pending.push({ resolve, reject })); },
  } };
  return { store, requests, pending, flashes, failures, context };
}
async function open(env, live = () => true) { const view = await editorView({ ...env.context, live }, { name: "create", id: 0 }); await tick(); return view; }
async function begin(view) { await button(view, "Validate").click(); button(view, "Save process…").click(); return { finished: button(view, "Save process").click() }; }
function discard(view) {
  button(view, "Discard draft").click();
  assert.match(view.textContent, /does not cancel an earlier Save; it may still publish/);
  button(view, "Discard draft").click();
}
function settle(env, outcome) {
  if (outcome === "success") env.pending[0].resolve({ loop: { id: 81 }, revision: { id: 82 } });
  else env.pending[0].reject(new ApiError("network", 0, "", "synthetic lost answer"));
}
function edit(view, variant) {
  if (variant === "name") type(view, "process-name", "Newer raw name ");
  if (variant === "description") type(view, "process-description", "Newer description");
  if (variant === "note") type(view, "draft-note", "Newer note");
  if (variant === "working") type(view, "sf-output-0-value-path", "text.missing");
  if (variant === "stepSpec") type(view, "new-step-key", "pending_step");
  if (variant === "invalid") { button(view, "Edit as JSON").click(); type(view, "body-edit", "{"); }
}

test("CreationIdentityHttpAndLoopPreservation: IDs survive storage and editing, change after Discard, need no secure-context crypto", async () => {
  const crypto = Object.getOwnPropertyDescriptor(globalThis, "crypto"), clock = Date.now, random = Math.random;
  try {
    Object.defineProperty(globalThis, "crypto", { configurable: true, value: undefined });
    Date.now = () => 0; Math.random = () => 0;
    const first = newCreationId();
    assert.ok(first);
    assert.notEqual(newCreationId(first), first);
    const counter = Number(newCreationId().split("-").at(-1));
    const next = `0--${counter + 1}`;
    assert.notEqual(newCreationId(next), next, "an exact loaded-ID collision is skipped");
  } finally { Date.now = clock; Math.random = random; if (crypto) Object.defineProperty(globalThis, "crypto", crypto); else delete globalThis.crypto; }
  const disk = storage(), env = setup(createDraftStore(disk));
  const firstView = await open(env);
  const id = env.store.load(0).creationId;
  assert.equal(typeof id, "string"); assert.ok(id.length);
  type(firstView, "process-name", "Stable lifetime");
  type(firstView, "process-description", "Restored authoring");
  const restored = setup(createDraftStore(disk));
  const restoredView = await open(restored);
  assert.equal(restored.store.load(0).creationId, id);
  assert.equal(byId(restoredView, "process-description").value, "Restored authoring");
  discard(restoredView);
  assert.equal(restored.store.load(0), null);
  await open(restored);
  assert.notEqual(restored.store.load(0).creationId, id);
  const numeric = newDraft({ id: 3, current: { id: 5 }, history: [] }, { process: { id: 5 }, blueprint: echoBlueprint() });
  assert.equal(Object.hasOwn(numeric, "creationId"), false);
});

test("SameCreationSuccessUnchangedClears: restored ownership clears only its matching snapshot; local ID is absent from the creation payload", async () => {
  const disk = storage(), original = setup(createDraftStore(disk));
  const firstView = await open(original); type(firstView, "process-name", "Saved restored draft");
  const id = original.store.load(0).creationId;
  const env = setup(createDraftStore(disk)), view = await open(env);
  assert.equal(env.store.load(0).creationId, id);
  const save = await begin(view);
  assert.equal(env.requests.length, 1);
  assert.equal(JSON.stringify(env.requests[0]).includes(id), false);
  assert.deepEqual(Object.keys(env.requests[0]).sort(), ["blueprint", "description", "name", "note"]);
  settle(env, "success"); await save.finished;
  assert.equal(env.store.load(0), null);
  assert.equal(window.location.hash, "#/processes/82");
});

for (const outcome of ["success", "loss"]) test(`SameCreation${outcome}: newer authored fields survive the late outcome`, async (t) => {
  for (const variant of ["name", "description", "note", "working", "stepSpec", "invalid"]) await t.test(variant, async () => {
    const env = setup(); let live = true;
    const old = await open(env, () => live); type(old, "process-name", "Same lifetime");
    const save = await begin(old); live = false;
    const newer = await open(env); edit(newer, variant);
    const before = env.store.load(0);
    settle(env, outcome); await save.finished;
    const after = env.store.load(0);
    assert.equal(after.creationId, before.creationId);
    if (outcome === "success") assert.deepEqual(after, before);
    else {
      assert.ok(after.outcomeUnknown);
      assert.deepEqual(after, { ...before, outcomeUnknown: after.outcomeUnknown });
      button(newer, "Save process…").click();
      assert.equal(button(newer, "Save process"), undefined);
      type(newer, "draft-note", "Further edit after the marker");
      assert.ok(env.store.load(0).outcomeUnknown);
      const restored = await open(env);
      assert.equal(button(restored, "Save process…").disabled, true);
      assert.equal(env.requests.length, 1);
    }
    assert.equal(env.flashes.length, 0);
    assert.equal(window.location.hash.startsWith("#/processes/new"), true);
  });
});

for (const outcome of ["success", "loss"]) test(`DifferentCreationLate${outcome}Ignored: explicit Discard/New separates even identical contents`, async (t) => {
  for (const identical of [false, true]) for (const staleLive of [false, true]) await t.test(`identical=${identical},oldLive=${staleLive}`, async () => {
    const env = setup(); let live = true;
    const a = await open(env, () => live); type(a, "process-name", "First content");
    const firstId = env.store.load(0).creationId;
    const save = await begin(a); live = staleLive;
    const toDiscard = await open(env); discard(toDiscard); assert.equal(env.store.load(0), null);
    const b = await open(env); type(b, "process-name", identical ? "First content" : "Different content"); await button(b, "Validate").click();
    const before = env.store.load(0);
    assert.notEqual(before.creationId, firstId);
    window.location.hash = "#/processes/new";
    settle(env, outcome); await save.finished;
    assert.deepEqual(env.store.load(0), before);
    assert.equal(env.flashes.length, 0); assert.equal(env.failures.length, 0);
    assert.equal(window.location.hash, "#/processes/new");
    const restored = await open(env);
    assert.equal(button(restored, "Save process…").disabled, false);
    assert.equal(env.requests.length, 1);
  });
});

test("DiscardedCreationAbsentNotResurrected: success and loss cannot recreate the retired slot or navigate", async (t) => {
  for (const outcome of ["success", "loss"]) await t.test(outcome, async () => {
    const env = setup(); const a = await open(env); type(a, "process-name", "Discarded pending");
    const save = await begin(a); const toDiscard = await open(env); discard(toDiscard);
    assert.equal(env.store.load(0), null); window.location.hash = "#/loops";
    settle(env, outcome); await save.finished;
    assert.equal(env.store.load(0), null); assert.equal(window.location.hash, "#/loops"); assert.equal(env.flashes.length, 0);
  });
});

test("DifferentCreationStalePersistDiscardIgnored: stale fields, Save gating and Discard cannot steal the fresh owner's marker or data", async () => {
  const env = setup(), a = await open(env); type(a, "process-name", "Old view");
  const toDiscard = await open(env); discard(toDiscard);
  const b = await open(env); type(b, "process-name", "Fresh view");
  const marked = env.store.load(0); marked.outcomeUnknown = { at: "2026-12-13T00:00:00Z" }; env.store.save(marked);
  type(a, "process-description", "A stale edit must not persist");
  assert.deepEqual(env.store.load(0), marked);
  button(a, "Save process…").click();
  assert.equal(button(a, "Save process"), undefined);
  assert.doesNotMatch(a.textContent, /Outcome unknown\./, "the fresh draft's marker is not adopted by the retired view");
  window.location.hash = "#/processes/new"; discard(a);
  assert.deepEqual(env.store.load(0), marked);
  assert.equal(window.location.hash, "#/processes/new"); assert.equal(env.requests.length, 0);
});

test("SameCreationSuccessNewerTextRetained: an active owning view reports only the submitted snapshot as saved", async () => {
  const env = setup(), view = await open(env); type(view, "process-name", "Submitted snapshot");
  const save = await begin(view);
  type(view, "process-description", "Newer active description");
  const before = env.store.load(0); window.location.hash = "#/processes/new";
  settle(env, "success"); await save.finished;
  assert.deepEqual(env.store.load(0), before);
  assert.match(view.textContent, /Saved the submitted snapshot as revision 82\. Your newer edits remain unsaved\./);
  assert.equal(window.location.hash, "#/processes/new"); assert.equal(env.flashes.length, 0);
});

test("DifferentCreationLateRefusalsIgnored: request/auth/publication errors do not become the replacement owner's state", async (t) => {
  for (const kind of ["unauthorized", "invalid_draft", "publication_failed"]) await t.test(kind, async () => {
    const env = setup(), a = await open(env); type(a, "process-name", "Retired request");
    const save = await begin(a); const toDiscard = await open(env); discard(toDiscard);
    const b = await open(env); type(b, "process-name", "Independent replacement");
    const before = env.store.load(0); window.location.hash = "#/processes/new";
    env.pending[0].reject(new ApiError(kind, kind === "unauthorized" ? 401 : 422, "synthetic", "synthetic refused old request"));
    await save.finished;
    assert.deepEqual(env.store.load(0), before); assert.equal(env.failures.length, 0); assert.equal(env.flashes.length, 0);
    assert.equal(window.location.hash, "#/processes/new");
  });
});
