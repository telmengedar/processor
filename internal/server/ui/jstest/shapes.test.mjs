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
const rules = await import("../static/js/rules.js");
const model = await import("../static/js/shapemodel.js");
const draftmodel = await import("../static/js/draftmodel.js");
const { gangolfRevision } = await import("./fixtures.mjs");

const catalogue = JSON.parse(readFileSync(fileURLToPath(new URL("./catalogue.json", import.meta.url)), "utf8"));
const text = (node) => node.textContent;
const byId = (root, id) => findAll(root, (n) => n.getAttribute("id") === id)[0];
const button = (root, label) => findAll(root, (n) => n.tag === "button" && text(n) === label)[0];
const later = () => new Promise((resolve) => setTimeout(resolve, 5));
const nodeOf = (blueprint, symbol) => blueprint.nodes.find((n) => n.symbol === symbol);

function memoryStorage() {
  const data = new Map();
  return {
    get length() {
      return data.size;
    },
    key: (i) => [...data.keys()][i] ?? null,
    getItem: (k) => (data.has(k) ? data.get(k) : null),
    setItem: (k, v) => data.set(k, v),
    removeItem: (k) => data.delete(k),
  };
}

function loopRead() {
  const history = [{ revision: 12, name: "r2", basedOn: 11, createdAt: "2026-12-02T10:00:00Z", current: true }];
  return { id: 3, name: "Gangolf chat", description: "", current: { id: 12, name: "r2", hash: "sha256:0123456789abcdef0123" }, integrity: { status: "loadable" }, changedAt: "2026-12-03T10:00:00Z", history };
}

function setup(over = {}) {
  const revision = over.revision || gangolfRevision();
  const state = { validations: [], reads: { catalogue: 0 }, publishes: 0 };
  const client = {
    async catalogue() {
      state.reads.catalogue += 1;
      return over.catalogue || catalogue;
    },
    async loop() {
      return over.loop ? over.loop(state) : loopRead();
    },
    async process(id) {
      return over.process ? over.process(id) : revision;
    },
    async validate(blueprint) {
      state.validations.push(blueprint);
      return over.validate ? over.validate(blueprint) : { valid: true, lint: [], warnings: [] };
    },
    async publish() {
      state.publishes += 1;
      if (over.publish) return over.publish();
      return { revision: { id: 99 } };
    },
  };
  const store = createDraftStore(memoryStorage());
  const queued = [];
  const mode = over.mode || createModeStore(null);
  const context = { client, store, mode, fail: () => {}, schedule: (run) => { queued.push(run); return () => {}; }, download: () => {} };
  return { state, store, queued, mode, context };
}

async function open(over = {}, select = "assess_situation") {
  history.calls.length = 0;
  globalThis.window = { location: { hash: "#/start" } };
  document.activeElement = null;
  const env = setup(over);
  const view = await editorView(env.context, { name: "edit", id: "3", select });
  await later();
  return { ...env, view };
}

const workingOf = (env) => env.store.load(3).working;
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
const headings = (view) => findAll(view, (n) => n.tag === "h4").map(text);
const focused = () => document.activeElement;
const optionTexts = (view, id) => findAll(byId(view, id), (n) => n.tag === "option").map(text);

const selectOptions = (view, id) => findAll(byId(view, id), (n) => n.tag === "option").map((n) => n.getAttribute("value"));
const change = (view, id, value) => choose(view, id, value);
const check = (view, id, on) => {
  const box = byId(view, id);
  box.checked = on;
  box.listeners.get("change")();
};
const stepBody = (env, symbol) => nodeOf(workingOf(env), symbol).body;
const reasonOf = (view, field) => byId(view, `nf-${field}-reason`);
const withMember = (revision, symbol, type, body) => {
  revision.blueprint.nodes.push({ symbol, type, name: symbol, body });
  return revision;
};

test("the rules read the shapes, descriptions and sources from the catalogue and know nothing without it", () => {
  assert.deepEqual(rules.fieldFacts(catalogue, "step", "exports"), { shape: "binding-map", description: catalogue.fieldShapes.step.find((f) => f.field === "exports").description });
  assert.equal(rules.fieldFacts(catalogue, "step", "nope"), null);
  assert.equal(rules.fieldFacts({}, "step", "exports"), null);
  assert.equal(rules.kindDescription(catalogue, 2, "judgement"), catalogue.stepKinds["2"].find((k) => k.kind === "judgement").description);
  assert.equal(rules.kindDescription(catalogue, 2, "nope"), "");
  assert.equal(rules.kindDescription(null, 2, "judgement"), "");
  assert.equal(rules.sourcesFor({}, 2, "input", { scripted: false, handler: false }), null);
  assert.equal(rules.conditionFacts({}, 2), null);
  assert.ok(rules.conditionFacts(catalogue, 2).path);
  assert.equal(rules.dataMembersOf({}, []), null);
  assert.deepEqual(rules.referenceNeeds(catalogue, "judgement").map((n) => [n.role, n.min]), [["prompt", 1]]);
  assert.deepEqual(rules.referenceNeeds(catalogue, "action").map((n) => [n.role, n.min]), [["tool", 1]]);
  assert.deepEqual(rules.referenceNeeds(catalogue, "return"), []);
});

test("binding sources are offered by the catalogue's legality: the exception source only on the handler, the local source only with step code, the result only in exports", () => {
  const names = (field, where) => rules.sourcesFor(catalogue, 2, field, where).map((s) => s.source);
  const plain = { scripted: false, handler: false };
  assert.deepEqual(names("input", plain), ["argument", "transport", "receipt"]);
  assert.deepEqual(names("input", { scripted: false, handler: true }), ["argument", "transport", "receipt", "exception"]);
  assert.deepEqual(names("exports", plain), ["argument", "transport", "receipt", "result"]);
  assert.deepEqual(names("exports", { scripted: true, handler: false }), ["argument", "transport", "receipt", "result", "local"]);
  assert.deepEqual(names("context", { scripted: true, handler: true }), ["argument", "transport", "receipt"], "the loader refuses the exception source in a context");
  assert.deepEqual(names("output", plain), ["argument", "transport", "receipt"]);
});

test("the data members are the members the catalogue has no behaviour for, and a tool's fields are placed by its builtin's own lists", () => {
  const members = [{ symbol: "a", type: "process-tool" }, { symbol: "b", type: "memory-root" }, { symbol: "c", type: "process" }, { symbol: "d", type: "note" }];
  assert.deepEqual(rules.dataMembersOf(catalogue, members).map((m) => m.symbol), ["b", "d"]);
  assert.deepEqual(rules.toolFieldPlan(catalogue, { builtin: "memorize" }), { required: ["memory"], forbidden: ["graphWrite", "graphRead", "code"] });
  assert.deepEqual(rules.toolFieldPlan(catalogue, { builtin: "recall" }), { required: [], forbidden: ["memory", "graphWrite", "graphRead", "code"] });
  assert.deepEqual(rules.toolFieldPlan(catalogue, { builtin: "graphApply" }), { required: ["graphWrite"], forbidden: ["memory", "graphRead", "code"] });
  assert.deepEqual(rules.toolFieldPlan(catalogue, { builtin: "graphList" }), { required: ["graphRead"], forbidden: ["memory", "graphWrite", "code"] });
  assert.equal(rules.toolFieldPlan(catalogue, { builtin: "nope" }), null);
});

test("a value is expressible by the form when it is a binding or a literal, and the reason says why when it is not", () => {
  const binding = { source: "argument", path: "message" };
  assert.deepEqual(model.expressible("binding-map", { query: binding, n: 5, t: "x", b: true, j: { a: [1] } }), { ok: true });
  assert.equal(model.expressible("binding-map", { selection: { kind: binding } }).ok, false);
  assert.match(model.expressible("binding-map", { selection: { kind: binding } }).reason, /selection/);
  assert.equal(model.expressible("binding-map", { odd: { source: "argument" } }).ok, false, "a binding that is not just a source and a path");
  assert.equal(model.expressible("binding-map", [1]).ok, false);
  assert.equal(model.expressible("binding-value", binding).ok, true);
  assert.equal(model.expressible("binding-value", "text").ok, true);
  assert.equal(model.expressible("binding-value", [binding]).ok, false);
  assert.equal(model.expressible("context-list", [{ key: "k", value: binding, required: true }, { key: "n", node: { nodeRef: "x" } }]).ok, true);
  assert.equal(model.expressible("context-list", [{ key: "k" }]).ok, false, "neither a node nor a value");
  assert.equal(model.expressible("context-list", [{ key: "k", value: 1, node: { nodeRef: "x" } }]).ok, false, "both");
  assert.equal(model.expressible("context-list", [{ key: "k", value: 1, extra: 1 }]).ok, false);
  assert.equal(model.expressible("context-list", {}).ok, false);
  assert.equal(model.expressible("model-name", "m").ok, true);
  assert.equal(model.expressible("model-name", 3).ok, false);
  assert.equal(model.expressible("thinking", true).ok, true);
  assert.equal(model.expressible("thinking", "deep").ok, true);
  assert.equal(model.expressible("thinking", 3).ok, false);
  assert.equal(model.expressible("memory-target", { root: { nodeRef: "r" }, anchor: { nodeRef: "a" }, type: "t", access: 2 }).ok, true);
  assert.equal(model.expressible("memory-target", {}).ok, true);
  assert.equal(model.expressible("memory-target", { root: 5 }).ok, false);
  assert.equal(model.expressible("memory-target", { access: "x" }).ok, false);
  assert.equal(model.expressible("memory-target", { extra: 1 }).ok, false);
});

