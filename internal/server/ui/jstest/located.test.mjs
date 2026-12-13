import test from "node:test";
import assert from "node:assert/strict";
import { readFileSync } from "node:fs";
import { fileURLToPath } from "node:url";
import { ApiError } from "../static/js/api.js";
import { findAll, installFakeDom } from "./fakedom.mjs";

installFakeDom();
const { editorView } = await import("../static/js/editor.js");
const { createDraftStore } = await import("../static/js/draftstore.js");
const { createModeStore } = await import("../static/js/editmode.js");
const { mapFindings, locationText } = await import("../static/js/findings.js");
const { gangolfRevision } = await import("./fixtures.mjs");

const served = JSON.parse(readFileSync(fileURLToPath(new URL("./catalogue.json", import.meta.url)), "utf8"));
const legacy = Object.fromEntries(["stepKinds", "builtinTools", "declarationTypes", "limits", "defaults"].map((key) => [key, served[key]]));
const text = (node) => node.textContent;
const byId = (root, id) => findAll(root, (n) => n.getAttribute("id") === id)[0];
const later = () => new Promise((resolve) => setTimeout(resolve, 5));
const panelOf = (view) => findAll(view, (n) => n.classes.has("edit-panel"))[0];
const refusalItems = (view) => findAll(panelOf(view), (n) => n.classes.has("refusal") && n.tag === "li");
const refusedAreas = (view) => findAll(panelOf(view), (n) => n.classes.has("refused"));
const banner = (view) => findAll(view, (n) => n.classes.has("loader-banner"))[0];
const link = (root, label) => findAll(root, (n) => n.tag === "button" && text(n) === label)[0];
const ERROR = { code: "invalid_definition", message: "invalid memory target" };
const refusing = (location, error = ERROR) => ({ valid: false, lint: [], warnings: [], error, location });

function memoryTool(memory = { root: { nodeRef: "assessment_template" }, anchor: { nodeRef: "response_template" }, type: "note" }, change = () => {}) {
  const revision = gangolfRevision();
  const body = revision.blueprint.nodes.find((n) => n.symbol === "read").body;
  body.builtin = "memorize";
  if (memory !== undefined) body.memory = memory;
  change(body);
  return revision;
}
const attr = (node, name) => node.getAttribute(name);
const controlIn = (area, tag) => findAll(area, (n) => n.tag === tag)[0];

function memoryStorage() {
  const data = new Map();
  return { get length() { return data.size; }, key: (i) => [...data.keys()][i] ?? null, getItem: (k) => (data.has(k) ? data.get(k) : null), setItem: (k, v) => data.set(k, v), removeItem: (k) => data.delete(k) };
}

async function open(answers, select, over = {}) {
  history.calls.length = 0;
  globalThis.window = { location: { hash: "#/start" } };
  document.activeElement = null;
  const revision = over.revision || memoryTool();
  const asked = [];
  const client = {
    async catalogue() { return over.catalogue || served; },
    async loop() { return { id: 3, name: "Gangolf chat", description: "", current: { id: 12, name: "r2", hash: "sha256:0123456789abcdef0123" }, integrity: { status: "loadable" }, changedAt: "2026-12-03T10:00:00Z", history: [{ revision: 12, name: "r2", createdAt: "2026-12-02T10:00:00Z", current: true }] }; },
    async process() { return revision; },
    async validate(blueprint) { asked.push(blueprint); return typeof answers === "function" ? answers(blueprint) : answers; },
    async publish() { if (over.publish) return over.publish(); return { revision: { id: 99 } }; },
  };
  const queued = [];
  const store = createDraftStore(memoryStorage());
  const context = { client, store, mode: createModeStore(null), fail: () => {}, schedule: (run) => { queued.push(run); return () => {}; }, download: () => {} };
  const view = await editorView(context, { name: "edit", id: "3", select });
  await later();
  return { view, queued, asked, store };
}

