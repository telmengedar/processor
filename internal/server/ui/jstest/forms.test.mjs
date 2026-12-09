import test from "node:test";
import assert from "node:assert/strict";
import { readFileSync } from "node:fs";
import { fileURLToPath } from "node:url";
import { createClient } from "../static/js/api.js";
import { findAll, installFakeDom } from "./fakedom.mjs";

installFakeDom();
const { editorView } = await import("../static/js/editor.js");
const { createDraftStore } = await import("../static/js/draftstore.js");
const { createModeStore } = await import("../static/js/editmode.js");
const { createTokenStore } = await import("../static/js/token.js");
const { builtinsOf, formOffered, stepFieldPlan, stepKindNames, toolFacts } = await import("../static/js/rules.js");
const { processView } = await import("../static/js/views.js");
const { gangolfRevision } = await import("./fixtures.mjs");

const served = JSON.parse(readFileSync(fileURLToPath(new URL("./catalogue.json", import.meta.url)), "utf8"));
const catalogue = { ...served };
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
  const state = { validations: [], reads: { catalogue: 0 } };
  const client = {
    async catalogue() {
      state.reads.catalogue += 1;
      return over.catalogue || catalogue;
    },
    async loop() {
      return loopRead();
    },
    async process() {
      return revision;
    },
    async validate(blueprint) {
      state.validations.push(blueprint);
      return { valid: true, lint: [], warnings: [] };
    },
    async publish() {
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

test("the allowed fields of every version 2 step kind are the fields any kind names minus the kind's forbidden ones", () => {
  const kinds = catalogue.stepKinds["2"].map((entry) => entry.kind);
  assert.deepEqual(kinds, ["code", "action", "judgement", "return"]);
  const plan = (kind) => stepFieldPlan(catalogue, 2, kind);
  assert.deepEqual([...plan("code").allowed].sort(), ["exports", "input"]);
  assert.deepEqual([...plan("action").allowed].sort(), ["exports", "input"]);
  assert.deepEqual([...plan("judgement").allowed].sort(), ["context", "exports", "input", "model", "thinking"]);
  assert.deepEqual(plan("return").allowed, ["output"]);
  assert.deepEqual(plan("code").required, ["input"]);
  assert.deepEqual(plan("return").required, ["output"]);
  assert.deepEqual(plan("action").required, []);
  assert.deepEqual([...plan("return").forbidden].sort(), ["context", "exports", "input", "model", "prompt", "thinking", "tool", "tools"]);
  for (const kind of kinds) assert.equal(plan(kind).allowed.some((field) => plan(kind).forbidden.includes(field)), false, `${kind}: no field is both allowed and forbidden`);
  assert.deepEqual(stepKindNames(catalogue, 2), kinds);
});

test("the rules know nothing where the catalogue says nothing, and an unknown kind offers no field", () => {
  assert.equal(stepFieldPlan({ limits: {} }, 2, "action"), null);
  assert.equal(stepKindNames(null, 2), null);
  assert.equal(builtinsOf({ limits: {} }, 2), null);
  assert.equal(formOffered({ limits: {} }, 2, "process-step"), false);
  assert.equal(formOffered(catalogue, 2, "process-step"), true);
  assert.equal(formOffered(catalogue, 2, "process-tool"), true);
  assert.equal(formOffered(catalogue, 2, "process-prompt-template"), false);
  const unknown = stepFieldPlan(catalogue, 2, "mystery");
  assert.deepEqual({ known: unknown.known, allowed: unknown.allowed }, { known: false, allowed: [] });
});

test("the builtins offered are those of the version and the badges follow the catalogue flags", () => {
  const names = builtinsOf(catalogue, 2).map((tool) => tool.name);
  assert.equal(names.length, catalogue.builtinTools.length, "every builtin of this catalogue is a version 2 builtin");
  const v1 = builtinsOf(catalogue, 1).map((tool) => tool.name);
  assert.equal(v1.includes("memorize"), false);
  assert.deepEqual(toolFacts(catalogue, { builtin: "memorize" }).badges.map((b) => b.text), ["effectful"]);
  assert.deepEqual(toolFacts(catalogue, { builtin: "ask" }).badges.map((b) => b.text), ["needs caller"]);
  assert.deepEqual(toolFacts(catalogue, { builtin: "call_process" }).badges.map((b) => b.text), ["operator only"]);
  assert.deepEqual(toolFacts(catalogue, { builtin: "read_node" }).badges, []);
  assert.equal(toolFacts(catalogue, { builtin: "no_such_tool" }), null);
  assert.equal(toolFacts(null, { builtin: "ask" }), null);
});

test("a step opens as a form with its kind and fields, and opening it writes nothing", async () => {
  const env = await open();
  assert.equal(byId(env.view, "body-edit"), undefined, "the form replaces the JSON area");
  assert.equal(byId(env.view, "node-kind").value, "judgement");
  assert.deepEqual(optionTexts(env.view, "node-kind"), ["code", "action", "judgement", "return"]);
  for (const field of ["context", "exports"]) assert.ok(byId(env.view, `nf-${field}`), `${field} is a field of the form`);
  assert.deepEqual(JSON.parse(byId(env.view, "nf-exports").value), nodeOf(gangolfRevision().blueprint, "assess_situation").body.exports);
  assert.equal(env.store.load(3), null, "no draft was stored");
  assert.equal(env.state.validations.length, 1, "only the opening validation ran");
  assert.match(text(env.view), /no changes yet/);
  assert.match(text(byId(env.view, "publish-reason")), /nothing to publish/);
});

test("the form and the JSON area give the same working blueprint for the same edit", async () => {
  const value = { sample: { source: "argument", path: "sample" } };
  const viaForm = await open();
  typeInto(viaForm.view, "nf-exports", JSON.stringify(value));
  const viaJson = await open({ mode: createModeStore(null) });
  button(viaJson.view, "Edit as JSON").click();
  const body = JSON.parse(byId(viaJson.view, "body-edit").value);
  body.exports = value;
  typeInto(viaJson.view, "body-edit", JSON.stringify(body));
  assert.deepEqual(workingOf(viaForm), workingOf(viaJson));
  assert.deepEqual(nodeOf(workingOf(viaForm), "assess_situation").body.exports, value);
  assert.match(text(viaForm.view), /node assess_situation changed/);
});

test("a kind change writes only the kind, and the fields the new kind forbids stay under their own heading until removed", async () => {
  const env = await open();
  const before = nodeOf(gangolfRevision().blueprint, "assess_situation").body;
  choose(env.view, "node-kind", "return");
  const body = nodeOf(workingOf(env), "assess_situation").body;
  assert.deepEqual(body, { ...before, kind: "return" }, "nothing else was dropped, added or defaulted");
  assert.ok(headings(env.view).includes("Not allowed for return"));
  assert.ok(byId(env.view, "nf-context") && byId(env.view, "nf-exports"), "the forbidden fields are still shown");
  assert.match(text(env.view), /Required, not set\./, "the required output is offered");
  assert.equal(byId(env.view, "nf-output"), undefined);
  assert.equal(env.state.validations.length, 1);
  assert.equal(env.queued.length >= 1, true, "a validation was queued for the change");
  assert.equal(focused(), byId(env.view, "node-kind"));
  const remove = findAll(env.view, (n) => n.tag === "button" && n.getAttribute("aria-label") === "Remove field context")[0];
  remove.click();
  const after = nodeOf(workingOf(env), "assess_situation").body;
  const { context, ...rest } = before;
  assert.ok(context, "scenario: the step had a context");
  assert.deepEqual(after, { ...rest, kind: "return" }, "only the removed field is gone");
  assert.equal(byId(env.view, "nf-context"), undefined);
  assert.ok(byId(env.view, "nf-exports"), "the other forbidden field stays");
});

test("a required field that is not set is offered and added as an empty area that holds publishing until it is valid JSON", async () => {
  const env = await open({}, "assess_situation");
  choose(env.view, "node-kind", "return");
  button(env.view, "Add output").click();
  const area = byId(env.view, "nf-output");
  assert.ok(area, "the output area opened");
  assert.equal(area.value, "");
  assert.equal(nodeOf(workingOf(env), "assess_situation").body.output, undefined, "nothing was written for the empty area");
  assert.match(text(byId(env.view, "publish-reason")), /Fix the fields marked invalid first/);
  assert.match(text(byId(env.view, "nf-output-error")), /Enter a value as JSON/);
  assert.equal(focused(), area);
  typeInto(env.view, "nf-output", '{"reply": ');
  assert.match(text(byId(env.view, "nf-output-error")), /Not valid JSON/);
  typeInto(env.view, "nf-output", '{"reply": {"source": "transport", "path": "reply"}}');
  assert.equal(text(byId(env.view, "nf-output-error")), "");
  assert.deepEqual(nodeOf(workingOf(env), "assess_situation").body.output, { reply: { source: "transport", path: "reply" } });
  assert.equal(env.store.load(3).invalid["nodefield:assess_situation:output"], undefined);
});

test("removing a field drops its own pending text and nothing else", async () => {
  const env = await open();
  button(env.view, "Add input").click();
  typeInto(env.view, "nf-exports", "{");
  const before = JSON.stringify(nodeOf(workingOf(env), "assess_situation").body);
  assert.deepEqual(Object.keys(env.store.load(3).invalid).sort(), ["nodefield:assess_situation:exports", "nodefield:assess_situation:input"]);
  findAll(env.view, (n) => n.tag === "button" && n.getAttribute("aria-label") === "Remove field input")[0].click();
  assert.deepEqual(Object.keys(env.store.load(3).invalid), ["nodefield:assess_situation:exports"], "the other pending text stays");
  assert.equal(byId(env.view, "nf-input"), undefined);
  assert.equal(byId(env.view, "nf-exports").value, "{", "the other pending text is still shown");
  assert.equal(JSON.stringify(nodeOf(workingOf(env), "assess_situation").body), before, "the body is unchanged");
  findAll(env.view, (n) => n.tag === "button" && n.getAttribute("aria-label") === "Remove field exports")[0].click();
  assert.deepEqual(env.store.load(3).invalid, {});
  assert.equal(nodeOf(workingOf(env), "assess_situation").body.exports, undefined, "a present field is removed from the body");
  assert.equal(env.queued.length >= 1, true, "a validation is queued once nothing is pending");
});

test("a field that holds pending text is listed in the publish hold, and its link opens the node and focuses the field", async () => {
  const env = await open();
  typeInto(env.view, "nf-exports", "{");
  const link = findAll(byId(env.view, "publish-reason"), (n) => n.tag === "button")[0];
  assert.equal(text(link), "assess_situation, field exports");
  findAll(env.view, (n) => n.tag === "button" && n.dataset.symbol === "check_draft")[0].click();
  assert.notEqual(byId(env.view, "nf-exports").value, "{", "scenario: another step is open");
  findAll(byId(env.view, "publish-reason"), (n) => n.tag === "button")[0].click();
  assert.equal(focused(), byId(env.view, "nf-exports"));
  assert.equal(byId(env.view, "nf-exports").value, "{");
});

test("the switch between form and JSON is held while the node holds pending text, and a remembered choice does not hide it", async () => {
  const env = await open();
  typeInto(env.view, "nf-exports", "{");
  const held = byId(env.view, "mode-switch");
  assert.equal(held.disabled, true);
  assert.match(text(byId(env.view, "mode-hold")), /Fix or clear the fields marked invalid first/);
  env.mode.set("json");
  findAll(env.view, (n) => n.tag === "button" && n.dataset.symbol === "check_draft")[0].click();
  findAll(env.view, (n) => n.tag === "button" && n.dataset.symbol === "assess_situation")[0].click();
  assert.ok(byId(env.view, "nf-exports"), "pending text typed in the form is shown in the form although the tab chose JSON");
  assert.equal(byId(env.view, "body-edit"), undefined);
  typeInto(env.view, "nf-exports", "{}");
  assert.equal(byId(env.view, "mode-switch").disabled, false);
});

test("the choice of form or JSON is kept per tab across nodes and pending text in the JSON area pins the JSON area", async () => {
  const env = await open();
  button(env.view, "Edit as JSON").click();
  assert.ok(byId(env.view, "body-edit"));
  assert.equal(env.mode.get(), "json");
  findAll(env.view, (n) => n.tag === "button" && n.dataset.symbol === "check_draft")[0].click();
  assert.ok(byId(env.view, "body-edit"), "the other step opens as JSON too");
  typeInto(env.view, "body-edit", "{");
  assert.equal(byId(env.view, "mode-switch").disabled, true);
  env.mode.set("form");
  findAll(env.view, (n) => n.tag === "button" && n.dataset.symbol === "assess_situation")[0].click();
  findAll(env.view, (n) => n.tag === "button" && n.dataset.symbol === "check_draft")[0].click();
  assert.ok(byId(env.view, "body-edit"), "text that is not valid yet stays in the area it was typed in");
  assert.equal(byId(env.view, "body-edit").value, "{");
});

test("a field the catalogue does not name shows under Other fields, keeps its value through both views and is removed only by the user", async () => {
  const revision = gangolfRevision();
  const env = await open({ revision });
  button(env.view, "Edit as JSON").click();
  const body = JSON.parse(byId(env.view, "body-edit").value);
  body.legacy = { keep: [1, 2] };
  typeInto(env.view, "body-edit", JSON.stringify(body));
  button(env.view, "Edit as form").click();
  assert.ok(headings(env.view).includes("Other fields"));
  assert.deepEqual(JSON.parse(byId(env.view, "nf-legacy").value), { keep: [1, 2] });
  assert.equal(headings(env.view).includes("Not allowed for judgement"), false, "a field no kind names is not reported as forbidden");
  choose(env.view, "node-kind", "action");
  assert.deepEqual(nodeOf(workingOf(env), "assess_situation").body.legacy, { keep: [1, 2] });
  button(env.view, "Edit as JSON").click();
  assert.deepEqual(JSON.parse(byId(env.view, "body-edit").value).legacy, { keep: [1, 2] });
  button(env.view, "Edit as form").click();
  findAll(env.view, (n) => n.tag === "button" && n.getAttribute("aria-label") === "Remove field legacy")[0].click();
  assert.equal(Object.hasOwn(nodeOf(workingOf(env), "assess_situation").body, "legacy"), false);
});

test("a step of a kind the catalogue does not list shows every field as an other field and offers none to add", async () => {
  const revision = gangolfRevision();
  nodeOf(revision.blueprint, "assess_situation").body.kind = "mystery";
  const env = await open({ revision });
  assert.equal(byId(env.view, "node-kind").value, "mystery");
  assert.deepEqual(optionTexts(env.view, "node-kind"), ["mystery", "code", "action", "judgement", "return"]);
  assert.ok(headings(env.view).includes("Other fields"));
  assert.equal(headings(env.view).includes("Add field"), false);
  assert.ok(byId(env.view, "nf-context") && byId(env.view, "nf-exports"));
});

test("the optional fields a kind may carry are offered to add, and a field the kind forbids is never offered", async () => {
  const env = await open({}, "assess_situation");
  assert.ok(headings(env.view).includes("Add field"));
  for (const field of ["input", "model", "thinking"]) assert.ok(button(env.view, `Add ${field}`), `${field} may be added to a judgement`);
  for (const field of ["context", "exports"]) assert.equal(button(env.view, `Add ${field}`), undefined, `${field} is already present`);
  for (const field of ["output", "tool", "tools", "prompt"]) assert.equal(button(env.view, `Add ${field}`), undefined, `${field} is forbidden for a judgement`);
  button(env.view, "Add model").click();
  assert.equal(byId(env.view, "nf-model").value, "");
  assert.equal(button(env.view, "Add model"), undefined, "an open field is not offered again");
  assert.equal(focused(), byId(env.view, "nf-model"));
});

test("a tool opens as a form with its builtin, description and warning badges, and choosing another builtin writes only the builtin", async () => {
  const revision = gangolfRevision();
  nodeOf(revision.blueprint, "read").body.builtin = "memorize";
  const env = await open({ revision }, "read");
  assert.equal(byId(env.view, "nf-builtin").value, "memorize");
  assert.equal(byId(env.view, "nf-name").value, "read_node");
  assert.match(text(findAll(env.view, (n) => n.classes.has("builtin-note"))[0]), /Write a memory node under the authored root and anchor\.\s+effectful/);
  assert.ok(optionTexts(env.view, "nf-builtin").includes("memorize (effectful)"));
  assert.ok(optionTexts(env.view, "nf-builtin").includes("ask (needs caller)"));
  assert.ok(optionTexts(env.view, "nf-builtin").includes("call_process (operator only)"));
  choose(env.view, "nf-builtin", "ask");
  const body = nodeOf(workingOf(env), "read").body;
  assert.deepEqual({ ...body, builtin: undefined }, { ...nodeOf(revision.blueprint, "read").body, builtin: undefined }, "only the builtin changed");
  assert.equal(body.builtin, "ask");
  assert.match(text(findAll(env.view, (n) => n.classes.has("builtin-note"))[0]), /needs caller/);
  assert.equal(focused(), byId(env.view, "nf-builtin"));
});

test("typing a tool's name and description writes them, and the published schema button takes the builtin's schema", async () => {
  const env = await open({}, "read");
  typeInto(env.view, "nf-name", "read_one");
  typeInto(env.view, "nf-description", "Reads one node.");
  const edited = nodeOf(workingOf(env), "read").body;
  assert.deepEqual({ name: edited.name, description: edited.description }, { name: "read_one", description: "Reads one node." });
  assert.equal(button(env.view, "Use the published schema"), undefined, "read_node publishes no schema");
  choose(env.view, "nf-builtin", "ask");
  typeInto(env.view, "nf-schema", "{");
  button(env.view, "Use the published schema").click();
  const ask = catalogue.builtinTools.find((tool) => tool.name === "ask");
  assert.deepEqual(nodeOf(workingOf(env), "read").body.schema, ask.schema);
  assert.equal(env.store.load(3).invalid["nodefield:read:schema"], undefined, "the schema's own pending text was replaced");
  assert.equal(focused(), byId(env.view, "nf-schema"));
});

test("a tool field the form does not edit is listed under Other fields, and memory is added as an empty area", async () => {
  const revision = gangolfRevision();
  nodeOf(revision.blueprint, "read").body.python = "print(1)";
  const env = await open({ revision }, "read");
  assert.ok(headings(env.view).includes("Other fields"));
  assert.equal(byId(env.view, "nf-python").value, JSON.stringify("print(1)", null, 2));
  assert.equal(byId(env.view, "nf-memory"), undefined);
  button(env.view, "Add memory").click();
  assert.equal(byId(env.view, "nf-memory").value, "");
  assert.equal(button(env.view, "Add memory"), undefined, "an open field is not offered again");
});

test("the tool chips of a step show the badges and the builtin's description in the editor", async () => {
  const revision = gangolfRevision();
  nodeOf(revision.blueprint, "read").body.builtin = "memorize";
  nodeOf(revision.blueprint, "recall").body.builtin = "ask";
  const env = await open({ revision }, "assess_situation");
  const chips = findAll(env.view, (n) => n.tag === "button" && n.dataset.symbol === "read" && text(n).startsWith("tool:"));
  assert.equal(chips.length >= 1, true);
  const chip = chips[0];
  assert.match(chip.getAttribute("aria-label"), /^tool: read, effectful/);
  assert.deepEqual(findAll(chip, (n) => n.classes.has("tool-badge")).map(text), ["effectful"]);
  const second = findAll(env.view, (n) => n.tag === "button" && n.dataset.symbol === "recall" && text(n).startsWith("tool:"))[0];
  assert.deepEqual(findAll(second, (n) => n.classes.has("tool-badge")).map(text), ["needs caller"]);
  const notes = findAll(env.view, (n) => n.classes.has("chip-note")).map(text);
  assert.ok(notes.includes("Write a memory node under the authored root and anchor."));
  assert.ok(notes.includes("Ask the authenticated caller to clarify a task."));
  const plain = findAll(env.view, (n) => n.tag === "button" && n.dataset.symbol === "assessment_template" && text(n).startsWith("prompt:"))[0];
  assert.equal(findAll(plain, (n) => n.classes.has("tool-badge")).length, 0);
});

test("the read-only process view shows the same badges and reads the catalogue", async () => {
  const revision = gangolfRevision();
  nodeOf(revision.blueprint, "read").body.builtin = "memorize";
  let reads = 0;
  const client = { process: async () => revision, catalogue: async () => (reads += 1, catalogue), loops: async () => ({ loops: [] }), runs: async () => ({ runs: [] }) };
  const view = await processView({ client, fail: () => {}, live: () => true }, { id: "7", select: "assess_situation", run: "" });
  const chip = findAll(view, (n) => n.tag === "button" && n.dataset.symbol === "read" && text(n).startsWith("tool:"))[0];
  assert.deepEqual(findAll(chip, (n) => n.classes.has("tool-badge")).map(text), ["effectful"]);
  assert.equal(reads, 1);
  assert.ok(findAll(view, (n) => n.classes.has("chip-note")).map(text).includes("Write a memory node under the authored root and anchor."));
});

test("the read-only process view still opens when the catalogue cannot be read", async () => {
  const revision = gangolfRevision();
  const client = { process: async () => revision, catalogue: async () => { throw new Error("down"); }, loops: async () => ({ loops: [] }), runs: async () => ({ runs: [] }) };
  const view = await processView({ client, fail: () => {}, live: () => true }, { id: "7", select: "assess_situation", run: "" });
  assert.ok(findAll(view, (n) => n.tag === "button" && n.dataset.symbol === "read").length > 0, "the chips are drawn");
  assert.equal(findAll(view, (n) => n.classes.has("tool-badge")).length, 0);
});

test("the editor reads the catalogue once and a catalogue without step rules leaves the JSON area", async () => {
  const env = await open();
  assert.equal(env.state.reads.catalogue, 1);
  const bare = await open({ catalogue: { limits: served.limits } });
  assert.ok(byId(bare.view, "body-edit"), "no rule is known, so the JSON area is shown");
  assert.equal(byId(bare.view, "mode-switch"), undefined);
  assert.equal(byId(bare.view, "node-kind"), undefined);
});

test("a prompt template stays a text area and offers no switch", async () => {
  const env = await open({}, "assessment_template");
  assert.ok(byId(env.view, "body-edit"));
  assert.equal(byId(env.view, "mode-switch"), undefined);
});

test("the mode store defaults to the form, remembers the choice and survives a storage that throws", () => {
  const store = createModeStore(memoryStorage());
  assert.equal(store.get(), "form");
  store.set("json");
  assert.equal(store.get(), "json");
  const broken = { getItem() { throw new Error("blocked"); }, setItem() { throw new Error("blocked"); } };
  const held = createModeStore(broken);
  assert.equal(held.get(), "form");
  held.set("json");
  assert.equal(held.get(), "json", "the choice lives in memory when storage refuses it");
  const shared = memoryStorage();
  createModeStore(shared).set("json");
  assert.equal(createModeStore(shared).get(), "json", "a fresh page of the same tab reads the stored choice");
  shared.setItem("processor.editorMode", "other");
  assert.equal(createModeStore(shared).get(), "form");
});

test("the client reads the catalogue once per token, keeps no failed read and forgets it with the token", async () => {
  const calls = [];
  let fail = true;
  const fetch = async (url, init) => {
    calls.push({ url, auth: init.headers.Authorization });
    if (fail) return { ok: false, status: 503, statusText: "x", json: async () => ({ error: { code: "workflow_api_unavailable", message: "m" } }) };
    return { ok: true, status: 200, json: async () => ({ limits: {}, call: calls.length }) };
  };
  const tokenStore = createTokenStore(memoryStorage());
  tokenStore.set("one");
  const client = createClient({ fetch, tokenStore });
  await assert.rejects(client.catalogue(), (e) => e.kind === "unavailable");
  fail = false;
  const first = await client.catalogue();
  const second = await client.catalogue();
  assert.equal(calls.length, 2, "the failed read was repeated, the good one was not");
  assert.equal(second, first);
  tokenStore.forget();
  tokenStore.set("two");
  await client.catalogue();
  assert.equal(calls.length, 3);
  assert.equal(calls.at(-1).auth, "Bearer two");
  const checked = createClient({ fetch, tokenStore: createTokenStore(memoryStorage()) });
  const verified = await checked.verify("three");
  assert.equal(await checked.catalogue(), verified, "the token check's answer is the one the pages share");
  assert.equal(calls.length, 4);
});