test("pending parts are re-keyed by row for one field of one node and nothing else", () => {
  const key = (symbol, field, index, part) => model.partKey(symbol, field, index, part);
  const invalid = { [key("s", "input", 0, "name")]: "a", [key("s", "input", 1, "name")]: "b", [key("s", "input", 2, "value")]: "c", [key("s", "exports", 2, "name")]: "other field", [key("t", "input", 2, "name")]: "other node", "when:s:2": "keeps" };
  const next = model.shiftParts(invalid, "s", "input", 1);
  assert.deepEqual(next, { [key("s", "input", 0, "name")]: "a", [key("s", "input", 1, "value")]: "c", [key("s", "exports", 2, "name")]: "other field", [key("t", "input", 2, "name")]: "other node", "when:s:2": "keeps" });
  assert.deepEqual(model.dropParts(invalid, "s", "input"), { [key("s", "exports", 2, "name")]: "other field", [key("t", "input", 2, "name")]: "other node", "when:s:2": "keeps" });
  assert.equal(model.fieldHoldsParts(invalid, "s", "input"), true);
  assert.equal(model.fieldHoldsParts(invalid, "s", "model"), false);
  assert.equal(model.nodeHoldsParts(invalid, "u"), false);
});

test("a number is read as one, empty text waits, and a literal starts with a value of its kind", () => {
  assert.deepEqual(model.parseNumberText(" 5 "), { ok: true, value: 5 });
  assert.equal(model.parseNumberText("0.5").value, 0.5);
  assert.equal(model.parseNumberText("").empty, true);
  assert.match(model.parseNumberText("x").error, /not a number/);
  assert.equal(model.parseNumberText("Infinity").ok, false);
  assert.deepEqual(["text", "number", "boolean", "json"].map((kind) => model.startLiteral(kind)), ["", 0, true, {}]);
  assert.deepEqual(["text", 3, true, null, [1], {}].map(model.literalKind), ["text", "number", "boolean", "json", "json", "json"]);
});

test("every kind and field says what it is where the user chooses, and the builtin is labelled by what the tool does", async () => {
  const env = await open();
  assert.deepEqual(selectOptions(env.view, "node-kind"), ["code", "action", "judgement", "return"]);
  for (const entry of catalogue.stepKinds["2"]) assert.equal(findAll(byId(env.view, "node-kind"), (n) => n.tag === "option" && text(n) === entry.kind)[0].getAttribute("title"), entry.description, "the option is the short name and carries its description");
  assert.match(text(byId(env.view, "kind-note")), new RegExp(catalogue.stepKinds["2"].find((k) => k.kind === "judgement").description.slice(0, 20)));
  for (const field of ["context", "exports"]) {
    const description = catalogue.fieldShapes.step.find((f) => f.field === field).description;
    assert.equal(text(byId(env.view, `nf-${field}-about`)), description);
    assert.match(text(byId(env.view, `nf-${field}-title`)), field === "context" ? /^Context\s+context/ : /^Exports\s+exports/);
  }
  const tool = await open({}, "read");
  assert.match(text(findAll(tool.view, (n) => n.tag === "label" && n.getAttribute("for") === "nf-builtin")[0]), /What the tool does/);
  assert.ok(findAll(byId(tool.view, "nf-builtin"), (n) => n.tag === "option").map(text).includes("read_node"), "the option is the short name; the description is the line below");
  assert.match(text(byId(tool.view, "nf-builtin-note")), /Read one memory node by id\./);
});

test("choosing a kind that needs a member the form cannot attach says so beside the kind, at the moment of choosing", async () => {
  const env = await open({}, "recall_context");
  assert.equal(findAll(byId(env.view, "kind-note"), (n) => n.classes.has("kind-needs")).length, 0, "an action with its tool needs nothing");
  choose(env.view, "node-kind", "judgement");
  assert.match(text(byId(env.view, "kind-note")), /A judgement step needs one prompt template, and this step has none attached\. Use Attach required references beside the graph\./);
  assert.deepEqual(Object.keys(stepBody(env, "recall_context")).filter((k) => k === "kind"), ["kind"]);
  choose(env.view, "node-kind", "action");
  assert.equal(findAll(byId(env.view, "kind-note"), (n) => n.classes.has("kind-needs")).length, 0);
  const judged = await open({}, "assess_situation");
  assert.equal(findAll(byId(judged.view, "kind-note"), (n) => n.classes.has("kind-needs")).length, 0, "its prompt is attached");
  choose(judged.view, "node-kind", "code");
  assert.match(text(byId(judged.view, "kind-note")), /A code step needs one step code, and this step has none attached/);
});

test("memorize requires memory by the catalogue's own list: it is marked required, offered to add, added as an empty target and then placed among the fields", async () => {
  const revision = gangolfRevision();
  const body = nodeOf(revision.blueprint, "read").body;
  body.builtin = "memorize";
  const env = await open({ revision }, "read");
  assert.match(text(findAll(env.view, (n) => n.classes.has("missing"))[0]), /Memory target\s+memory\s+\(required\)Required, not set\./);
  button(env.view, "Add memory").click();
  assert.deepEqual(stepBody(env, "read").memory, {});
  assert.match(text(findAll(env.view, (n) => n.classes.has("field-area") && /Memory target/.test(text(n)))[0]), /No member of this process can be used here/);
  assert.match(text(findAll(env.view, (n) => n.tag === "label" && n.getAttribute("for") === "nf-memory")[0] || findAll(env.view, (n) => n.classes.has("field-area") && /Memory target/.test(text(n)))[0]), /\(required\)/);
  choose(env.view, "nf-builtin", "recall");
  assert.ok(findAll(env.view, (n) => n.tag === "h4").map(text).includes("Not allowed for recall"), "the same list forbids it for recall once it holds a value");
});

test("the memory target is a form: root and anchor among the data members, the node type and an optional access, each written as it is changed", async () => {
  const revision = withMember(withMember(gangolfRevision(), "notes_root", "memory-root", "root"), "notes_anchor", "memory-anchor", "anchor");
  nodeOf(revision.blueprint, "read").body.builtin = "memorize";
  nodeOf(revision.blueprint, "read").body.memory = {};
  const env = await open({ revision }, "read");
  assert.deepEqual(selectOptions(env.view, "sf-memory-0-root"), ["", "notes_root", "notes_anchor"]);
  choose(env.view, "sf-memory-0-root", "notes_root");
  choose(env.view, "sf-memory-0-anchor", "notes_anchor");
  typeInto(env.view, "sf-memory-0-type", "note");
  choose(env.view, "sf-memory-0-access", "2");
  assert.deepEqual(stepBody(env, "read").memory, { root: { nodeRef: "notes_root" }, anchor: { nodeRef: "notes_anchor" }, type: "note", access: 2 });
  choose(env.view, "sf-memory-0-access", "");
  choose(env.view, "sf-memory-0-root", "");
  assert.deepEqual(stepBody(env, "read").memory, { anchor: { nodeRef: "notes_anchor" }, type: "note" });
});

test("a binding map shows one row per entry, and the name, the source and the path each write the draft as they change", async () => {
  const env = await open({}, "recall_context");
  assert.equal(byId(env.view, "sf-input-0-name").value, "query");
  assert.equal(byId(env.view, "sf-input-0-value-kind").value, "binding");
  assert.equal(byId(env.view, "sf-input-0-value-source").value, "argument");
  assert.equal(byId(env.view, "sf-input-0-value-path").value, "message");
  typeInto(env.view, "sf-input-0-value-path", "persona");
  typeInto(env.view, "sf-input-0-value-path", "persona.name");
  choose(env.view, "sf-input-0-value-source", "transport");
  typeInto(env.view, "sf-input-0-name", "question");
  assert.deepEqual(stepBody(env, "recall_context").input, { question: { source: "transport", path: "persona.name" } });
  assert.equal(findAll(env.view, (n) => n.classes.has("field-error") && !n.hidden && text(n) !== "").length, 0);
  assert.equal(env.state.validations.length, 1, "typing waits for the validation timer");
});

