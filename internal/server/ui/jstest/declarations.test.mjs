import test from "node:test";
import assert from "node:assert/strict";
import { readFileSync } from "node:fs";
import { fileURLToPath } from "node:url";
import { findAll, installFakeDom } from "./fakedom.mjs";

installFakeDom();
const { editorView } = await import("../static/js/editor.js");
const { createDraftStore } = await import("../static/js/draftstore.js");
const { hasWork } = await import("../static/js/draftstore.js");
const { createModeStore } = await import("../static/js/editmode.js");
const { declKey, interfaceChanged, parseDeclName, shiftDecl } = await import("../static/js/draftmodel.js");
const { declarationTypesOf, defaultDeclarationType } = await import("../static/js/rules.js");
const { gangolfRevision } = await import("./fixtures.mjs");

const catalogue = JSON.parse(readFileSync(fileURLToPath(new URL("./catalogue.json", import.meta.url)), "utf8"));
const text = (node) => node.textContent;
const byId = (root, id) => findAll(root, (n) => n.getAttribute("id") === id)[0];
const button = (root, label) => findAll(root, (n) => n.tag === "button" && text(n) === label)[0];
const labelled = (root, label) => findAll(root, (n) => n.tag === "button" && n.getAttribute("aria-label") === label)[0];
const later = () => new Promise((resolve) => setTimeout(resolve, 5));
const base = () => gangolfRevision().blueprint;

function memoryStorage() {
  const data = new Map();
  return { get length() { return data.size; }, key: (i) => [...data.keys()][i] ?? null, getItem: (k) => (data.has(k) ? data.get(k) : null), setItem: (k, v) => data.set(k, v), removeItem: (k) => data.delete(k) };
}

async function open(over = {}) {
  history.calls.length = 0;
  globalThis.window = { location: { hash: "#/start" } };
  document.activeElement = null;
  const revision = gangolfRevision();
  const loop = { id: 3, name: "Gangolf chat", description: "", current: { id: 12, name: "r2", hash: "sha256:0123456789abcdef0123" }, integrity: { status: "loadable" }, changedAt: "2026-12-03T10:00:00Z", history: [{ revision: 12, name: "r2", basedOn: 11, createdAt: "2026-12-02T10:00:00Z", current: true }] };
  const env = { validations: [], queued: [], store: createDraftStore(memoryStorage()) };
  const client = {
    catalogue: async () => over.catalogue || catalogue,
    loop: async () => loop,
    process: async () => revision,
    validate: async (blueprint) => {
      env.validations.push(blueprint);
      return { valid: true, lint: [], warnings: [] };
    },
    publish: async () => ({ revision: { id: 99 } }),
  };
  const context = { client, store: env.store, mode: createModeStore(null), fail: () => {}, schedule: (run) => { env.queued.push(run); return () => {}; }, download: () => {} };
  env.view = await editorView(context, { name: "edit", id: "3", select: "" });
  await later();
  return env;
}

const working = (env) => env.store.load(3).working;
const stored = (env) => env.store.load(3);
const typeInto = (view, id, value) => {
  const field = byId(view, id);
  field.value = value;
  field.listeners.get("input")();
  return field;
};
const choose = (view, id, value) => {
  const select = byId(view, id);
  select.value = value;
  select.listeners.get("change")();
};
const options = (view, id) => findAll(byId(view, id), (n) => n.tag === "option").map(text);
const reason = (view) => text(byId(view, "publish-reason"));

test("the types offered come from the catalogue, never from the editor", async () => {
  const env = await open();
  assert.deepEqual(options(env.view, "decl-inputs-0-type"), catalogue.declarationTypes);
  const own = await open({ catalogue: { ...catalogue, declarationTypes: ["string", "blob"] } });
  assert.deepEqual(options(own.view, "decl-outputs-0-type"), ["string", "blob"]);
  assert.equal(defaultDeclarationType(["blob", "string"]), "string");
  assert.equal(defaultDeclarationType(["blob", "text"]), "blob");
});

test("the inputs and outputs of the loop are rows of name and type, and opening writes nothing", async () => {
  const env = await open();
  assert.equal(byId(env.view, "decl-inputs-0-name").value, "message");
  assert.equal(byId(env.view, "decl-inputs-0-type").value, "string");
  assert.equal(byId(env.view, "decl-inputs-1-name").value, "persona");
  assert.equal(byId(env.view, "decl-inputs-1-type").value, "nodeRef");
  assert.equal(byId(env.view, "decl-inputs-1-nodetype").value, base().inputs.persona.nodeType);
  assert.equal(byId(env.view, "decl-outputs-0-name").value, "reply");
  assert.equal(byId(env.view, "decl-inputs-0-nodetype"), undefined, "a plain type has no node type");
  assert.equal(byId(env.view, "decl-outputs-0-nodetype"), undefined);
  assert.equal(env.store.load(3), null, "no draft was stored");
  assert.equal(env.validations.length, 1, "only the opening validation ran");
});