test("a located refusal appears in the Findings list of its node with the server's code and message and a sentence made of the location's fields, and the field is marked", async () => {
  const env = await open(refusing({ symbol: "read", field: "memory" }), "read", { catalogue: legacy });
  const items = refusalItems(env.view);
  assert.equal(items.length, 1);
  assert.match(text(items[0]), /invalid_definition: invalid memory target/);
  assert.match(text(items[0]), /The server refused member read at its field "memory"\./);
  assert.doesNotMatch(text(panelOf(env.view)), /No findings for this node|The validator rejected the draft/);
  const marked = refusedAreas(env.view);
  assert.equal(marked.length, 1, "exactly one field is marked");
  assert.match(text(marked[0]), /Memory target/);
  assert.match(text(marked[0]), /The server refused this field \(invalid_definition\): invalid memory target/, "the field's own line carries the server's message");
  assert.equal(marked[0].classes.has("shaped"), false, "scenario: the plain JSON area");
  const area = controlIn(marked[0], "textarea");
  assert.equal(attr(area, "aria-invalid"), "true");
  assert.ok(attr(area, "aria-describedby").split(" ").includes(attr(findAll(marked[0], (n) => n.classes.has("refusal-note"))[0], "id")), "the control is described by the refusal line");
  const unmarked = findAll(panelOf(env.view), (n) => n.classes.has("field-area") && !n.classes.has("refused"));
  assert.ok(unmarked.length > 0, "other fields exist and stay unmarked");
  for (const area of unmarked) assert.doesNotMatch(text(area), /The server refused this field/);
});

test("the banner says where the server refused and links to the node, which selects it", async () => {
  const env = await open(refusing({ symbol: "read", field: "memory" }), "assess_situation");
  assert.match(text(panelOf(env.view)), /The validator rejected the draft; the reason is in the banner/, "a node the refusal is not on keeps the pointer");
  assert.equal(refusalItems(env.view).length, 0);
  assert.equal(refusedAreas(env.view).length, 0);
  assert.match(text(banner(env.view)), /The server refused member read at its field "memory"\./);
  link(banner(env.view), "Show read").click();
  await later();
  assert.equal(refusalItems(env.view).length, 1, "the located node is open with its refusal");
  assert.equal(refusedAreas(env.view).length, 1);
});

test("a step refusal with a declaration names the step, the field and the input from the location alone", async () => {
  const env = await open(refusing({ symbol: "assess_situation", field: "context", declaration: "message" }, { code: "invalid_definition", message: "argument must select a declared parameter" }), "assess_situation");
  assert.match(text(refusalItems(env.view)[0]), /argument must select a declared parameter/);
  assert.match(text(refusalItems(env.view)[0]), /The server refused step assess_situation at its field "context", for the input "message"\./);
  assert.match(text(refusedAreas(env.view)[0]), /context/);
  assert.equal(refusedAreas(env.view).length, 1);
});

test("a refusal without a field marks no field and a refusal that names only a declaration is worded without a link", async () => {
  const env = await open(refusing({ symbol: "read" }, { code: "invalid_definition", message: "unreachable member step" }), "read");
  assert.match(text(refusalItems(env.view)[0]), /The server refused member read\./);
  assert.equal(refusedAreas(env.view).length, 0);
  const named = await open(refusing({ declaration: "alpha" }, { code: "invalid_definition", message: "unsupported declaration" }), "read");
  assert.match(text(banner(named.view)), /The server refused the declared name "alpha"\./);
  assert.equal(findAll(banner(named.view), (n) => n.tag === "button").length, 0);
  assert.equal(refusalItems(named.view).length, 0);
  assert.match(text(panelOf(named.view)), /The validator rejected the draft; the reason is in the banner/);
});

test("a refusal without a location is pointed to by every node and attached to none, and the banner keeps its plain form", async () => {
  for (const select of ["read", "assess_situation"]) {
    const env = await open(refusing(undefined, { code: "invalid_definition", message: "entry step missing" }), select);
    assert.equal(findAll(env.view, (n) => n.classes.has("loader-banner")).length, 1, "scenario: the draft is rejected");
    assert.match(text(panelOf(env.view)), /The validator rejected the draft; the reason is in the banner/);
    assert.equal(refusalItems(env.view).length, 0);
    assert.equal(refusedAreas(env.view).length, 0);
    assert.doesNotMatch(text(banner(env.view)), /The server refused/);
    assert.equal(findAll(banner(env.view), (n) => n.tag === "button").length, 0);
  }
});