test("an entry name that is empty or taken is held as pending text with the old name in the draft, and a new entry exists only once it is named", async () => {
  const two = await open({}, "recall_context");
  button(two.view, "Add entry").click();
  assert.equal(stepBody(two, "recall_context").input.hasOwnProperty(""), false, "an unnamed entry is not in the draft");
  assert.match(text(byId(two.view, "publish-reason")), /empty fields/);
  typeInto(two.view, "sf-input-1-name", "query");
  assert.match(text(byId(two.view, "sf-input-1-name-error")), /already called query/);
  assert.deepEqual(Object.keys(stepBody(two, "recall_context").input), ["query"]);
  typeInto(two.view, "sf-input-1-name", "other");
  assert.deepEqual(stepBody(two, "recall_context").input.other, { source: "argument", path: "" });
  assert.equal(two.store.load(3).invalid["part:recall_context:input:1:name"], undefined);
  assert.equal(byId(two.view, "sf-input-1-value-kind").value, "binding", "the row shows its value now");
});

test("a literal is text, a number, true or false or JSON, a number that does not read stays pending, and changing the kind writes a value of that kind", async () => {
  const env = await open({}, "recall_context");
  choose(env.view, "sf-input-0-value-kind", "number");
  assert.equal(stepBody(env, "recall_context").input.query, 0);
  typeInto(env.view, "sf-input-0-value-number", "x");
  assert.equal(stepBody(env, "recall_context").input.query, 0, "the draft keeps the last value that read");
  assert.match(text(byId(env.view, "sf-input-0-value-error")), /not a number/);
  assert.match(text(byId(env.view, "publish-reason")), /fields marked invalid/);
  typeInto(env.view, "sf-input-0-value-number", "7.5");
  assert.equal(stepBody(env, "recall_context").input.query, 7.5);
  assert.equal(env.store.load(3).invalid["part:recall_context:input:0:value"], undefined);
  choose(env.view, "sf-input-0-value-kind", "boolean");
  assert.equal(stepBody(env, "recall_context").input.query, true);
  choose(env.view, "sf-input-0-value-bool", "false");
  assert.equal(stepBody(env, "recall_context").input.query, false);
  choose(env.view, "sf-input-0-value-kind", "text");
  typeInto(env.view, "sf-input-0-value-text", "hello");
  assert.equal(stepBody(env, "recall_context").input.query, "hello");
  choose(env.view, "sf-input-0-value-kind", "json");
  typeInto(env.view, "sf-input-0-value-json", '{"a": [1,');
  assert.deepEqual(stepBody(env, "recall_context").input.query, {}, "the draft keeps the last value that read");
  typeInto(env.view, "sf-input-0-value-json", '{"a": [1, 2]}');
  assert.deepEqual(stepBody(env, "recall_context").input.query, { a: [1, 2] });
  choose(env.view, "sf-input-0-value-kind", "binding");
  assert.deepEqual(stepBody(env, "recall_context").input.query, { source: "argument", path: "message" }, "the binding the row held comes back exactly");
});

test("removing an entry re-keys the pending text of the later entries of the same field and drops its own", async () => {
  const revision = gangolfRevision();
  nodeOf(revision.blueprint, "recall_context").body.input = { a: { source: "argument", path: "message" }, b: 1, c: 2, d: "x" };
  const env = await open({ revision }, "recall_context");
  typeInto(env.view, "sf-input-1-value-number", "oops");
  typeInto(env.view, "sf-input-2-value-number", "oops too");
  typeInto(env.view, "sf-input-3-name", "a");
  const keys = () => Object.keys(env.store.load(3).invalid).sort();
  assert.deepEqual(keys(), ["part:recall_context:input:1:value", "part:recall_context:input:2:value", "part:recall_context:input:3:name"]);
  findAll(env.view, (n) => n.tag === "button" && n.getAttribute("aria-label") === "Remove entry b")[0].click();
  assert.deepEqual(Object.keys(stepBody(env, "recall_context").input), ["a", "c", "d"]);
  assert.deepEqual(keys(), ["part:recall_context:input:1:value", "part:recall_context:input:2:name"], "the removed row's text is gone and the later rows moved up");
  assert.equal(byId(env.view, "sf-input-1-value-number").value, "oops too");
  assert.equal(byId(env.view, "sf-input-2-name").value, "a");
});

test("a field the form can express round-trips through its JSON switch and back with the draft unchanged, and the switch is held while an entry holds pending text", async () => {
  const env = await open({}, "recall_context");
  const original = nodeOf(gangolfRevision().blueprint, "recall_context").body.exports;
  byId(env.view, "nf-exports-switch").click();
  assert.deepEqual(JSON.parse(byId(env.view, "nf-exports").value), original);
  assert.equal(env.store.load(3), null, "switching the view writes nothing");
  byId(env.view, "nf-exports-switch").click();
  assert.equal(byId(env.view, "sf-exports-0-name").value, "recalled");
  assert.equal(env.store.load(3), null, "and back again writes nothing either");
  byId(env.view, "nf-exports-switch").click();
  typeInto(env.view, "nf-exports", JSON.stringify({ recalled: { source: "result", path: "value" }, extra: 4 }));
  byId(env.view, "nf-exports-switch").click();
  assert.equal(byId(env.view, "sf-exports-1-name").value, "extra");
  assert.equal(byId(env.view, "sf-exports-1-value-number").value, "4");
  typeInto(env.view, "sf-exports-1-value-number", "z");
  assert.equal(byId(env.view, "nf-exports-switch").disabled, true, "held while the field holds pending text");
  typeInto(env.view, "sf-exports-1-value-number", "5");
  assert.deepEqual(stepBody(env, "recall_context").exports, { recalled: { source: "result", path: "value" }, extra: 5 });
});

test("a value the form cannot express stays JSON with the reason, is never rewritten, and offers no switch to the form", async () => {
  const env = await open({}, "execute_tool");
  const before = JSON.stringify(nodeOf(gangolfRevision().blueprint, "execute_tool").body.input);
  assert.ok(byId(env.view, "nf-input"), "the field shows as JSON");
  assert.match(text(reasonOf(env.view, "input")), /selection/);
  assert.equal(byId(env.view, "nf-input-switch"), undefined);
  assert.equal(JSON.stringify(JSON.parse(byId(env.view, "nf-input").value)), before);
  assert.equal(env.store.load(3), null, "opening writes nothing");
  assert.equal(findAll(env.view, (n) => n.tag === "button").map(text).filter((label) => label === "Edit as form").length, 0, "no switch back to a form is offered for this value");
});

test("the exception source is offered only on the exception handler, the local source only on a step with code, the result only in exports", async () => {
  const revision = withMember(gangolfRevision(), "code1", "process-step-code", "def execute(c): pass");
  revision.blueprint.edges.push({ from: "code1", to: "recall_context", role: "code" });
  const env = await open({ revision }, "recall_context");
  assert.deepEqual(selectOptions(env.view, "sf-input-0-value-source"), ["argument", "transport", "receipt"]);
  assert.deepEqual(selectOptions(env.view, "sf-exports-0-value-source"), ["argument", "transport", "receipt", "result", "local"]);
  choose(env.view, "exception-step", "recall_context");
  assert.deepEqual(selectOptions(env.view, "sf-input-0-value-source"), ["argument", "transport", "receipt", "exception"]);
  const other = await open({}, "load_persona");
  assert.deepEqual(selectOptions(other.view, "sf-input-0-value-source"), ["argument", "transport", "receipt"]);
  assert.deepEqual(selectOptions(other.view, "sf-exports-0-value-source"), ["argument", "transport", "receipt", "result"]);
});

test("a source the catalogue does not offer here stays shown and chosen, labelled, and is never rewritten", async () => {
  const revision = gangolfRevision();
  nodeOf(revision.blueprint, "recall_context").body.input.query = { source: "exception", path: "code" };
  const env = await open({ revision }, "recall_context");
  assert.equal(byId(env.view, "sf-input-0-value-source").value, "exception");
  assert.ok(findAll(byId(env.view, "sf-input-0-value-source"), (n) => n.tag === "option").map(text).includes("exception (not offered here)"));
  assert.equal(env.store.load(3), null);
});

test("the context is a list of items with a key, a member node or a value, and the flags required and tool result", async () => {
  const revision = withMember(gangolfRevision(), "persona_notes", "persona-note", "Notes.");
  const env = await open({ revision }, "assess_situation");
  assert.equal(byId(env.view, "sf-context-0-name").value, "message");
  assert.equal(byId(env.view, "sf-context-0-required").checked, true);
  assert.equal(byId(env.view, "sf-context-1-toolresult").checked, false);
  check(env.view, "sf-context-0-required", false);
  check(env.view, "sf-context-1-toolresult", true);
  assert.equal(stepBody(env, "assess_situation").context[0].required, false);
  assert.equal(stepBody(env, "assess_situation").context[1].toolResult, true);
  check(env.view, "sf-context-1-toolresult", false);
  assert.equal(Object.hasOwn(stepBody(env, "assess_situation").context[1], "toolResult"), false, "a flag that is off leaves the key out");
  typeInto(env.view, "sf-context-0-name", "question");
  assert.equal(stepBody(env, "assess_situation").context[0].key, "question");
  assert.deepEqual(selectOptions(env.view, "sf-context-0-value-kind"), ["binding", "node", "text", "number", "boolean", "json"]);
  choose(env.view, "sf-context-0-value-kind", "node");
  assert.deepEqual(stepBody(env, "assess_situation").context[0].node, { nodeRef: "persona_notes" });
  assert.equal(Object.hasOwn(stepBody(env, "assess_situation").context[0], "value"), false, "a node replaces the value");
  choose(env.view, "sf-context-0-value-kind", "binding");
  assert.equal(Object.hasOwn(stepBody(env, "assess_situation").context[0], "node"), false);
  assert.deepEqual(stepBody(env, "assess_situation").context[0].value, { source: "argument", path: "message" }, "the binding comes back as it was");
  assert.deepEqual(selectOptions(env.view, "sf-context-0-value-source"), ["argument", "transport", "receipt"]);
});