test("without the catalogue's types the section says so and offers no control", async () => {
  const { declarationTypes, ...served } = catalogue;
  assert.equal(declarationTypesOf(served), null);
  const env = await open({ catalogue: served });
  assert.match(text(env.view), /cannot be edited here/);
  assert.equal(byId(env.view, "decl-inputs-0-name"), undefined);
  assert.equal(byId(env.view, "decl-inputs-add"), undefined);
});

test("a type change keeps the node type only for a node reference, and the node type is written as typed", async () => {
  const env = await open();
  choose(env.view, "decl-inputs-0-type", "nodeRef");
  assert.ok(byId(env.view, "decl-inputs-0-nodetype"), "the node type appears for a node reference");
  assert.deepEqual(working(env).inputs.message, { type: "nodeRef" }, "nothing is invented for the node type");
  assert.equal(document.activeElement, byId(env.view, "decl-inputs-0-type"));
  typeInto(env.view, "decl-inputs-0-nodetype", "persona");
  assert.deepEqual(working(env).inputs.message, { type: "nodeRef", nodeType: "persona" });
  choose(env.view, "decl-inputs-0-type", "integer");
  assert.deepEqual(working(env).inputs.message, { type: "integer" }, "the node type goes with the node reference");
  assert.equal(byId(env.view, "decl-inputs-0-nodetype"), undefined);
  assert.deepEqual(working(env).inputs.persona, base().inputs.persona, "the other input is untouched");
  assert.equal(env.queued.length >= 1, true, "a validation was queued");
});

test("a new input is named first, starts as a string, and its empty name holds publishing", async () => {
  const env = await open();
  button(env.view, "New input").click();
  const name = byId(env.view, "decl-inputs-2-name");
  assert.ok(name, "the new row opened");
  assert.equal(document.activeElement, name);
  assert.equal(byId(env.view, "decl-inputs-2-type"), undefined, "no type before the name");
  assert.equal(stored(env).working.inputs.topic, undefined);
  assert.deepEqual(Object.keys(stored(env).working.inputs), ["message", "persona"], "nothing was written for the empty row");
  assert.match(reason(env.view), /Fill in or remove the empty fields first/);
  assert.equal(button(env.view, "New input").disabled, true, "one new row at a time");
  typeInto(env.view, "decl-inputs-2-name", "topic");
  assert.deepEqual(working(env).inputs.topic, { type: "string" });
  assert.deepEqual(Object.keys(working(env).inputs), ["message", "persona", "topic"]);
  assert.ok(byId(env.view, "decl-inputs-2-type"), "the type can be chosen now");
  assert.equal(byId(env.view, "decl-inputs-2-type").value, "string");
  assert.equal(document.activeElement, byId(env.view, "decl-inputs-2-name"));
  assert.doesNotMatch(reason(env.view), /Fill in|invalid/);
  assert.match(text(env.view), /process interface changed/);
});

test("a name that breaks the pattern or repeats another is explained in words and stays pending", async () => {
  const env = await open();
  button(env.view, "New output").click();
  typeInto(env.view, "decl-outputs-1-name", "bad name");
  assert.match(text(byId(env.view, "decl-outputs-1-name-error")), /starts with a letter or an underscore/);
  assert.equal(byId(env.view, "decl-outputs-1-name-error").hidden, false);
  assert.equal(stored(env).invalid[declKey("outputs", 1)], "bad name");
  assert.deepEqual(Object.keys(stored(env).working.outputs), ["reply"], "the draft holds no half-valid name");
  assert.match(reason(env.view), /Fix the fields marked invalid first/);
  assert.match(reason(env.view), /Output 2, name/);
  typeInto(env.view, "decl-outputs-1-name", "reply");
  assert.match(text(byId(env.view, "decl-outputs-1-name-error")), /Another output is already called reply/);
  assert.deepEqual(Object.keys(stored(env).working.outputs), ["reply"]);
  typeInto(env.view, "decl-outputs-1-name", "summary");
  assert.equal(byId(env.view, "decl-outputs-1-name-error").hidden, true);
  assert.deepEqual(Object.keys(working(env).outputs), ["reply", "summary"]);
  assert.equal(stored(env).invalid[declKey("outputs", 1)], undefined);
});

test("renaming keeps the declaration and its place, and a bad name leaves the old one in the draft", async () => {
  const env = await open();
  typeInto(env.view, "decl-inputs-0-name", "question");
  assert.deepEqual(Object.keys(working(env).inputs), ["question", "persona"]);
  assert.deepEqual(working(env).inputs.question, base().inputs.message);
  typeInto(env.view, "decl-inputs-0-name", "persona");
  assert.deepEqual(Object.keys(stored(env).working.inputs), ["question", "persona"], "the clash is not written");
  assert.match(text(byId(env.view, "decl-inputs-0-name-error")), /Another input is already called persona/);
  typeInto(env.view, "decl-inputs-0-name", "");
  assert.equal(byId(env.view, "decl-inputs-0-name-error").hidden, true, "an empty name gets the hint, not an error");
  assert.equal(byId(env.view, "decl-inputs-0-name-hint").hidden, false);
  assert.match(reason(env.view), /Fill in or remove the empty fields first/);
  typeInto(env.view, "decl-inputs-0-name", "message");
  assert.deepEqual(working(env).inputs, base().inputs, "typing the old name back is no change");
  assert.equal(findAll(env.view, (n) => n.tag === "li" && /interface changed/.test(text(n))).length, 0);
});

