import test from "node:test";
import assert from "node:assert/strict";
import { readFileSync } from "node:fs";
import { fileURLToPath } from "node:url";
import { findAll, installFakeDom } from "./fakedom.mjs";

installFakeDom();
const { editorView } = await import("../static/js/editor.js");
const { createDraftStore } = await import("../static/js/draftstore.js");
const { createModeStore } = await import("../static/js/editmode.js");
const rules = await import("../static/js/rules.js");
const model = await import("../static/js/shapemodel.js");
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
  assert.deepEqual(rules.toolFieldPlan(catalogue, { builtin: "memorize" }), { required: ["memory"], forbidden: [] });
  assert.deepEqual(rules.toolFieldPlan(catalogue, { builtin: "recall" }), { required: [], forbidden: ["memory"] });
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
  for (const entry of catalogue.stepKinds["2"]) assert.ok(findAll(byId(env.view, "node-kind"), (n) => n.tag === "option").map(text).includes(`${entry.kind}: ${entry.description}`));
  assert.match(text(byId(env.view, "kind-note")), new RegExp(catalogue.stepKinds["2"].find((k) => k.kind === "judgement").description.slice(0, 20)));
  for (const field of ["context", "exports"]) {
    const description = catalogue.fieldShapes.step.find((f) => f.field === field).description;
    assert.equal(text(byId(env.view, `nf-${field}-about`)), description);
    assert.match(text(byId(env.view, `nf-${field}-title`)), field === "context" ? /^Context\s+context/ : /^Exports\s+exports/);
  }
  const tool = await open({}, "read");
  assert.match(text(findAll(tool.view, (n) => n.tag === "label" && n.getAttribute("for") === "nf-builtin")[0]), /What the tool does/);
  assert.ok(findAll(byId(tool.view, "nf-builtin"), (n) => n.tag === "option").map(text).includes("read_node: Read one memory node by id."));
});

test("choosing a kind that needs a member the form cannot attach says so beside the kind, at the moment of choosing", async () => {
  const env = await open({}, "recall_context");
  assert.equal(findAll(byId(env.view, "kind-note"), (n) => n.classes.has("kind-needs")).length, 0, "an action with its tool needs nothing");
  choose(env.view, "node-kind", "judgement");
  assert.match(text(byId(env.view, "kind-note")), /A judgement step needs one prompt template, and this step has none attached\. This editor cannot attach members yet\./);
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
  assert.ok(byId(env.view, "sf-memory-0-root"), "the memory target is a form");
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
  assert.deepEqual(stepBody(env, "recall_context").input.query, { source: "argument", path: "" });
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
  assert.deepEqual(stepBody(env, "assess_situation").context[0].value, { source: "argument", path: "" });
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

test("the model is a text and says the provider is not checked, and thinking is off, on or a named level that waits while it is empty", async () => {
  const env = await open({}, "assess_situation");
  assert.ok(findAll(env.view, (n) => n.tag === "button").map(text).includes("Add model"));
  button(env.view, "Add model").click();
  assert.equal(stepBody(env, "assess_situation").model, "");
  assert.match(text(byId(env.view, "sf-model-0-text-hint")), /does not check that the provider/);
  typeInto(env.view, "sf-model-0-text", "fast-one");
  assert.equal(stepBody(env, "assess_situation").model, "fast-one");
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
  assert.equal(focused().getAttribute("id"), "sf-input-0-value-kind");
});

test("the transition condition is a path and a value, the value is a literal, and the JSON line stays one switch away", async () => {
  const env = await open({}, "assess_situation");
  assert.equal(byId(env.view, "row-0-when").value, "kind");
  assert.equal(byId(env.view, "row-0-equals-kind").value, "text");
  assert.equal(byId(env.view, "row-0-equals-text").value, "tool");
  assert.match(text(env.view), new RegExp(catalogue.transitionRules["2"].condition.path.slice(0, 20)));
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
  button(env.view, "Add transition").click();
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