test("a location naming no node of the draft is worded in the banner and attached to no node", async () => {
  const env = await open(refusing({ symbol: "ghost", field: "memory" }), "read");
  assert.match(text(banner(env.view)), /The server refused member ghost at its field "memory"\./);
  assert.equal(findAll(banner(env.view), (n) => n.tag === "button").length, 0);
  assert.equal(refusalItems(env.view).length, 0);
  assert.equal(refusedAreas(env.view).length, 0);
  assert.match(text(panelOf(env.view)), /The validator rejected the draft; the reason is in the banner/);
});

test("the refusal and its mark go when the next validation answers valid, and come back with the next refusal", async () => {
  let answer = refusing({ symbol: "read", field: "memory" });
  const env = await open(() => answer, "read", { catalogue: legacy });
  assert.equal(refusedAreas(env.view).length, 1);
  answer = { valid: true, lint: [], warnings: [] };
  const area = byId(env.view, "nf-memory");
  area.listeners.get("input")();
  await env.queued.pop()();
  await later();
  assert.equal(refusalItems(env.view).length, 0);
  assert.equal(refusedAreas(env.view).length, 0);
  assert.equal(findAll(panelOf(env.view), (n) => attr(n, "aria-invalid") === "true").length, 0, "nothing stays announced as invalid");
  assert.equal(findAll(panelOf(env.view), (n) => (attr(n, "aria-describedby") || "").includes("-refusal")).length, 0, "nothing stays described by a refusal line");
  assert.match(text(panelOf(env.view)), /No findings for this node\./);
  assert.equal(findAll(panelOf(env.view), (n) => n.classes.has("refusal-note") && text(n) !== "").length, 0, "no note keeps its words");
  answer = refusing({ symbol: "read", field: "memory" });
  area.listeners.get("input")();
  await env.queued.pop()();
  await later();
  assert.equal(refusedAreas(env.view).length, 1);
});

test("a refusal the publish answers with is located like one the validation answers with", async () => {
  const env = await open({ valid: true, lint: [], warnings: [] }, "read", {
    publish: async () => {
      throw new ApiError("invalid_draft", 422, "", "", {}, refusing({ symbol: "read", field: "memory" }));
    },
  });
  const name = byId(env.view, "nf-name");
  name.value = "renamed";
  name.listeners.get("input")();
  await env.queued.pop()();
  await later();
  link(env.view, "Save revision…").click();
  link(env.view, "Publish revision").click();
  await later();
  assert.equal(refusalItems(env.view).length, 1);
  assert.equal(refusedAreas(env.view).length, 1);
});

test("the sentence is built from the location's fields only", () => {
  assert.equal(locationText({ symbol: "s", field: "f", declaration: "d" }, "step"), 'The server refused step s at its field "f", for the input "d".');
  assert.equal(locationText({ symbol: "s", field: "", declaration: "d" }, "step"), 'The server refused step s, for the input "d".');
  assert.equal(locationText({ symbol: "s", field: "", declaration: "" }, "member"), "The server refused member s.");
  assert.equal(locationText({ symbol: "", field: "", declaration: "d" }, "step"), 'The server refused the declared name "d".');
  const blueprint = { nodes: [{ symbol: "s", type: "process-step" }, { symbol: "t", type: "process-tool" }] };
  const mapped = (location) => mapFindings({ valid: false, lint: [], warnings: [], error: ERROR, location }, blueprint).refusal;
  assert.equal(mapped({ symbol: "s", field: "input" }).text, 'The server refused step s at its field "input".');
  assert.equal(mapped({ symbol: "t" }).text, "The server refused member t.");
  assert.equal(mapped(undefined), null);
  assert.equal(mapFindings({ valid: true, lint: [], warnings: [] }, blueprint).refusal, null);
  assert.equal(mapFindings(null, blueprint).refusal, null);
  assert.equal(mapped({ symbol: "t" }).placed, true);
  assert.equal(mapped({ symbol: "x" }).placed, false);
});