test("a context item is added by its key and removed with the later items moving up", async () => {
  const env = await open({}, "assess_situation");
  const count = nodeOf(gangolfRevision().blueprint, "assess_situation").body.context.length;
  button(env.view, "Add context item").click();
  assert.equal(env.store.load(3).working.nodes.find((n) => n.symbol === "assess_situation").body.context.length, count, "an unnamed item is not in the draft");
  typeInto(env.view, `sf-context-${count}-name`, "extra");
  assert.deepEqual(stepBody(env, "assess_situation").context[count], { key: "extra", value: { source: "argument", path: "" }, required: false });
  findAll(env.view, (n) => n.tag === "button" && n.getAttribute("aria-label") === "Remove context item message")[0].click();
  assert.equal(stepBody(env, "assess_situation").context[0].key, "recalled");
  assert.equal(stepBody(env, "assess_situation").context.length, count);
});

test("the model waits empty until it is typed, is held and named while empty, and thinking is off, on or a named level that waits while it is empty", async () => {
  const env = await open({}, "assess_situation");
  button(env.view, "Add model").click();
  assert.equal(Object.hasOwn(stepBody(env, "assess_situation"), "model"), false, "an empty model is not in the draft");
  assert.match(text(byId(env.view, "sf-model-0-text-hint")), /Empty\. Type the name of the model/);
  assert.match(text(byId(env.view, "publish-reason")), /empty fields/);
  assert.ok(findAll(byId(env.view, "publish-reason"), (n) => n.tag === "button").map(text).includes("assess_situation, field model"));
  typeInto(env.view, "sf-model-0-text", "fast-one");
  assert.equal(stepBody(env, "assess_situation").model, "fast-one");
  assert.match(text(byId(env.view, "sf-model-0-text-hint")), /Whether the provider offers it is not checked here/);
  typeInto(env.view, "sf-model-0-text", "");
  assert.equal(Object.hasOwn(stepBody(env, "assess_situation"), "model"), false, "emptying the box leaves the draft without a model");
  assert.equal(env.store.load(3).invalid["part:assess_situation:model:0:text"], "");
  typeInto(env.view, "sf-model-0-text", "again");
  assert.equal(env.store.load(3).invalid["part:assess_situation:model:0:text"], undefined);
  button(env.view, "Add thinking").click();
  assert.equal(stepBody(env, "assess_situation").thinking, false);
  assert.equal(byId(env.view, "sf-thinking-0-kind").value, "off");
  choose(env.view, "sf-thinking-0-kind", "on");
  assert.equal(stepBody(env, "assess_situation").thinking, true);
  choose(env.view, "sf-thinking-0-kind", "name");
  assert.equal(stepBody(env, "assess_situation").thinking, true, "the draft keeps its value while the name is empty");
  assert.match(text(byId(env.view, "publish-reason")), /empty fields/);
  typeInto(env.view, "sf-thinking-0-name", "deep");
  assert.equal(stepBody(env, "assess_situation").thinking, "deep");
  assert.equal(env.store.load(3).invalid["part:assess_situation:thinking:0:name"], undefined);
  choose(env.view, "sf-thinking-0-kind", "off");
  assert.equal(stepBody(env, "assess_situation").thinking, false);
});

test("removing a form field drops its pending parts and nothing else", async () => {
  const env = await open({}, "recall_context");
  typeInto(env.view, "sf-input-0-name", "");
  typeInto(env.view, "sf-exports-0-name", "");
  assert.deepEqual(Object.keys(env.store.load(3).invalid).sort(), ["part:recall_context:exports:0:name", "part:recall_context:input:0:name"]);
  findAll(env.view, (n) => n.tag === "button" && n.getAttribute("aria-label") === "Remove field input")[0].click();
  assert.deepEqual(Object.keys(env.store.load(3).invalid), ["part:recall_context:exports:0:name"]);
  assert.equal(Object.hasOwn(stepBody(env, "recall_context"), "input"), false);
});

test("a pending part is listed in the publish hold with a link that opens the step and focuses its control", async () => {
  const env = await open({}, "recall_context");
  typeInto(env.view, "sf-input-0-name", "");
  choose(env.view, "sf-input-0-value-kind", "number");
  typeInto(env.view, "sf-input-0-value-number", "q");
  const links = findAll(byId(env.view, "publish-reason"), (n) => n.tag === "button").map(text);
  assert.deepEqual(links, ["recall_context, field input, row 1, name", "recall_context, field input, row 1, value"]);
  document.activeElement = null;
  findAll(byId(env.view, "publish-reason"), (n) => n.tag === "button")[1].click();
  assert.equal(focused().getAttribute("id"), "sf-input-0-value-number", "the link leads to the control that holds the text");
});