test("a removed declaration can be restored, and a name taken again cannot", async () => {
  const env = await open();
  labelled(env.view, "Remove input message").click();
  assert.deepEqual(Object.keys(working(env).inputs), ["persona"]);
  assert.match(text(env.view), /The input message was removed/);
  assert.equal(document.activeElement, byId(env.view, "decl-inputs-restore-message"));
  button(env.view, "New input").click();
  typeInto(env.view, "decl-inputs-1-name", "message");
  assert.equal(button(env.view, "Restore message").disabled, true, "scenario: the name is in use again");
  assert.match(text(env.view), /Another input is called message now/);
  labelled(env.view, "Remove input message").click();
  button(env.view, "Restore message").click();
  assert.deepEqual(working(env).inputs.message, { type: "string" }, "scenario: the restore left the new row alone");
  assert.equal(findAll(env.view, (n) => n.tag === "button" && text(n) === "Restore message").length, 0);
});

test("restoring a declaration brings back its whole value", async () => {
  const env = await open();
  labelled(env.view, "Remove input persona").click();
  assert.equal(working(env).inputs.persona, undefined);
  button(env.view, "Restore persona").click();
  assert.deepEqual(working(env).inputs.persona, base().inputs.persona);
  assert.deepEqual(Object.keys(working(env).inputs).sort(), ["message", "persona"]);
  assert.equal(document.activeElement, byId(env.view, "decl-inputs-1-name"));
});

test("removing a row drops its own pending text and moves the later rows' pending texts up", async () => {
  const env = await open();
  typeInto(env.view, "decl-inputs-0-name", "bad name");
  typeInto(env.view, "decl-inputs-1-name", "other bad");
  assert.deepEqual(Object.keys(stored(env).invalid).sort(), [declKey("inputs", 0), declKey("inputs", 1)]);
  labelled(env.view, "Remove input message").click();
  assert.deepEqual(stored(env).invalid, { [declKey("inputs", 0)]: "other bad" });
  assert.equal(byId(env.view, "decl-inputs-0-name").value, "other bad");
  assert.deepEqual(Object.keys(working(env).inputs), ["persona"]);
  assert.deepEqual(shiftDecl({ "decl:inputs:2": "c", "decl:outputs:2": "d", "nodefield:x:y": "e" }, "inputs", 1), { "decl:inputs:1": "c", "decl:outputs:2": "d", "nodefield:x:y": "e" });
});

test("removing the new unnamed row cancels it and writes nothing", async () => {
  const env = await open();
  button(env.view, "New input").click();
  labelled(env.view, "Remove the new input").click();
  assert.equal(byId(env.view, "decl-inputs-2-name"), undefined);
  assert.equal(hasWork(stored(env)), false, "the draft holds no work");
  assert.equal(button(env.view, "New input").disabled, false);
  assert.equal(document.activeElement, byId(env.view, "decl-inputs-add"));
});

test("the publish confirmation names the interface change exactly when an input or output differs from the base", async () => {
  const env = await open();
  typeInto(env.view, "max-visits", "5");
  await env.queued.pop()();
  await later();
  button(env.view, "Publish…").click();
  assert.ok(button(env.view, "Publish revision"), "scenario: the confirmation is open");
  assert.doesNotMatch(text(env.view), /process interface changed/, "a change elsewhere is no interface change");
  button(env.view, "Cancel").click();
  choose(env.view, "decl-outputs-0-type", "object");
  await env.queued.pop()();
  await later();
  button(env.view, "Publish…").click();
  assert.ok(button(env.view, "Publish revision"));
  assert.match(text(findAll(env.view, (n) => n.classes.has("confirm-publish"))[0]), /The process interface changed: its inputs or outputs differ/);
  assert.match(text(env.view), /field outputs changed/);
});

test("the interface test and the name parser are exact", () => {
  assert.equal(interfaceChanged([{ kind: "field", key: "inputs" }]), true);
  assert.equal(interfaceChanged([{ kind: "field", key: "outputs" }]), true);
  assert.equal(interfaceChanged([{ kind: "field", key: "maxVisits" }, { kind: "node", key: "inputs" }]), false);
  assert.equal(parseDeclName("", [], "input").empty, true);
  assert.equal(parseDeclName("a-b_1", ["x"], "input").ok, true);
  assert.equal(parseDeclName("1a", [], "input").ok, false);
  assert.match(parseDeclName("x", ["x"], "output").error, /Another output is already called x/);
});
