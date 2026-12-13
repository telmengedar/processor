import test from "node:test";
import assert from "node:assert/strict";
import { readFileSync } from "node:fs";
import { fileURLToPath } from "node:url";
import { ApiError } from "../static/js/api.js";
import { findAll, installFakeDom } from "./fakedom.mjs";

installFakeDom();
const { editorView } = await import("../static/js/editor.js");
const { createDraftStore } = await import("../static/js/draftstore.js");
const { hasWork } = await import("../static/js/draftstore.js");
const { createModeStore } = await import("../static/js/editmode.js");
const { declKey, declNodeKey, interfaceChanged, parseDeclName, shiftDecl, unshiftDecl } = await import("../static/js/draftmodel.js");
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
  const loop = (current) => ({ id: 3, name: "Gangolf chat", description: "", current: { id: current, name: "r2", hash: "sha256:0123456789abcdef0123" }, integrity: { status: "loadable" }, changedAt: "2026-12-03T10:00:00Z", history: [{ revision: current, name: "r2", basedOn: 11, createdAt: "2026-12-02T10:00:00Z", current: true }] });
  const env = { validations: [], queued: [], publishes: 0, store: createDraftStore(memoryStorage()) };
  const client = {
    catalogue: async () => over.catalogue || catalogue,
    loop: async () => (over.loop ? over.loop(env) : loop(12)),
    process: async (id) => (over.process ? over.process(id) : revision),
    validate: async (blueprint) => {
      env.validations.push(blueprint);
      return { valid: true, lint: [], warnings: [] };
    },
    publish: async () => {
      env.publishes += 1;
      if (over.publish) return over.publish();
      return { revision: { id: 99 } };
    },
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
  assert.match(summaryText(env.view), /a row needs attention/);
  typeInto(env.view, "decl-inputs-0-nodetype", "persona");
  assert.doesNotMatch(summaryText(env.view), /needs attention/, "the summary follows the typing without a redraw");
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
  button(env.view, "Save revision…").click();
  assert.ok(button(env.view, "Publish revision"), "scenario: the confirmation is open");
  assert.doesNotMatch(text(env.view), /process interface changed/, "a change elsewhere is no interface change");
  button(env.view, "Cancel").click();
  choose(env.view, "decl-outputs-0-type", "object");
  await env.queued.pop()();
  await later();
  button(env.view, "Save revision…").click();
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

const panelOf = (view) => findAll(view, (n) => n.tag === "details" && n.classes.has("declarations"))[0];
const isOpen = (view) => panelOf(view).getAttribute("open") !== null;
const summaryText = (view) => text(byId(view, "decl-summary"));

test("the panel is a one-line summary with the counts and opens on its own while a row needs attention", async () => {
  const env = await open();
  assert.equal(summaryText(env.view), "Inputs and outputs: 2 inputs, 1 output");
  assert.equal(isOpen(env.view), false, "collapsed by default");
  byId(env.view, "decl-summary").click();
  button(env.view, "New output").click();
  assert.equal(isOpen(env.view), true, "the user's choice to open survives a redraw");
  assert.equal(summaryText(env.view), "Inputs and outputs: 2 inputs, 1 output (a row needs attention)");
  typeInto(env.view, "decl-outputs-1-name", "summary");
  assert.equal(summaryText(env.view), "Inputs and outputs: 2 inputs, 2 outputs");
  panelOf(env.view).open = true;
  byId(env.view, "decl-summary").click();
  labelled(env.view, "Remove output summary").click();
  assert.equal(isOpen(env.view), false, "closing is remembered too");
  assert.equal(summaryText(env.view), "Inputs and outputs: 2 inputs, 1 output");
  const fresh = await open();
  button(fresh.view, "New input").click();
  assert.equal(isOpen(fresh.view), true, "an unnamed row forces the panel open although the user never opened it");
  labelled(fresh.view, "Remove the new input").click();
  assert.equal(isOpen(fresh.view), false);
});

test("the hold link of a declaration opens the collapsed panel and focuses the field", async () => {
  const env = await open();
  button(env.view, "New input").click();
  typeInto(env.view, "decl-inputs-2-name", "bad name");
  panelOf(env.view).open = true;
  byId(env.view, "decl-summary").click();
  button(env.view, "Input 3, name").click();
  assert.equal(isOpen(env.view), true);
  assert.equal(document.activeElement, byId(env.view, "decl-inputs-2-name"));
});

test("a node reference marks its node type required and an empty node type holds publishing like an empty name", async () => {
  const env = await open();
  choose(env.view, "decl-inputs-0-type", "nodeRef");
  assert.match(text(findAll(env.view, (n) => n.tag === "label" && n.getAttribute("for") === "decl-inputs-0-nodetype")[0]), /Node type \(required\)/);
  assert.equal(byId(env.view, "decl-inputs-0-nodetype").getAttribute("aria-required"), "true");
  assert.match(text(byId(env.view, "decl-inputs-0-nodetype-explain")), /^Required\./);
  assert.equal(stored(env).invalid[declNodeKey("inputs", 0)], "");
  assert.equal(isOpen(env.view), true);
  assert.match(reason(env.view), /Fill in or remove the empty fields first/);
  button(env.view, "Input 1, node type").click();
  assert.equal(document.activeElement, byId(env.view, "decl-inputs-0-nodetype"));
  assert.match(summaryText(env.view), /a row needs attention/);
  typeInto(env.view, "decl-inputs-0-nodetype", "persona");
  assert.doesNotMatch(summaryText(env.view), /needs attention/, "the summary follows the typing without a redraw");
  assert.deepEqual(working(env).inputs.message, { type: "nodeRef", nodeType: "persona" });
  assert.equal(stored(env).invalid[declNodeKey("inputs", 0)], undefined);
  assert.doesNotMatch(reason(env.view), /Fill in|invalid/);
  typeInto(env.view, "decl-inputs-0-nodetype", "  ");
  assert.equal(Object.hasOwn(working(env).inputs.message, "nodeType"), false, "a cleared node type is no empty string in the draft");
  assert.match(reason(env.view), /Fill in or remove the empty fields first/);
  assert.match(reason(env.view), /Input 1, node type/);
  choose(env.view, "decl-inputs-0-type", "string");
  assert.deepEqual(stored(env).invalid, {}, "a type that takes no node type leaves nothing pending");
  assert.deepEqual(working(env).inputs.message, { type: "string" });
});

test("pending node types follow their rows when a row is removed or restored", async () => {
  const env = await open();
  choose(env.view, "decl-inputs-0-type", "nodeRef");
  choose(env.view, "decl-inputs-1-type", "string");
  choose(env.view, "decl-inputs-1-type", "nodeRef");
  assert.deepEqual(Object.keys(stored(env).invalid).sort(), [declNodeKey("inputs", 0), declNodeKey("inputs", 1)]);
  labelled(env.view, "Remove input message").click();
  assert.deepEqual(Object.keys(stored(env).invalid), [declNodeKey("inputs", 0)], "the removed row's text went and the later one moved up");
  assert.equal(byId(env.view, "decl-inputs-0-name").value, "persona");
  button(env.view, "Restore message").click();
  assert.deepEqual(Object.keys(stored(env).invalid).sort(), [declNodeKey("inputs", 0), declNodeKey("inputs", 1)], "the restore moved it down again, and the restored node reference holds as well");
  assert.deepEqual(unshiftDecl({ "decl:inputs:1": "a", "declnode:inputs:0": "b", "decl:outputs:1": "c" }, "inputs", 1), { "decl:inputs:2": "a", "declnode:inputs:0": "b", "decl:outputs:1": "c" });
});

test("each control of a row carries the row's name in its accessible name", async () => {
  const env = await open();
  assert.equal(byId(env.view, "decl-inputs-0-name").getAttribute("aria-label"), "Input name, row 1");
  assert.equal(byId(env.view, "decl-inputs-1-name").getAttribute("aria-label"), "Input name, row 2");
  assert.equal(byId(env.view, "decl-inputs-0-type").getAttribute("aria-label"), "Type of input message");
  assert.equal(byId(env.view, "decl-inputs-1-nodetype").getAttribute("aria-label"), "Node type of input persona, required");
  assert.equal(byId(env.view, "decl-outputs-0-type").getAttribute("aria-label"), "Type of output reply");
  button(env.view, "New output").click();
  assert.equal(byId(env.view, "decl-outputs-1-name").getAttribute("aria-label"), "Output name, new row");
});

test("a pending name that a later change makes valid is committed, so no hold outlives its cause", async () => {
  const env = await open();
  typeInto(env.view, "decl-inputs-0-name", "persona");
  assert.equal(stored(env).invalid[declKey("inputs", 0)], "persona", "scenario: the duplicate is pending");
  typeInto(env.view, "decl-inputs-1-name", "p2");
  assert.deepEqual(Object.keys(working(env).inputs), ["persona", "p2"], "the held name was written once nothing blocked it");
  assert.deepEqual(working(env).inputs.persona, base().inputs.message);
  assert.deepEqual(stored(env).invalid, {});
  assert.equal(byId(env.view, "decl-inputs-0-name").value, "persona");
  assert.doesNotMatch(reason(env.view), /Fix the fields marked invalid/);
});

test("removing the row that blocked a name commits the held name, and a held new row becomes a real one", async () => {
  const env = await open();
  typeInto(env.view, "decl-inputs-0-name", "persona");
  labelled(env.view, "Remove input persona").click();
  assert.deepEqual(Object.keys(working(env).inputs), ["persona"]);
  assert.deepEqual(working(env).inputs.persona, base().inputs.message, "the renamed row kept its declaration");
  assert.deepEqual(stored(env).invalid, {});
  const other = await open();
  button(other.view, "New input").click();
  typeInto(other.view, "decl-inputs-2-name", "message");
  assert.match(text(byId(other.view, "decl-inputs-2-name-error")), /Another input is already called message/);
  labelled(other.view, "Remove input message").click();
  assert.deepEqual(Object.keys(working(other).inputs), ["persona", "message"]);
  assert.deepEqual(working(other).inputs.message, { type: "string" });
  assert.deepEqual(stored(other).invalid, {});
  assert.ok(byId(other.view, "decl-inputs-1-type"), "the new row has its type select now");
});

test("a pending name that stays blocked shows its reason on the field after a redraw", async () => {
  const env = await open();
  button(env.view, "New output").click();
  typeInto(env.view, "decl-outputs-1-name", "bad name");
  button(env.view, "New input").click();
  assert.equal(byId(env.view, "decl-outputs-1-name").value, "bad name", "the text survived the redraw");
  assert.match(text(byId(env.view, "decl-outputs-1-name-error")), /starts with a letter or an underscore/);
  assert.equal(byId(env.view, "decl-outputs-1-name-error").hidden, false);
  assert.equal(byId(env.view, "decl-outputs-1-name-hint").hidden, true);
  typeInto(env.view, "decl-outputs-1-name", "");
  button(env.view, "New input").click();
  assert.equal(byId(env.view, "decl-outputs-1-name-hint").hidden, false, "an empty pending name shows its hint after a redraw");
  assert.equal(byId(env.view, "decl-outputs-1-name-error").hidden, true);
  assert.match(text(byId(env.view, "decl-outputs-1-name-hint")), /Empty\. Type a name for the output/);
});

test("a restored declaration takes its old place, also with a new row open", async () => {
  const env = await open();
  labelled(env.view, "Remove input message").click();
  button(env.view, "Restore message").click();
  assert.deepEqual(Object.keys(working(env).inputs), ["message", "persona"]);
  assert.equal(document.activeElement, byId(env.view, "decl-inputs-0-name"));
  labelled(env.view, "Remove input message").click();
  button(env.view, "New input").click();
  typeInto(env.view, "decl-inputs-1-name", "bad name");
  button(env.view, "Restore message").click();
  assert.deepEqual(Object.keys(working(env).inputs), ["message", "persona"], "the restore is not blocked and lands at its place");
  assert.equal(stored(env).invalid[declKey("inputs", 2)], "bad name", "the unnamed row moved down with it");
  assert.equal(byId(env.view, "decl-inputs-2-name").value, "bad name");
  assert.equal(byId(env.view, "decl-inputs-0-name").value, "message");
});

test("cancelling the only pending row queues a validation again, and cancelling one of two does not", async () => {
  const env = await open();
  button(env.view, "New input").click();
  const before = env.queued.length;
  labelled(env.view, "Remove the new input").click();
  assert.equal(env.queued.length, before + 1, "the draft can be validated again");
  typeInto(env.view, "decl-inputs-0-name", "bad name");
  button(env.view, "New output").click();
  const held = env.queued.length;
  labelled(env.view, "Remove the new output").click();
  assert.equal(env.queued.length, held, "another field still holds text that is not valid");
});

test("an empty list of types counts as no types, and a cleared node type leaves no key behind", async () => {
  assert.equal(declarationTypesOf({ declarationTypes: [] }), null);
  assert.equal(declarationTypesOf({}), null);
  assert.deepEqual(declarationTypesOf({ declarationTypes: ["string"] }), ["string"]);
  const env = await open();
  typeInto(env.view, "decl-inputs-1-nodetype", "");
  assert.equal(Object.hasOwn(working(env).inputs.persona, "nodeType"), false);
  assert.deepEqual(working(env).inputs.persona, { type: "nodeRef" });
});

async function clash() {
  const theirs = gangolfRevision();
  theirs.blueprint.inputs.extra = { type: "string" };
  theirs.process = { id: 14, name: "r3", hash: "sha256:new" };
  const moved = { id: 3, name: "Gangolf chat", description: "", current: { id: 14, name: "r3", hash: "sha256:new" }, integrity: { status: "loadable" }, changedAt: "2026-12-04T10:00:00Z", history: [{ revision: 12, name: "r2", basedOn: 11, createdAt: "2026-12-02T10:00:00Z", current: false }, { revision: 14, name: "r3", basedOn: 12, createdAt: "2026-12-04T10:00:00Z", current: true }] };
  const env = await open({ publish: async () => { throw new ApiError("conflict", 409, "revision_conflict", "moved", { current: 14 }); }, loop: (state) => (state.publishes > 0 ? moved : { id: 3, name: "Gangolf chat", description: "", current: { id: 12, name: "r2", hash: "sha256:0123456789abcdef0123" }, integrity: { status: "loadable" }, changedAt: "2026-12-03T10:00:00Z", history: [{ revision: 12, name: "r2", basedOn: 11, createdAt: "2026-12-02T10:00:00Z", current: true }] }), process: (id) => (id === 14 ? theirs : gangolfRevision()) });
  return env;
}

async function publishNow(env) {
  await env.queued.pop()();
  await later();
  button(env.view, "Save revision…").click();
  button(env.view, "Publish revision").click();
  await later();
  await later();
}

test("after a reapply with a clash on the inputs, a removed and restored declaration reads as unchanged", async () => {
  const env = await clash();
  labelled(env.view, "Remove input message").click();
  button(env.view, "Restore message").click();
  typeInto(env.view, "decl-inputs-1-nodetype", "other");
  await publishNow(env);
  const rows = findAll(env.view, (n) => n.classes.has("diff-line"));
  assert.ok(rows.length > 0, "scenario: a clash with a comparison is open");
  const changed = rows.filter((row) => !row.classes.has("same")).map(text);
  assert.equal(changed.some((line) => line.includes("other")), true, "scenario: the real edit is listed");
  assert.equal(changed.some((line) => line.includes("extra")), true, "scenario: their change is listed");
  assert.equal(changed.some((line) => line.includes("message")), false, "the restored declaration is not a moved block");
});

test("a reapply forgets the removed declarations, and Edit your value on an inputs clash opens the panel and focuses it", async () => {
  const env = await clash();
  labelled(env.view, "Remove input message").click();
  assert.ok(button(env.view, "Restore message"), "scenario: the restore is offered");
  typeInto(env.view, "decl-inputs-0-name", "question");
  await publishNow(env);
  assert.equal(button(env.view, "Restore message"), undefined, "the restore of the old revision is gone");
  panelOf(env.view).open = false;
  globalThis.scrolled.length = 0;
  button(env.view, "Edit your value").click();
  assert.equal(isOpen(env.view), true);
  assert.equal(document.activeElement, byId(env.view, "decl-inputs-title"));
  assert.deepEqual(globalThis.scrolled.filter(([node]) => node === byId(env.view, "decl-inputs-title")).at(-1), [byId(env.view, "decl-inputs-title"), { block: "center" }]);
});

test("a node reference with an empty node type holds publishing however its row got there", async () => {
  const env = await open();
  choose(env.view, "decl-inputs-0-type", "nodeRef");
  assert.equal(stored(env).invalid[declNodeKey("inputs", 0)], "");
  labelled(env.view, "Remove input message").click();
  assert.deepEqual(stored(env).invalid, {}, "scenario: the removal dropped the row's hold");
  button(env.view, "Restore message").click();
  assert.deepEqual(working(env).inputs.message, { type: "nodeRef" }, "scenario: the restored row is a node reference without a node type");
  assert.equal(stored(env).invalid[declNodeKey("inputs", 0)], "", "the hold is back");
  assert.match(reason(env.view), /Fill in or remove the empty fields first/);
  assert.match(reason(env.view), /Input 1, node type/);
  assert.equal(isOpen(env.view), true);
  button(env.view, "Input 1, node type").click();
  assert.equal(document.activeElement, byId(env.view, "decl-inputs-0-nodetype"));
});

test("a chain of held names settles completely, however many commits it takes", async () => {
  const env = await open();
  button(env.view, "New input").click();
  typeInto(env.view, "decl-inputs-2-name", "topic");
  typeInto(env.view, "decl-inputs-0-name", "persona");
  typeInto(env.view, "decl-inputs-1-name", "topic");
  assert.deepEqual(Object.keys(stored(env).invalid).sort(), [declKey("inputs", 0), declKey("inputs", 1)], "scenario: two names wait on the names of other rows");
  typeInto(env.view, "decl-inputs-2-name", "t2");
  assert.deepEqual(Object.keys(working(env).inputs), ["persona", "topic", "t2"], "the second commit freed the name the first one waited for");
  assert.deepEqual(stored(env).invalid, {});
  assert.doesNotMatch(reason(env.view), /Fix the fields marked invalid/);
});

test("the hold link keeps the panel open for the rest of the visit", async () => {
  const env = await open();
  button(env.view, "New input").click();
  typeInto(env.view, "decl-inputs-2-name", "bad name");
  button(env.view, "Input 3, name").click();
  typeInto(env.view, "decl-inputs-2-name", "topic");
  assert.deepEqual(stored(env).invalid, {}, "scenario: nothing needs attention any more");
  choose(env.view, "decl-inputs-2-type", "integer");
  assert.equal(isOpen(env.view), true, "the panel the link opened stays open after a redraw");
});

const stepButton = (view, symbol) => findAll(view, (n) => n.tag === "button" && n.getAttribute("data-symbol") === symbol)[0];
const lastScrollOf = (target) => globalThis.scrolled.filter(([node]) => node === target).at(-1);

test("selecting a step folds an open panel back to its summary, so the heading is on screen", async () => {
  const env = await open();
  byId(env.view, "decl-summary").click();
  button(env.view, "New input").click();
  typeInto(env.view, "decl-inputs-2-name", "topic");
  assert.equal(isOpen(env.view), true, "scenario: the panel is open and no row needs attention");
  stepButton(env.view, "compose_response").click();
  assert.equal(isOpen(env.view), false, "the panel folded");
  assert.equal(summaryText(env.view), "Inputs and outputs: 3 inputs, 1 output");
  assert.ok(findAll(env.view, (n) => n.tag === "h2" && text(n) === "compose_response")[0], "the step's details are shown");
});

test("selecting a step while a row needs attention keeps the panel open and brings the heading to the middle of the view", async () => {
  const env = await open();
  button(env.view, "New input").click();
  typeInto(env.view, "decl-inputs-2-name", "bad name");
  globalThis.scrolled.length = 0;
  stepButton(env.view, "compose_response").click();
  assert.equal(isOpen(env.view), true, "scenario: the row still needs attention");
  const heading = findAll(env.view, (n) => n.tag === "h2" && text(n) === "compose_response")[0];
  assert.deepEqual(lastScrollOf(heading), [heading, { block: "center" }]);
});

test("every hold link brings its field to the middle of the view, clear of the sticky bar", async () => {
  const env = await open();
  button(env.view, "New input").click();
  typeInto(env.view, "decl-inputs-2-name", "bad name");
  typeInto(env.view, "max-visits", "0");
  globalThis.scrolled.length = 0;
  button(env.view, "Input 3, name").click();
  const name = byId(env.view, "decl-inputs-2-name");
  assert.equal(document.activeElement, name);
  assert.deepEqual(lastScrollOf(name), [name, { block: "center" }]);
  button(env.view, "Max visits").click();
  const max = byId(env.view, "max-visits");
  assert.equal(document.activeElement, max);
  assert.deepEqual(lastScrollOf(max), [max, { block: "center" }]);
});

test("a declaration restore refused for a name that is taken leaves focus on the row that holds it and says why", async () => {
  const env = await open();
  labelled(env.view, "Remove input message").click();
  typeInto(env.view, "decl-inputs-0-name", "message");
  assert.deepEqual(Object.keys(working(env).inputs), ["message"]);
  button(env.view, "Restore message").click();
  assert.deepEqual(Object.keys(working(env).inputs), ["message"], "nothing was doubled or lost");
  assert.equal(button(env.view, "Restore message").disabled, true);
  assert.match(text(env.view), /Another input is called message now/);
  assert.equal(document.activeElement, byId(env.view, "decl-inputs-0-name"));
});