test("the transition condition is a path and a value, the value is a literal, and the JSON line stays one switch away", async () => {
  const env = await open({}, "assess_situation");
  assert.equal(byId(env.view, "row-0-when").value, "kind");
  assert.equal(byId(env.view, "row-0-equals-kind").value, "text");
  assert.equal(byId(env.view, "row-0-equals-text").value, "tool");
  assert.match(text(env.view), /Keys joined by dots, for example reply\.text\. It points into the step's result\./);
  assert.match(text(env.view), new RegExp(catalogue.transitionRules["2"].condition.equals.slice(0, 20)));
  typeInto(env.view, "row-0-equals-text", "answer");
  const edge = () => workingOf(env).edges.filter((e) => e.from === "assess_situation" && !e.role)[0];
  assert.deepEqual(edge().when, { path: "kind", equals: "answer" });
  choose(env.view, "row-0-equals-kind", "number");
  assert.deepEqual(edge().when, { path: "kind", equals: 0 });
  typeInto(env.view, "row-0-equals-number", "3");
  assert.deepEqual(edge().when, { path: "kind", equals: 3 });
  typeInto(env.view, "row-0-when", "result.kind");
  assert.deepEqual(edge().when, { path: "result.kind", equals: 3 });
  typeInto(env.view, "row-0-when", "no spaces allowed");
  assert.match(text(byId(env.view, "row-0-when-error")), /path/);
  assert.deepEqual(edge().when, { path: "result.kind", equals: 3 }, "the draft keeps the last path that read");
  assert.match(text(byId(env.view, "publish-reason")), /fields marked invalid/);
  typeInto(env.view, "row-0-when", "kind");
  assert.deepEqual(edge().when, { path: "kind", equals: 3 });
  byId(env.view, "row-0-when-switch").click();
  assert.equal(byId(env.view, "row-0-when").value, JSON.stringify({ path: "kind", equals: 3 }));
  byId(env.view, "row-0-when-switch").click();
  assert.equal(byId(env.view, "row-0-equals-number").value, "3");
});

test("a new condition starts empty, asks for a path first and writes once the path reads", async () => {
  const env = await open({}, "assess_situation");
  button(env.view, "Add connection").click();
  const rows = () => workingOf(env).edges.filter((e) => e.from === "assess_situation" && !e.role);
  const added = rows().length - 1;
  assert.equal(added, rows().length - 1);
  const mode = byId(env.view, `row-${added}-mode`);
  mode.value = "when";
  mode.listeners.get("change")();
  assert.equal(byId(env.view, `row-${added}-when`).value, "");
  typeInto(env.view, `row-${added}-when`, "reply");
  assert.deepEqual(rows()[added].when, { path: "reply", equals: "" });
});

test("the Gangolf v2 revision opens every step with each field as a form except the one value the form cannot express", async () => {
  const revision = gangolfRevision();
  const steps = revision.blueprint.nodes.filter((n) => n.type === "process-step");
  const asJson = [];
  let forms = 0;
  for (const step of steps) {
    const env = await open({ revision }, step.symbol);
    for (const field of ["input", "output", "exports", "context", "model", "thinking"]) {
      if (!Object.hasOwn(step.body, field)) continue;
      if (byId(env.view, `nf-${field}`)) asJson.push(`${step.symbol}.${field}`);
      else forms += 1;
    }
    assert.equal(env.store.load(3), null, "opening writes nothing");
  }
  assert.deepEqual(asJson, ["execute_tool.input"]);
  assert.ok(forms >= steps.length, "every other field is a form");
});

test("a tool field the catalogue does not know stays among the other fields, and python is not placed by any fact", async () => {
  const revision = gangolfRevision();
  nodeOf(revision.blueprint, "read").body.python = "print(1)";
  const env = await open({ revision }, "read");
  assert.ok(findAll(env.view, (n) => n.tag === "h4").map(text).includes("Other fields"));
  assert.ok(byId(env.view, "nf-python"));
});

test("a catalogue without field shapes shows the raw areas of the earlier forms, and adding a field opens an empty area that holds publishing", async () => {
  const { fieldShapes, bindingSources, transitionRules, ...legacy } = catalogue;
  const env = await open({ catalogue: legacy }, "assess_situation");
  assert.ok(byId(env.view, "nf-context"));
  assert.equal(byId(env.view, "sf-context-0-name"), undefined);
  assert.equal(byId(env.view, "nf-context-switch"), undefined);
  assert.equal(byId(env.view, "row-0-equals-text"), undefined);
  button(env.view, "Add model").click();
  assert.equal(byId(env.view, "nf-model").value, "");
  assert.match(text(byId(env.view, "publish-reason")), /empty fields/);
});

const binding = { source: "argument", path: "message" };
const refused = [{ source: "argument" }, { source: "argument", path: "message", extra: 1 }, { source: 5, path: "x" }, { source: "argument", path: 3 }];

test("a value the engine reads as a binding but that is not exactly a source and a path is not expressible in any binding position", () => {
  for (const odd of refused) {
    assert.equal(model.bindingOf(odd), null, JSON.stringify(odd));
    assert.equal(model.expressible("binding-value", odd).ok, false, `input ${JSON.stringify(odd)}`);
    assert.equal(model.expressible("binding-map", odd).ok, false, `top level of a map ${JSON.stringify(odd)}`);
    assert.equal(model.expressible("binding-map", { entry: odd }).ok, false, `entry ${JSON.stringify(odd)}`);
    assert.equal(model.expressible("context-list", [{ key: "k", value: odd }]).ok, false, `context value ${JSON.stringify(odd)}`);
    assert.ok(model.expressible("binding-value", odd).reason.length > 0);
  }
  assert.equal(model.expressible("binding-map", { source: "argument", path: "x" }).ok, false, "a binding is not a set of named values");
  assert.equal(model.bindingOf({ source: "argument", path: "x" }) !== null, true);
});

test("an input that is an odd binding opens as JSON with the reason, in the editor, and is never rewritten", async () => {
  for (const odd of refused) {
    const revision = gangolfRevision();
    nodeOf(revision.blueprint, "recall_context").body.input = odd;
    const env = await open({ revision }, "recall_context");
    assert.ok(byId(env.view, "nf-input"), JSON.stringify(odd));
    assert.equal(byId(env.view, "sf-input-0-name"), undefined);
    assert.ok(text(reasonOf(env.view, "input")).length > 0);
    assert.equal(env.store.load(3), null);
  }
});

test("a condition that holds more than a path and a value stays a JSON line", async () => {
  assert.equal(model.whenParts({ when: { path: "kind", equals: 1, extra: 1 } }, undefined).ok, false);
  assert.equal(model.whenParts({ when: { path: "kind" } }, undefined).ok, false);
  assert.equal(model.whenParts({ when: { path: "kind", equals: 1 } }, undefined).ok, true);
  const revision = gangolfRevision();
  const edge = revision.blueprint.edges.find((e) => e.from === "assess_situation" && e.when);
  edge.when = { path: "kind", equals: "tool", extra: 1 };
  const env = await open({ revision }, "assess_situation");
  assert.equal(byId(env.view, "row-0-when").value, JSON.stringify({ path: "kind", equals: "tool", extra: 1 }));
  assert.equal(byId(env.view, "row-0-equals-kind"), undefined);
});

test("the condition's switch to JSON is held at once while its value holds text that does not read, and stays held through a redraw", async () => {
  const env = await open({}, "assess_situation");
  choose(env.view, "row-0-equals-kind", "number");
  assert.equal(byId(env.view, "row-0-when-switch").disabled, false);
  typeInto(env.view, "row-0-equals-number", "abc");
  assert.equal(byId(env.view, "row-0-when-switch").disabled, true, "held as soon as the text is pending");
  assert.equal(env.store.load(3).invalid["whenvalue:assess_situation:0"], "abc");
  button(env.view, "Add connection").click();
  assert.equal(byId(env.view, "row-0-equals-number").value, "abc", "the text is still shown after the panel is drawn again");
  assert.equal(byId(env.view, "row-0-when-switch").disabled, true);
  typeInto(env.view, "row-0-equals-number", "4");
  assert.equal(byId(env.view, "row-0-when-switch").disabled, false, "released as soon as the text reads");
});

test("a pending condition value forces the form even when the row was shown as JSON, so no pending text is left without its control", async () => {
  const env = await open({}, "assess_situation");
  choose(env.view, "row-0-equals-kind", "json");
  typeInto(env.view, "row-0-equals-json", "{");
  byId(env.view, "row-0-when-switch").listeners.get("click")();
  assert.ok(byId(env.view, "row-0-equals-json"), "the control that holds the text is rendered");
  assert.equal(byId(env.view, "row-0-equals-json").value, "{");
});

test("changing a transition's way of being taken drops the pending condition value of that row", async () => {
  const env = await open({}, "assess_situation");
  choose(env.view, "row-0-equals-kind", "number");
  typeInto(env.view, "row-0-equals-number", "abc");
  assert.ok(env.store.load(3).invalid["whenvalue:assess_situation:0"] !== undefined);
  choose(env.view, "row-0-mode", "default");
  assert.equal(Object.keys(env.store.load(3).invalid).some((key) => key.startsWith("whenvalue:")), false);
});

test("removing a transition re-keys the pending condition values of the later rows", () => {
  const invalid = { "whenvalue:s:1": "gone", "whenvalue:s:2": "moves", "whenvalue:t:2": "other step", "when:s:2": "text" };
  assert.deepEqual(draftmodel.shiftInvalid(invalid, "s", 1), { "whenvalue:s:1": "moves", "whenvalue:t:2": "other step", "when:s:1": "text" });
});

test("a node holds pending text when only the parts of its forms do, and that pins the form and holds the whole-body switch", async () => {
  const invalid = { "part:s:input:0:name": "" };
  assert.equal(draftmodel.nodeHoldsPending(invalid, "s"), true);
  assert.equal(draftmodel.nodeHoldsPending(invalid, "t"), false);
  assert.equal(draftmodel.bodyMode(invalid, "s", "json"), "form");
  const env = await open({}, "recall_context");
  assert.equal(byId(env.view, "mode-switch").disabled, false);
  button(env.view, "Add entry").click();
  assert.equal(byId(env.view, "mode-switch").disabled, true);
  assert.match(text(byId(env.view, "mode-hold")), /Fix or clear/);
});

test("Keep theirs is held while a form part holds text, with the pending text left where it is", async () => {
  const theirs = gangolfRevision();
  theirs.blueprint.nodes = theirs.blueprint.nodes.filter((n) => n.symbol !== "check_draft");
  theirs.blueprint.edges = theirs.blueprint.edges.filter((e) => e.from !== "check_draft" && e.to !== "check_draft");
  theirs.process = { id: 14, name: "r3", hash: "sha256:new" };
  const moved = { ...loopRead(), current: { id: 14, name: "r3", hash: "sha256:new" }, history: [...loopRead().history, { revision: 14, name: "r3", basedOn: 12, createdAt: "2026-12-04T10:00:00Z", current: true }] };
  const env = await open({ publish: async () => { throw new ApiError("conflict", 409, "revision_conflict", "moved", { current: 14 }); }, loop: (state) => (state.publishes > 0 ? moved : loopRead()), process: (id) => (id === 14 ? theirs : gangolfRevision()) }, "check_draft");
  typeInto(env.view, "sf-exports-0-value-path", "mine");
  typeInto(env.view, "row-0-equals-text", "OK");
  await env.queued.pop()();
  await later();
  button(env.view, "Save revision…").click();
  button(env.view, "Publish revision").click();
  await later();
  await later();
  const keeps = () => findAll(env.view, (n) => n.tag === "button" && text(n) === "Keep theirs");
  assert.ok(keeps().length > 0, "scenario: a clash is open");
  findAll(env.view, (n) => n.tag === "button" && n.dataset.symbol === "check_draft")[0]?.click();
  choose(env.view, "sf-exports-0-value-kind", "number");
  typeInto(env.view, "sf-exports-0-value-number", "oops");
  assert.ok(env.store.load(3).invalid["part:check_draft:exports:0:value"] !== undefined);
  assert.equal(keeps().every((b) => b.disabled), true);
  const before = env.store.load(3).working;
  keeps()[0].click();
  assert.deepEqual(env.store.load(3).working, before, "a forced press writes nothing");
  assert.ok(env.store.load(3).invalid["part:check_draft:exports:0:value"] !== undefined, "the pending text is still there");
  typeInto(env.view, "sf-exports-0-value-number", "5");
  assert.equal(keeps().every((b) => !b.disabled), true);
});

test("the reapply of a moved loop is held while a form part holds text", async () => {
  const env = await open({}, "recall_context");
  button(env.view, "Add entry").click();
  const moved = { ...loopRead(), current: { id: 14, name: "r3", hash: "sha256:new" }, history: [...loopRead().history, { revision: 14, name: "r3", basedOn: 12, createdAt: "2026-12-04T10:00:00Z", current: true }] };
  const view = await editorView({ ...env.context, client: { ...env.context.client, loop: async () => moved } }, { name: "edit", id: "3", select: "recall_context" });
  await later();
  const stale = findAll(view, (n) => n.getAttribute("data-banner") === "stale")[0];
  assert.ok(stale, "scenario: the loop moved under the draft");
  assert.equal(findAll(stale, (n) => n.tag === "button" && /Reapply/.test(text(n))).every((b) => b.disabled), true);
  assert.ok(env.store.load(3).invalid["part:recall_context:input:1:name"] !== undefined);
});

test("a context value that holds a nodeRef object is a literal, not a member node, and picking a member writes node", async () => {
  const revision = withMember(gangolfRevision(), "persona_notes", "persona-note", "Notes.");
  nodeOf(revision.blueprint, "assess_situation").body.context[0] = { key: "message", value: { nodeRef: "persona_notes" }, required: true };
  const env = await open({ revision }, "assess_situation");
  assert.equal(byId(env.view, "sf-context-0-value-kind").value, "json");
  assert.equal(env.store.load(3), null);
  choose(env.view, "sf-context-0-value-kind", "node");
  assert.deepEqual(Object.keys(stepBody(env, "assess_situation").context[0]), ["key", "required", "node"]);
  assert.deepEqual(stepBody(env, "assess_situation").context[0].node, { nodeRef: "persona_notes" });
  choose(env.view, "sf-context-0-value-kind", "json");
  typeInto(env.view, "sf-context-0-value-json", '{"nodeRef": "persona_notes"}');
  assert.deepEqual(stepBody(env, "assess_situation").context[0].value, { nodeRef: "persona_notes" }, "typed as a literal, it stays a value");
  assert.equal(Object.hasOwn(stepBody(env, "assess_situation").context[0], "node"), false);
});

test("an article goes before the kind: an action step, a judgement step", async () => {
  assert.equal(model.articleFor("action"), "an");
  assert.equal(model.articleFor("judgement"), "a");
  const revision = gangolfRevision();
  const env = await open({ revision }, "load_persona");
  choose(env.view, "node-kind", "code");
  assert.match(text(byId(env.view, "kind-note")), /^.*A code step needs one step code/);
  const other = await open({}, "check_draft");
  choose(other.view, "node-kind", "action");
  assert.doesNotMatch(text(byId(other.view, "kind-note")), /\bA action\b/);
  const tool = withMember(gangolfRevision(), "bare_prompt", "process-step", { version: 2, key: "bare_prompt", kind: "judgement" });
  const bare = await open({ revision: tool }, "bare_prompt");
  choose(bare.view, "node-kind", "action");
  assert.match(text(byId(bare.view, "kind-note")), /An action step needs one tool, and this step has none attached/);
});

test("a memory null on memorize is an unset target: required, not set, with Add, not a JSON area with a reason", async () => {
  const revision = gangolfRevision();
  nodeOf(revision.blueprint, "read").body.builtin = "memorize";
  nodeOf(revision.blueprint, "read").body.memory = null;
  const env = await open({ revision }, "read");
  assert.equal(byId(env.view, "nf-memory"), undefined);
  assert.match(text(findAll(env.view, (n) => n.classes.has("missing"))[0]), /Required, not set\./);
  button(env.view, "Add memory").click();
  assert.deepEqual(stepBody(env, "read").memory, {});
});

test("a pending value links to the control that holds its text: the number control, the JSON area, and a condition's value", async () => {
  const env = await open({}, "recall_context");
  choose(env.view, "sf-input-0-value-kind", "json");
  typeInto(env.view, "sf-input-0-value-json", "{");
  document.activeElement = null;
  findAll(byId(env.view, "publish-reason"), (n) => n.tag === "button")[0].click();
  assert.equal(focused().getAttribute("id"), "sf-input-0-value-json");
  const cond = await open({}, "assess_situation");
  choose(cond.view, "row-0-equals-kind", "number");
  typeInto(cond.view, "row-0-equals-number", "x");
  document.activeElement = null;
  findAll(byId(cond.view, "publish-reason"), (n) => n.tag === "button")[0].click();
  assert.equal(focused().getAttribute("id"), "row-0-equals-number");
});

test("switching what a value is and back brings back the exact value the row held in that shape, and the change count returns", async () => {
  const env = await open({}, "assess_situation");
  const count = () => text(findAll(env.view, (n) => n.tag === "summary" && /Your changes/.test(text(n)))[0]);
  const before = count();
  choose(env.view, "sf-context-0-value-kind", "text");
  typeInto(env.view, "sf-context-0-value-text", "hello");
  choose(env.view, "sf-context-0-value-kind", "number");
  assert.equal(stepBody(env, "assess_situation").context[0].value, 0);
  choose(env.view, "sf-context-0-value-kind", "text");
  assert.equal(stepBody(env, "assess_situation").context[0].value, "hello", "the text it held");
  choose(env.view, "sf-context-0-value-kind", "binding");
  assert.deepEqual(stepBody(env, "assess_situation").context[0].value, binding);
  assert.equal(count(), before, "the draft equals the revision again");
});

test("a removed entry or item can be restored in place with its exact row, until the user leaves the step", async () => {
  const env = await open({}, "assess_situation");
  const count = () => text(findAll(env.view, (n) => n.tag === "summary" && /Your changes/.test(text(n)))[0]);
  const original = JSON.stringify(nodeOf(gangolfRevision().blueprint, "assess_situation").body.context);
  findAll(env.view, (n) => n.tag === "button" && n.getAttribute("aria-label") === "Remove context item message")[0].click();
  assert.equal(stepBody(env, "assess_situation").context.length, 1);
  const restore = button(env.view, "Restore message");
  assert.ok(restore, "a Restore stands where the row was");
  assert.match(text(env.view), /The context item message was removed\./);
  restore.click();
  assert.equal(JSON.stringify(stepBody(env, "assess_situation").context), original);
  assert.match(count(), /\(0\)/);
  assert.equal(focused().getAttribute("id"), "sf-context-0-name");
  const map = await open({}, "recall_context");
  findAll(map.view, (n) => n.tag === "button" && n.getAttribute("aria-label") === "Remove entry query")[0].click();
  assert.deepEqual(stepBody(map, "recall_context").input, {});
  button(map.view, "Restore query").click();
  assert.deepEqual(stepBody(map, "recall_context").input, nodeOf(gangolfRevision().blueprint, "recall_context").body.input);
  findAll(map.view, (n) => n.tag === "button" && n.getAttribute("aria-label") === "Remove entry query")[0].click();
  findAll(map.view, (n) => n.tag === "button" && n.getAttribute("data-symbol") === "assess_situation")[0]?.click();
  assert.equal(button(map.view, "Restore query"), undefined, "leaving the step ends the offer");
});

test("a restore does not take a name another entry holds now", async () => {
  const env = await open({}, "recall_context");
  findAll(env.view, (n) => n.tag === "button" && n.getAttribute("aria-label") === "Remove entry query")[0].click();
  button(env.view, "Add entry").click();
  typeInto(env.view, "sf-input-0-name", "query");
  assert.equal(button(env.view, "Restore query").disabled, true);
  assert.match(text(env.view), /Another entry is called query now, so it cannot be restored\./);
});

const memoryRevision = (members) => {
  const revision = members ? withMember(withMember(gangolfRevision(), "notes_root", "memory-root", "root"), "notes_anchor", "memory-anchor", "anchor") : gangolfRevision();
  nodeOf(revision.blueprint, "read").body.builtin = "memorize";
  delete nodeOf(revision.blueprint, "read").body.memory;
  return revision;
};
const memoryVerdict = (blueprint) => (nodeOf(blueprint, "read").body.memory && nodeOf(blueprint, "read").body.memory.root && nodeOf(blueprint, "read").body.memory.anchor && nodeOf(blueprint, "read").body.memory.type ? { valid: true, lint: [], warnings: [] } : { valid: false, lint: [], warnings: [], error: { code: "invalid_definition", message: "invalid memory target" } });

test("Add memory writes the partial target, holds nothing locally, shows each empty control at the control, and leaves the verdict to the server", async () => {
  const env = await open({ revision: memoryRevision(true), validate: async (blueprint) => memoryVerdict(blueprint) }, "read");
  button(env.view, "Add memory").click();
  assert.deepEqual(stepBody(env, "read").memory, {});
  assert.deepEqual(env.store.load(3).invalid, {}, "no pending part");
  for (const part of ["root", "anchor"]) assert.match(text(byId(env.view, `sf-memory-0-${part}-hint`)), /^Empty\. Choose the member/);
  assert.match(text(byId(env.view, "sf-memory-0-type-hint")), /^Empty\./);
  assert.equal(focused().getAttribute("id"), "sf-memory-0-root", "focus lands on the first control that is drawn");
  assert.doesNotMatch(text(byId(env.view, "publish-reason")), /empty fields/);
  assert.ok(env.queued.length > 0, "a validation was queued by the write");
  await env.queued.pop()();
  await later();
  assert.match(text(findAll(env.view, (n) => n.classes.has("validation-status"))[0]), /invalid memory target/);
  assert.match(text(byId(env.view, "publish-reason")), /The draft is not valid/);
});

test("with no data member the memory target draws a statement for the root and the anchor, a type box, an enabled JSON switch and no hold that names a missing control", async () => {
  const env = await open({ revision: memoryRevision(false), validate: async (blueprint) => memoryVerdict(blueprint) }, "read");
  button(env.view, "Add memory").click();
  assert.equal(text(findAll(env.view, (n) => n.classes.has("field-area") && /Memory target/.test(text(n)))[0]).split("No member of this process can be used here").length - 1, 2);
  assert.ok(byId(env.view, "sf-memory-0-type"));
  assert.equal(focused().getAttribute("id"), "sf-memory-0-type", "the first drawn control takes focus");
  assert.equal(byId(env.view, "nf-memory-switch").disabled, false);
  assert.deepEqual(env.store.load(3).invalid, {});
  assert.doesNotMatch(text(byId(env.view, "publish-reason")), /root|anchor|empty fields/);
  byId(env.view, "nf-memory-switch").click();
  assert.equal(byId(env.view, "nf-memory").value, "{}");
  byId(env.view, "nf-memory-switch").click();
  typeInto(env.view, "sf-memory-0-type", "note");
  assert.deepEqual(stepBody(env, "read").memory, { type: "note" });
  findAll(env.view, (n) => n.tag === "button" && n.getAttribute("aria-label") === "Remove field memory")[0].click();
  assert.equal(Object.hasOwn(stepBody(env, "read"), "memory"), false);
});

test("an unchosen root or anchor and an emptied node type are left out of the target, never held", async () => {
  const env = await open({ revision: memoryRevision(true) }, "read");
  button(env.view, "Add memory").click();
  choose(env.view, "sf-memory-0-root", "notes_root");
  choose(env.view, "sf-memory-0-anchor", "notes_anchor");
  typeInto(env.view, "sf-memory-0-type", "note");
  choose(env.view, "sf-memory-0-root", "");
  choose(env.view, "sf-memory-0-anchor", "");
  typeInto(env.view, "sf-memory-0-type", "");
  assert.deepEqual(stepBody(env, "read").memory, {});
  assert.deepEqual(env.store.load(3).invalid, {});
  assert.match(text(byId(env.view, "sf-memory-0-root-hint")), /^Empty\. Choose the member/);
});

test("the access line states the effect when nothing is set, without a number, and the words once it is", async () => {
  const env = await open({ revision: memoryRevision(false) }, "read");
  button(env.view, "Add memory").click();
  assert.equal(text(byId(env.view, "sf-memory-0-access-hint")), "Not set: the stored node gets the memory store's default access.");
  assert.doesNotMatch(text(byId(env.view, "sf-memory-0-access-hint")), /\d/);
  choose(env.view, "sf-memory-0-access", "2");
  assert.equal(text(byId(env.view, "sf-memory-0-access-hint")), "Who besides the owner may use the notes it writes.");
  choose(env.view, "sf-memory-0-access", "");
  assert.match(text(byId(env.view, "sf-memory-0-access-hint")), /^Not set:/);
});

function assertReachable(env, where) {
  const invalid = env.store.load(3) ? env.store.load(3).invalid : {};
  for (const key of Object.keys(invalid).filter((k) => k.startsWith("part:"))) {
    const { field, index, part } = model.readPartKey(key);
    const base = model.partId(field, index, part);
    const ids = part === "value" ? [`${base}-number`, `${base}-json`] : [base];
    assert.ok(ids.some((id) => byId(env.view, id)), `${where}: the control of ${key} is drawn`);
  }
  for (const field of ["input", "exports", "context", "model", "thinking", "memory"]) {
    const toggle = byId(env.view, `nf-${field}-switch`);
    if (toggle && toggle.getAttribute("data-switch")) assert.equal(toggle.disabled, Object.keys(invalid).some((k) => k.startsWith(`part:`) && model.readPartKey(k).field === field), `${where}: ${field} switch is held only by a part that is drawn`);
  }
}

test("after every act on a field form each pending part has its control drawn and no JSON switch is held by a part that cannot be reached", async () => {
  for (const members of [false, true]) {
    const revision = memoryRevision(members);
    nodeOf(revision.blueprint, "recall_context").body.exports = { a: { source: "result", path: "x" }, b: 3 };
    const env = await open({ revision }, "assess_situation");
    const step = async (name, act) => {
      act();
      assertReachable(env, `${members ? "members" : "none"}: ${name}`);
    };
    await step("add model", () => button(env.view, "Add model").click());
    await step("type model", () => typeInto(env.view, "sf-model-0-text", "m"));
    await step("clear model", () => typeInto(env.view, "sf-model-0-text", ""));
    await step("add thinking", () => button(env.view, "Add thinking").click());
    await step("named level", () => choose(env.view, "sf-thinking-0-kind", "name"));
    await step("level text", () => typeInto(env.view, "sf-thinking-0-name", "deep"));
    await step("add context item", () => button(env.view, "Add context item").click());
    await step("name it", () => typeInto(env.view, "sf-context-2-name", "extra"));
    await step("number value", () => choose(env.view, "sf-context-2-value-kind", "number"));
    await step("bad number", () => typeInto(env.view, "sf-context-2-value-number", "bad"));
    await step("json value", () => choose(env.view, "sf-context-2-value-kind", "json"));
    await step("bad json", () => typeInto(env.view, "sf-context-2-value-json", "{"));
    await step("remove row", () => findAll(env.view, (n) => n.tag === "button" && n.getAttribute("aria-label") === "Remove context item extra")[0].click());
    await step("restore row", () => button(env.view, "Restore extra").click());
    await step("switch json", () => byId(env.view, "nf-context-switch") && byId(env.view, "nf-context-switch").click());
    await step("switch form", () => byId(env.view, "nf-context-switch") && byId(env.view, "nf-context-switch").click());
    await step("add condition pending", () => { choose(env.view, "row-0-equals-kind", "number"); typeInto(env.view, "row-0-equals-number", "bad"); });
    const tool = await open({ revision }, "read");
    await (async () => { button(tool.view, "Add memory").click(); assertReachable(tool, "memory"); typeInto(tool.view, "sf-memory-0-type", "t"); assertReachable(tool, "memory type"); typeInto(tool.view, "sf-memory-0-type", ""); assertReachable(tool, "memory type cleared"); })();
  }
});

test("restoring a row in front of a row with pending text keeps the text on its own row", async () => {
  const key = (index, part) => model.partKey("s", "input", index, part);
  assert.deepEqual(model.unshiftParts({ [key(0, "name")]: "x", [key(1, "name")]: "y" }, "s", "input", 0), { [key(1, "name")]: "x", [key(2, "name")]: "y" });
  assert.deepEqual(model.unshiftParts({ [key(0, "name")]: "x", [key(1, "name")]: "y" }, "s", "input", 1), { [key(0, "name")]: "x", [key(2, "name")]: "y" });
  const revision = gangolfRevision();
  nodeOf(revision.blueprint, "recall_context").body.input = { a: 1, b: 2, c: 3 };
  const env = await open({ revision }, "recall_context");
  findAll(env.view, (n) => n.tag === "button" && n.getAttribute("aria-label") === "Remove entry a")[0].click();
  typeInto(env.view, "sf-input-0-value-number", "oops");
  button(env.view, "Restore a").click();
  assert.equal(byId(env.view, "sf-input-0-name").value, "a");
  assert.equal(byId(env.view, "sf-input-0-value-number").value, "1", "the restored row keeps its own value");
  assert.equal(byId(env.view, "sf-input-1-value-number").value, "oops", "the pending text stayed on b");
  assert.deepEqual(Object.keys(env.store.load(3).invalid), ["part:recall_context:input:1:value"]);
});

test("a restore refuses a name another entry took after the card was drawn, keeps both values and shows why", async () => {
  const env = await open({}, "recall_context");
  findAll(env.view, (n) => n.tag === "button" && n.getAttribute("aria-label") === "Remove entry query")[0].click();
  button(env.view, "Add entry").click();
  typeInto(env.view, "sf-input-0-name", "other");
  assert.equal(button(env.view, "Restore query").disabled, false, "the card was drawn before the name was taken");
  typeInto(env.view, "sf-input-0-name", "query");
  assert.equal(button(env.view, "Restore query").disabled, false, "typing does not draw the panel again");
  button(env.view, "Restore query").click();
  assert.deepEqual(Object.keys(stepBody(env, "recall_context").input), ["query"], "no entry was lost or doubled");
  assert.deepEqual(stepBody(env, "recall_context").input.query, { source: "argument", path: "" });
  assert.equal(button(env.view, "Restore query").disabled, true, "the card now says it cannot be restored");
  assert.match(text(env.view), /Another entry is called query now, so it cannot be restored\./);
});

test("removing a row puts focus on its Restore, as removing a field does", async () => {
  const env = await open({}, "assess_situation");
  findAll(env.view, (n) => n.tag === "button" && n.getAttribute("aria-label") === "Remove context item message")[0].click();
  assert.equal(focused(), button(env.view, "Restore message"));
  const map = await open({}, "recall_context");
  findAll(map.view, (n) => n.tag === "button" && n.getAttribute("aria-label") === "Remove entry query")[0].click();
  assert.equal(focused(), button(map.view, "Restore query"));
});

test("findings of an earlier validation are marked as such in the panel until the next answer, so an added field is not shown beside a finding about its absence", async () => {
  const lint = [{ symbol: "read", code: "missing_field", message: "a memorize tool needs memory" }];
  const env = await open({ revision: memoryRevision(false), validate: async () => ({ valid: false, lint, warnings: [] }) }, "read");
  const panel = () => text(findAll(env.view, (n) => n.classes.has("edit-panel"))[0]);
  assert.match(panel(), /missing_field/);
  assert.doesNotMatch(panel(), /belong to an earlier version/);
  button(env.view, "Add memory").click();
  assert.match(panel(), /These findings belong to an earlier version of the draft/);
  await env.queued.pop()();
  await later();
  assert.doesNotMatch(panel(), /belong to an earlier version/);
});

test("all the kind meanings can be read at the picker without changing the step", async () => {
  const env = await open({}, "assess_situation");
  const list = findAll(env.view, (n) => n.classes.has("kind-list"))[0];
  assert.ok(list);
  for (const entry of catalogue.stepKinds["2"]) {
    assert.ok(findAll(list, (n) => n.tag === "dt" && text(n) === entry.kind).length === 1, entry.kind);
    assert.ok(findAll(list, (n) => n.tag === "dd" && text(n) === entry.description).length === 1, entry.kind);
  }
  assert.equal(env.store.load(3), null, "reading writes nothing");
});

test("a member node is not offered, and a picker says so, when no member can be used", async () => {
  const env = await open({}, "assess_situation");
  assert.deepEqual(selectOptions(env.view, "sf-context-0-value-kind"), ["binding", "text", "number", "boolean", "json"]);
  assert.match(text(env.view), /A member node cannot be chosen: no member of this process can be used here\./);
});

test("each flag and each memory part says in one visible line what it is, and the access reads as words", async () => {
  const revision = withMember(withMember(gangolfRevision(), "notes_root", "memory-root", "root"), "notes_anchor", "memory-anchor", "anchor");
  nodeOf(revision.blueprint, "read").body.builtin = "memorize";
  nodeOf(revision.blueprint, "read").body.memory = {};
  const tool = await open({ revision }, "read");
  assert.match(text(byId(tool.view, "sf-memory-0-root-hint")), /The node every note is stored under\./);
  assert.match(text(byId(tool.view, "sf-memory-0-anchor-hint")), /The node each new note is attached to\./);
  assert.deepEqual(findAll(byId(tool.view, "sf-memory-0-access"), (n) => n.tag === "option").map(text), ["not set", "0: only the owner of the node", "1: others may read it", "2: others may write it", "3: others may read and write it"]);
  const env = await open({}, "assess_situation");
  assert.match(text(byId(env.view, byId(env.view, "sf-context-0-required").getAttribute("aria-describedby"))), /cannot run while this item is not available/);
  assert.match(text(byId(env.view, byId(env.view, "sf-context-0-toolresult").getAttribute("aria-describedby"))), /hands the result of a tool call back to the model/);
});

test("no message says loader, the path is worded once and the held JSON switch tells empty from invalid", async () => {
  const env = await open({}, "assess_situation");
  assert.doesNotMatch(text(env.view), /loader/i);
  const hint = (id) => text(byId(env.view, id));
  assert.equal(hint(byId(env.view, "sf-context-0-value-path").getAttribute("aria-describedby")).startsWith("Keys joined by dots, for example reply.text."), true);
  assert.match(text(byId(env.view, "condition-help")), /^Keys joined by dots, for example reply\.text\./);
  assert.doesNotMatch(text(env.view), /validator checks it/i);
  button(env.view, "Add context item").click();
  const holds = () => findAll(env.view, (n) => n.getAttribute("data-hold-hint") === "context").map(text)[0];
  assert.match(holds(), /Fill in or remove the empty entries first/);
  typeInto(env.view, "sf-context-2-name", "x");
  typeInto(env.view, "sf-context-0-name", "");
  choose(env.view, "sf-context-1-value-kind", "number");
  typeInto(env.view, "sf-context-1-value-number", "bad");
  assert.match(holds(), /Fix the entries marked invalid first/);
});

test("no closed select shows a cut sentence: the kind, the builtin and the way a transition is taken show short names with the sentence beneath", async () => {
  const env = await open({}, "assess_situation");
  assert.deepEqual(findAll(byId(env.view, "row-0-mode"), (n) => n.tag === "option").map(text), ["Default", "Condition"]);
  assert.match(text(env.view), /Taken when the step's output matches the condition\./);
  const tool = await open({}, "read");
  const options = findAll(byId(tool.view, "nf-builtin"), (n) => n.tag === "option").map(text);
  assert.ok(options.length > 1);
  assert.ok(options.every((option) => catalogue.builtinTools.every((builtin) => !option.includes(builtin.description))), "no builtin option carries its sentence");
});

test("a context item's restore refuses a key another item took, keeps one item per key and leaves focus on the item that holds the key", async () => {
  const env = await open({}, "assess_situation");
  findAll(env.view, (n) => n.tag === "button" && n.getAttribute("aria-label") === "Remove context item recalled")[0].click();
  button(env.view, "Add context item").click();
  typeInto(env.view, "sf-context-1-name", "recalled");
  assert.deepEqual(stepBody(env, "assess_situation").context.map((item) => item.key), ["message", "recalled"]);
  assert.match(text(env.view), /Another context item is called recalled now, so it cannot be restored\./);
  button(env.view, "Restore recalled").click();
  assert.deepEqual(stepBody(env, "assess_situation").context.map((item) => item.key), ["message", "recalled"], "no duplicate key reaches the draft");
  assert.equal(button(env.view, "Restore recalled").disabled, true);
  assert.equal(focused().getAttribute("id"), "sf-context-1-name");
});

test("a context restore that was drawn before the key was taken is refused too, and the panel then says why", async () => {
  const env = await open({}, "assess_situation");
  findAll(env.view, (n) => n.tag === "button" && n.getAttribute("aria-label") === "Remove context item recalled")[0].click();
  typeInto(env.view, "sf-context-0-name", "recalled");
  assert.equal(button(env.view, "Restore recalled").disabled, false, "typing did not draw the card again");
  button(env.view, "Restore recalled").click();
  assert.deepEqual(stepBody(env, "assess_situation").context.map((item) => item.key), ["recalled"]);
  assert.equal(button(env.view, "Restore recalled").disabled, true);
  assert.equal(focused().getAttribute("id"), "sf-context-0-name");
});

test("a refused entry restore leaves focus on the entry that holds the name, not on the page", async () => {
  const env = await open({}, "recall_context");
  findAll(env.view, (n) => n.tag === "button" && n.getAttribute("aria-label") === "Remove entry query")[0].click();
  button(env.view, "Add entry").click();
  typeInto(env.view, "sf-input-0-name", "query");
  button(env.view, "Restore query").click();
  assert.equal(focused().getAttribute("id"), "sf-input-0-name");
});


test("compact context and connection rows share guidance while every accessible control retains its description", async () => {
  const env = await open({}, "assess_situation");
  for (const [first, second] of [["sf-context-0-value-path", "sf-context-1-value-path"], ["sf-context-0-required", "sf-context-1-required"], ["sf-context-0-toolresult", "sf-context-1-toolresult"]]) {
    const help = byId(env.view, first).getAttribute("aria-describedby");
    assert.equal(byId(env.view, second).getAttribute("aria-describedby"), help);
    assert.equal(findAll(env.view, (n) => n.getAttribute("id") === help).length, 1);
    assert.ok(text(byId(env.view, help)).length > 20);
  }
  for (const row of [0, 1]) assert.ok(byId(env.view, `row-${row}-when`).getAttribute("aria-describedby").includes("condition-help"));
  assert.equal(findAll(env.view, (n) => n.getAttribute("id") === "condition-help").length, 1);
  assert.ok(findAll(env.view, (n) => n.tag === "button" && n.getAttribute("aria-label") === "Remove field context").length === 1);
  assert.ok(findAll(env.view, (n) => n.tag === "button" && (n.getAttribute("aria-label") || "").startsWith("Remove context item")).length >= 2);
});