test("a memorize tool whose memory is an object is marked in its form, with the catalogue the app is served", async () => {
  const env = await open(refusing({ symbol: "read", field: "memory" }), "read", { revision: memoryTool({}) });
  const marked = refusedAreas(env.view);
  assert.equal(marked.length, 1);
  assert.equal(marked[0].classes.has("shaped"), true, "scenario: the form version of the field");
  assert.match(text(marked[0]), /The server refused this field \(invalid_definition\): invalid memory target/);
  const control = controlIn(marked[0], "input") || controlIn(marked[0], "select") || controlIn(marked[0], "textarea");
  assert.equal(attr(control, "aria-invalid"), "true");
  assert.ok(attr(control, "aria-describedby").includes("-refusal"));
});

test("a memorize tool whose memory is null is marked on its Required, not set card", async () => {
  const env = await open(refusing({ symbol: "read", field: "memory" }), "read", { revision: memoryTool(null) });
  const marked = refusedAreas(env.view);
  assert.equal(marked.length, 1);
  assert.equal(marked[0].classes.has("missing"), true, "scenario: the card");
  assert.match(text(marked[0]), /Required, not set\./);
  assert.match(text(marked[0]), /The server refused this field \(invalid_definition\): invalid memory target/);
  assert.ok(attr(controlIn(marked[0], "button"), "aria-describedby").includes("-refusal"));
});

test("the key the server names is matched to the body's key whatever its case, and an absent field's card stays unmarked when a field of that name exists", async () => {
  const env = await open(refusing({ symbol: "read", field: "memory" }), "read", { revision: memoryTool(null, (body) => { delete body.memory; body.Memory = "x"; }) });
  const marked = refusedAreas(env.view);
  assert.equal(marked.length, 1);
  assert.match(text(marked[0]), /Memory/);
  assert.doesNotMatch(text(marked[0]), /Required, not set/);
  assert.equal(findAll(panelOf(env.view), (n) => n.classes.has("missing") && n.classes.has("refused")).length, 0);
});

test("the name, description and builtin of a tool and the kind of a step are marked when the server refuses them", async () => {
  for (const [field, id] of [["name", "nf-name"], ["description", "nf-description"], ["builtin", "nf-builtin"]]) {
    const env = await open(refusing({ symbol: "read", field }, { code: "invalid_definition", message: "invalid tool" }), "read");
    const rows = findAll(panelOf(env.view), (n) => n.classes.has("form-row") && n.classes.has("refused"));
    assert.equal(rows.length, 1, field);
    assert.match(text(rows[0]), /The server refused this field \(invalid_definition\): invalid tool/);
    assert.equal(attr(byId(env.view, id), "aria-invalid"), "true", field);
    assert.ok(attr(byId(env.view, id), "aria-describedby").includes("-refusal"), field);
  }
  const env = await open(refusing({ symbol: "assess_situation", field: "kind" }, { code: "invalid_definition", message: "invalid step" }), "assess_situation");
  assert.equal(findAll(panelOf(env.view), (n) => n.classes.has("form-row") && n.classes.has("refused")).length, 1);
  assert.equal(attr(byId(env.view, "node-kind"), "aria-invalid"), "true");
});

test("Show in the banner puts focus on the refused control and brings it into view, and falls back to the heading when no field can be marked", async () => {
  const env = await open(refusing({ symbol: "read", field: "memory" }), "assess_situation", { revision: memoryTool({}) });
  globalThis.scrolled.length = 0;
  link(banner(env.view), "Show read").click();
  await later();
  const target = document.activeElement;
  assert.ok(target, "something has focus");
  assert.equal(refusedAreas(env.view)[0].contains(target), true, "the focus is inside the refused field");
  assert.deepEqual(target.focusOptions, { preventScroll: true });
  assert.equal(globalThis.scrolled.at(-1)[0], target);
  assert.deepEqual(globalThis.scrolled.at(-1)[1], { block: "center" });
  const bare = await open(refusing({ symbol: "read" }, { code: "invalid_definition", message: "unreachable member step" }), "assess_situation");
  link(banner(bare.view), "Show read").click();
  await later();
  assert.equal(text(document.activeElement), "read", "the node heading has focus");
});
