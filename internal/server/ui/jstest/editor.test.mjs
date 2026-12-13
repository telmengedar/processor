import test from "node:test";
import assert from "node:assert/strict";
import { ApiError } from "../static/js/api.js";
import { findAll, installFakeDom } from "./fakedom.mjs";

installFakeDom();
const { editorView } = await import("../static/js/editor.js");
const { createDraftStore } = await import("../static/js/draftstore.js");
const { loopView, loopsView } = await import("../static/js/loops.js");
const { gangolfRevision } = await import("./fixtures.mjs");
const { createFlash } = await import("../static/js/parts.js");
const { combinable, conflictPanel } = await import("../static/js/conflictpanel.js");

const bodyOf = (draft) => draft.working.nodes.find((n) => n.symbol === "assessment_template").body;
const text = (node) => node.textContent;
const byId = (root, id) => findAll(root, (n) => n.getAttribute("id") === id)[0];
const button = (root, label) => findAll(root, (n) => n.tag === "button" && text(n) === label)[0];
const banner = (root, name) => findAll(root, (n) => n.getAttribute("data-banner") === name)[0];
const later = () => new Promise((resolve) => setTimeout(resolve, 5));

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

function loopRead(currentId = 12, extra = []) {
  const history = [{ revision: 11, name: "r1", createdAt: "2026-12-01T10:00:00Z", current: false }, { revision: 12, name: "r2", basedOn: 11, createdAt: "2026-12-02T10:00:00Z", current: currentId === 12 }, ...extra];
  const now = history.find((entry) => entry.revision === currentId);
  return { id: 3, name: "Gangolf chat", description: "", current: { id: currentId, name: now.name, hash: "sha256:0123456789abcdef0123" }, integrity: { status: "loadable" }, changedAt: "2026-12-03T10:00:00Z", history };
}

const VALID = { valid: true, lint: [], warnings: [] };

function setup(over = {}) {
  const revision = over.revision || gangolfRevision();
  const state = { loop: over.loop || loopRead(), revision, validations: [], publishes: [], reads: 0 };
  const client = {
    async catalogue() {
      return { limits: {}, defaults: { maxVisits: 40 } };
    },
    async loop() {
      state.reads += 1;
      if (over.loopRead) return over.loopRead(state);
      return state.loop;
    },
    async process(id) {
      return over.process ? over.process(id) : revision;
    },
    async validate(blueprint) {
      state.validations.push(blueprint);
      return over.validate ? over.validate(blueprint, state) : VALID;
    },
    async publish(id, body) {
      state.publishes.push({ id, body });
      if (over.publish) return over.publish(id, body, state);
      return { revision: { id: 99 } };
    },
  };
  const store = createDraftStore(memoryStorage());
  const queued = [];
  const downloads = [];
  const failures = [];
  const context = { client, store, fail: (e) => failures.push(e), schedule: (run) => { queued.push(run); return () => {}; }, download: (name, content) => downloads.push({ name, content }), live: over.live, now: over.now, flash: over.flash };
  return { state, client, store, queued, downloads, failures, context };
}

function reset() {
  history.calls.length = 0;
  globalThis.window = { location: { hash: "#/start" } };
  document.activeElement = null;
}

async function open(setupOver = {}, select = "assessment_template") {
  reset();
  const env = setup(setupOver);
  const view = await editorView(env.context, { name: "edit", id: "3", select });
  await later();
  return { ...env, view };
}

function typeBody(view, value) {
  const area = byId(view, "body-edit");
  area.value = value;
  area.listeners.get("input")();
  return area;
}

async function settleValidation(env) {
  const run = env.queued.pop();
  await run();
  await later();
}

async function publishNow(env) {
  button(env.view, "Save revision…").click();
  button(env.view, "Publish revision").click();
  await later();
}

test("opening the editor starts a draft on the current revision, validates it, and offers no publish for an unedited draft", async () => {
  const env = await open();
  assert.equal(env.state.validations.length, 1);
  assert.match(text(byId(env.view, "publish-reason")), /nothing to publish/);
  assert.equal(byId(env.view, "publish").disabled, true);
  assert.match(text(env.view), /Valid\. 0 findings, 0 warnings\./);
  assert.match(text(env.view), /Draft based on r2 · no changes yet/);
});

test("the editor view writes nothing to the history while it is built, also when its reads resolve late", async () => {
  reset();
  const env = setup();
  let release;
  const gate = new Promise((resolve) => (release = resolve));
  const slow = { ...env.context, client: { ...env.client, process: async (id) => { await gate; return env.client.process(id); } }, live: () => false };
  const pending = editorView(slow, { name: "edit", id: "3", select: "assessment_template" });
  await later();
  release();
  await pending;
  await later();
  assert.equal(history.calls.length, 0);
  assert.equal(window.location.hash, "#/start");
});

test("a body edit makes the draft dirty, holds publish until the new text is validated, then allows it", async () => {
  const env = await open();
  typeBody(env.view, "A new prompt.");
  assert.match(text(byId(env.view, "publish-reason")), /Validate the current draft first/);
  assert.equal(byId(env.view, "publish").disabled, true);
  assert.match(text(env.view), /node assessment_template changed/);
  assert.equal(env.queued.length >= 1, true, "a validation was scheduled");
  await settleValidation(env);
  assert.equal(env.state.validations.at(-1).nodes.find((n) => n.symbol === "assessment_template").body, "A new prompt.");
  assert.equal(byId(env.view, "publish").disabled, false);
});

test("a validation answer for an older draft is dropped and cannot enable publish", async () => {
  let release;
  const gate = new Promise((resolve) => (release = resolve));
  let calls = 0;
  const env = await open({ validate: async () => { calls += 1; if (calls === 2) await gate; return VALID; } });
  typeBody(env.view, "first");
  const first = env.queued.pop()();
  typeBody(env.view, "second");
  release();
  await first;
  await later();
  assert.equal(byId(env.view, "publish").disabled, true, "the answer for 'first' does not count for 'second'");
  assert.match(text(byId(env.view, "publish-reason")), /Validate the current draft first/);
  await settleValidation(env);
  assert.equal(byId(env.view, "publish").disabled, false);
});

test("a draft the server judges not valid shows its findings on the box and keeps publish held", async () => {
  const env = await open({ validate: async () => ({ valid: false, lint: [{ symbol: "assess_situation", code: "self_edge", message: "an edge may not connect a node to itself" }], warnings: [{ symbol: "execute_tool", code: "effectful_tool", message: "runs an effectful tool" }], error: { code: "load", message: "boom" } }) }, "assess_situation");
  const all = text(env.view);
  assert.match(all, /The server rejects this draft/);
  assert.match(all, /self_edge/);
  assert.match(all, /Show assess_situation/);
  assert.match(all, /1 error/);
  const flagged = findAll(env.view, (n) => n.classes.has("flagged"));
  assert.equal(flagged.length, 2, "the step with the error and the step with the warning");
  assert.deepEqual(flagged.map((n) => n.classes.has("flag-lint")).sort(), [false, true]);
  assert.equal(findAll(env.view, (n) => n.classes.has("find-count") && text(n).includes("✕ 1")).length, 1);
  typeBody(env.view, '{"key":"assess_situation","kind":"reply"}');
  await settleValidation(env);
  assert.equal(byId(env.view, "publish").disabled, true);
  assert.match(text(byId(env.view, "publish-reason")), /not valid/);
});

test("text that is not valid JSON stops validation and publish and names the problem at the field", async () => {
  const env = await open({}, "assess_situation");
  const before = env.state.validations.length;
  typeBody(env.view, '{"key":"assess_situation",');
  assert.match(text(byId(env.view, "body-error")), /Not valid JSON/);
  assert.equal(byId(env.view, "body-error").hidden, false);
  assert.match(text(env.view), /cannot be validated/);
  assert.equal(byId(env.view, "publish").disabled, true);
  assert.equal(env.state.validations.length, before);
  typeBody(env.view, '{"key":"other","kind":"reply"}');
  assert.match(text(byId(env.view, "body-error")), /step key is the symbol/);
});

test("the entry, the exception handler and maxVisits are editable", async () => {
  const env = await open();
  const entry = byId(env.view, "entry-step");
  entry.value = "execute_tool";
  entry.listeners.get("change")();
  const exception = byId(env.view, "exception-step");
  exception.value = "";
  exception.listeners.get("change")();
  const max = byId(env.view, "max-visits");
  max.value = "13";
  max.listeners.get("input")();
  await settleValidation(env);
  const sent = env.state.validations.at(-1);
  assert.equal(sent.entry, "execute_tool");
  assert.equal(sent.exception, undefined);
  assert.equal(sent.maxVisits, 13);
  max.value = "zero";
  max.listeners.get("input")();
  assert.match(text(byId(env.view, "max-visits-error")), /whole number/);
});

test("publishing sends baseRevision, the working blueprint and the note, clears the draft and leaves for the loop page", async () => {
  const env = await open();
  typeBody(env.view, "Published text.");
  const note = byId(env.view, "draft-note");
  note.value = "tone";
  note.listeners.get("input")();
  await settleValidation(env);
  await publishNow(env);
  assert.equal(env.state.publishes.length, 1);
  const { id, body } = env.state.publishes[0];
  assert.equal(id, 3);
  assert.equal(body.baseRevision, 12);
  assert.equal(body.note, "tone");
  assert.equal(body.blueprint.nodes.find((n) => n.symbol === "assessment_template").body, "Published text.");
  assert.equal(env.store.load(3), null);
  assert.equal(window.location.hash, "#/loops/3");
});

test("a publish answered after the user left clears the draft but does not navigate", async () => {
  let alive = true;
  const env = await open({ live: () => alive });
  typeBody(env.view, "Late.");
  await settleValidation(env);
  let release;
  const gate = new Promise((resolve) => (release = resolve));
  env.client.publish = async (id, body) => {
    env.state.publishes.push({ id, body });
    await gate;
    return { revision: { id: 99 } };
  };
  button(env.view, "Save revision…").click();
  button(env.view, "Publish revision").click();
  await later();
  assert.equal(env.store.load(3) !== null, true, "the draft stays while the request is out");
  assert.match(text(byId(env.view, "publish-reason")), /request is in flight/);
  alive = false;
  release();
  await later();
  assert.equal(env.store.load(3), null);
  assert.equal(window.location.hash, "#/start");
});

test("while a publish is in flight the status says so and the controls are held", async () => {
  const env = await open();
  typeBody(env.view, "Slow.");
  await settleValidation(env);
  let release;
  const gate = new Promise((resolve) => (release = resolve));
  env.client.publish = async () => {
    await gate;
    return {};
  };
  button(env.view, "Save revision…").click();
  button(env.view, "Publish revision").click();
  await later();
  assert.match(text(findAll(env.view, (n) => n.classes.has("validation-status"))[0]), /Publishing… waiting for the server/);
  assert.equal(byId(env.view, "body-edit").disabled, true);
  assert.equal(button(env.view, "Validate").disabled, true);
  release();
  await later();
});

test("a 409 keeps the edits, reapplies them on the new current revision and lists a clash for the user, without publishing again", async () => {
  const theirs = gangolfRevision();
  theirs.blueprint.nodes.find((n) => n.symbol === "assessment_template").body = "Their prompt.";
  theirs.process = { id: 14, name: "r3", hash: "sha256:new" };
  const moved = loopRead(14, [{ revision: 14, name: "r3", basedOn: 12, createdAt: "2026-12-04T10:00:00Z", current: true }]);
  const env = await open({
    publish: async () => {
      throw new ApiError("conflict", 409, "revision_conflict", "moved", { current: 14 });
    },
    loopRead: (state) => (state.publishes.length > 0 ? moved : loopRead()),
    process: (id) => (id === 14 ? theirs : gangolfRevision()),
  });
  typeBody(env.view, "My prompt, edited.");
  const other = byId(env.view, "max-visits");
  other.value = "21";
  other.listeners.get("input")();
  await settleValidation(env);
  await publishNow(env);
  await later();
  assert.equal(env.state.publishes.length, 1, "no automatic retry");
  const stored = env.store.load(3);
  assert.equal(stored.base.id, 14);
  assert.equal(stored.working.maxVisits, 21, "the user's unclashed edit survives");
  assert.equal(stored.conflicts.length, 1);
  assert.equal(bodyOf(stored), "My prompt, edited.", "the user's value stays in the working draft while the clash is open");
  assert.equal(stored.conflicts[0].theirs.body, "Their prompt.");
  assert.equal("mine" in stored.conflicts[0], false);
  assert.match(text(env.view), /Changes that clash \(1\)/);
  assert.match(text(env.view), /Nothing was published/);
  assert.equal(byId(env.view, "publish").disabled, true);
  assert.match(text(byId(env.view, "publish-reason")), /Settle every clash/);
  const mine = findAll(env.view, (n) => n.tag === "pre" && text(n).includes("My prompt, edited."));
  assert.equal(mine.length, 1, "the user's own text is shown beside theirs");
  button(env.view, "Keep mine").click();
  assert.equal(env.store.load(3).working.nodes.find((n) => n.symbol === "assessment_template").body, "My prompt, edited.");
  await settleValidation(env);
  assert.equal(byId(env.view, "publish").disabled, false);
});

test("a 409 where nothing clashes reapplies cleanly and asks for a fresh validation", async () => {
  const theirs = gangolfRevision();
  theirs.blueprint.nodes.find((n) => n.symbol === "response_template").body = "Their other prompt.";
  const moved = loopRead(14, [{ revision: 14, name: "r3", basedOn: 12, createdAt: "2026-12-04T10:00:00Z", current: true }]);
  const env = await open({
    publish: async () => {
      throw new ApiError("conflict", 409, "revision_conflict", "moved", { current: 14 });
    },
    loopRead: (state) => (state.publishes.length > 0 ? moved : loopRead()),
    process: (id) => (id === 14 ? theirs : gangolfRevision()),
  });
  typeBody(env.view, "Mine only.");
  await settleValidation(env);
  await publishNow(env);
  await later();
  assert.equal(env.store.load(3).conflicts.length, 0);
  assert.match(text(env.view), /reapplied on r3/);
  assert.equal(byId(env.view, "publish").disabled, true);
  await settleValidation(env);
  assert.equal(byId(env.view, "publish").disabled, false);
  const working = env.store.load(3).working;
  assert.equal(working.nodes.find((n) => n.symbol === "response_template").body, "Their other prompt.");
  assert.equal(working.nodes.find((n) => n.symbol === "assessment_template").body, "Mine only.");
});

test("a 409 whose new revision cannot be read keeps the draft and says nothing was reapplied", async () => {
  let reads = 0;
  const env = await open({
    publish: async () => {
      throw new ApiError("conflict", 409, "revision_conflict", "moved", { current: 14 });
    },
    loopRead: () => {
      reads += 1;
      if (reads > 1) throw new ApiError("network", 0, "", "network failure");
      return loopRead();
    },
  });
  typeBody(env.view, "Keep me.");
  await settleValidation(env);
  await publishNow(env);
  await later();
  assert.match(text(banner(env.view, "stale")), /could not be read/);
  assert.equal(env.store.load(3).working.nodes.find((n) => n.symbol === "assessment_template").body, "Keep me.");
});

test("a 422 on publish attaches the findings and keeps the draft", async () => {
  const env = await open({
    publish: async () => {
      throw new ApiError("invalid_draft", 422, "", "", {}, { valid: false, lint: [{ symbol: "assess_situation", code: "self_edge", message: "an edge may not connect a node to itself" }], warnings: [] });
    },
  });
  typeBody(env.view, "Refused.");
  await settleValidation(env);
  await publishNow(env);
  await later();
  assert.match(text(env.view), /refused the draft as not valid/);
  assert.match(text(env.view), /self_edge/);
  assert.equal(env.store.load(3).working.nodes.find((n) => n.symbol === "assessment_template").body, "Refused.");
  assert.equal(window.location.hash, "#/start");
});

test("a failed publication names the node ids it left behind, keeps the draft and allows a deliberate retry", async () => {
  const env = await open({
    publish: async () => {
      throw new ApiError("publication_failed", 502, "publication_incomplete", "the publication stopped before it was complete", { allocated: [641, 642] });
    },
  });
  typeBody(env.view, "Half.");
  await settleValidation(env);
  await publishNow(env);
  await later();
  const failure = text(banner(env.view, "failure"));
  assert.match(failure, /loop is unchanged/);
  assert.match(failure, /641, 642/);
  assert.equal(env.store.load(3) !== null, true);
  assert.equal(byId(env.view, "publish").disabled, false);
  assert.equal(window.location.hash, "#/start");
});

test("a lost answer marks the outcome unknown, re-reads the loop and says when the publish probably landed", async () => {
  const env = await open({
    publish: async () => {
      throw new ApiError("network", 0, "", "network failure");
    },
    loopRead: (state) => (state.publishes.length > 0 ? loopRead(12, [{ revision: 13, name: "r3", basedOn: 12, createdAt: new Date().toISOString(), current: false }]) : loopRead()),
  });
  typeBody(env.view, "Maybe.");
  await settleValidation(env);
  await publishNow(env);
  await later();
  assert.match(text(banner(env.view, "landed")), /probably landed as r3/);
  assert.equal(env.store.load(3) !== null, true, "the draft is kept until the user discards it");
  assert.equal(byId(env.view, "publish").disabled, true);
});

test("a lost answer with no new revision shows the unknown outcome with a way to check again", async () => {
  const env = await open({
    publish: async () => {
      throw new ApiError("network", 0, "", "network failure");
    },
  });
  typeBody(env.view, "Unsure.");
  await settleValidation(env);
  await publishNow(env);
  await later();
  assert.match(text(banner(env.view, "unknown")), /Outcome unknown/);
  assert.equal(env.store.load(3).outcomeUnknown !== null, true);
  assert.equal(env.state.publishes.length, 1, "never retried automatically");
  assert.ok(button(env.view, "Check again"));
});

test("a rejected token ends the view through fail and keeps the draft", async () => {
  const env = await open({
    publish: async () => {
      throw new ApiError("unauthorized", 401, "", "");
    },
  });
  typeBody(env.view, "Token.");
  await settleValidation(env);
  await publishNow(env);
  assert.equal(env.failures.length, 1);
  assert.equal(env.store.load(3).working.nodes.find((n) => n.symbol === "assessment_template").body, "Token.");
});

test("a reload resumes the draft with its edits, and a changed loop is flagged before any publish", async () => {
  const first = await open();
  typeBody(first.view, "Survives.");
  const moved = loopRead(14, [{ revision: 14, name: "r3", basedOn: 12, createdAt: "2026-12-04T10:00:00Z", current: true }]);
  const view = await editorView({ ...first.context, client: { ...first.client, loop: async () => moved } }, { name: "edit", id: "3", select: "assessment_template" });
  await later();
  assert.equal(byId(view, "body-edit").value, "Survives.");
  assert.match(text(banner(view, "stale")), /no longer its current revision/);
  assert.equal(byId(view, "publish").disabled, true);
  assert.ok(button(view, "Reapply my changes onto the current revision"));
});

test("a refused storage write shows a persistent notice and offers the download", async () => {
  reset();
  const env = setup();
  env.context.store = createDraftStore({ getItem: () => null, setItem: () => { throw new Error("quota"); }, removeItem: () => {}, length: 0, key: () => null });
  const view = await editorView(env.context, { name: "edit", id: "3", select: "assessment_template" });
  await later();
  typeBody(view, "Only in memory.");
  assert.match(text(banner(view, "storage")), /kept only in this page; do not reload/);
  button(banner(view, "storage"), "Download draft").click();
  assert.equal(env.downloads.length, 1);
  assert.match(env.downloads[0].content, /Only in memory\./);
});

test("the download carries the working blueprint and falls back to selectable text when the browser refuses", async () => {
  const env = await open();
  typeBody(env.view, "Export me.");
  button(env.view, "Download draft").click();
  assert.equal(env.downloads[0].name, "loop-3-draft.json");
  assert.equal(JSON.parse(env.downloads[0].content).nodes.find((n) => n.symbol === "assessment_template").body, "Export me.");
  const blocked = await editorView({ ...env.context, download: () => { throw new Error("blocked"); } }, { name: "edit", id: "3", select: "" });
  await later();
  button(blocked, "Download draft").click();
  assert.match(text(blocked), /Copy this JSON instead/);
  assert.match(findAll(blocked, (n) => n.getAttribute("data-json") === "1")[0].value, /Export me\./);
});

test("discarding asks first, names what is lost and clears the draft only on confirmation", async () => {
  const env = await open();
  typeBody(env.view, "Gone.");
  button(env.view, "Discard draft").click();
  assert.match(text(env.view), /You will lose 1 change\./);
  assert.equal(env.store.load(3) !== null, true);
  button(env.view, "Keep the draft").click();
  assert.equal(env.store.load(3) !== null, true);
  button(env.view, "Discard draft").click();
  button(env.view, "Discard draft").click();
  assert.equal(env.store.load(3), null);
});

test("a transition edit moves the edge, reaches validation and a bad predicate is held at its field", async () => {
  const env = await open({}, "assess_situation");
  const to = byId(env.view, "row-0-to");
  const before = to.value;
  to.value = "return_draft";
  to.listeners.get("change")();
  await settleValidation(env);
  const edges = env.state.validations.at(-1).edges.filter((e) => e.from === "assess_situation" && !e.role);
  assert.equal(edges[0].to, "return_draft");
  assert.notEqual(before, "return_draft");
  const when = byId(env.view, "row-0-when");
  when.value = "{nope";
  when.listeners.get("input")();
  assert.match(text(byId(env.view, "row-0-when-error")), /Not valid JSON/);
  assert.match(text(env.view), /cannot be validated/);
});

test("the loops list and the loop page show an unsaved draft with Resume, and discarding it needs a confirmation", async () => {
  const env = await open();
  typeBody(env.view, "Pending.");
  const page = await loopView({ client: env.client, fail: () => {}, store: env.store }, { name: "loop", id: "3" });
  assert.match(text(page), /Unsaved draft based on r2/);
  assert.match(text(page), /1 change\./);
  assert.equal(findAll(page, (n) => n.tag === "a" && n.getAttribute("href") === "#/loops/3/edit" && text(n) === "Resume").length, 1);
  button(page, "Discard").click();
  assert.match(text(page), /You will lose 1 change/);
  assert.equal(env.store.load(3) !== null, true);
  button(page, "Discard draft").click();
  assert.equal(env.store.load(3), null);
  const list = await loopsView({ client: { loops: async () => ({ loops: [{ id: 3, name: "Gangolf chat", description: "", current: { id: 12, name: "r2" }, revisions: 2, changedAt: "2026-12-03T10:00:00Z" }] }) }, fail: () => {}, store: env.store });
  assert.doesNotMatch(text(list), /Unsaved draft/);
});

test("the loop page offers Edit only when the current revision is a loadable version 2", async () => {
  const env = await open();
  const ok = await loopView({ client: env.client, fail: () => {}, store: env.store }, { name: "loop", id: "3" });
  assert.equal(findAll(ok, (n) => n.tag === "a" && text(n) === "Edit this loop").length, 1);
  const v1 = gangolfRevision();
  v1.blueprint.version = 1;
  const old = await loopView({ client: { ...env.client, process: async () => v1 }, fail: () => {}, store: env.store }, { name: "loop", id: "3" });
  assert.equal(findAll(old, (n) => n.tag === "a" && text(n) === "Edit this loop").length, 0);
  assert.match(text(old), /version 1/);
  const view = await editorView({ ...env.context, store: createDraftStore(memoryStorage()), client: { ...env.client, process: async () => v1 } }, { name: "edit", id: "3", select: "" });
  assert.match(text(view), /This loop cannot be edited/);
});

test("a revision another tab published before the attempt is not claimed as the outcome of a lost publish", async () => {
  const env = await open({
    publish: async () => {
      throw new ApiError("network", 0, "", "network failure");
    },
    loopRead: () => loopRead(12, [{ revision: 13, name: "r3", basedOn: 12, createdAt: "2026-12-04T10:00:00Z", current: false }]),
  });
  typeBody(env.view, "Maybe.");
  await settleValidation(env);
  await publishNow(env);
  await later();
  assert.equal(env.state.publishes.length, 1, "the attempt happened");
  assert.match(text(banner(env.view, "unknown")), /Outcome unknown/);
  assert.equal(banner(env.view, "landed"), undefined);
  assert.equal(env.store.load(3).outcomeUnknown !== null, true);
});

test("the editor of a loop on an instance without loops shows the inline notice, not an error", async () => {
  reset();
  const env = setup({ loopRead: () => { throw new ApiError("loops_unavailable", 503, "loops_unavailable", "m"); } });
  const view = await editorView(env.context, { name: "edit", id: "3", select: "" });
  assert.match(text(view), /Loops are not configured/);
  assert.equal(findAll(view, (n) => n.tag === "a" && n.getAttribute("href") === "#/processes").length, 1);
  assert.equal(env.failures.length, 0);
});

const conflictOver = () => {
  const theirs = gangolfRevision();
  theirs.blueprint.nodes.find((n) => n.symbol === "assessment_template").body = "Their prompt.";
  theirs.process = { id: 14, name: "r3", hash: "sha256:new" };
  const moved = loopRead(14, [{ revision: 14, name: "r3", basedOn: 12, createdAt: "2026-12-04T10:00:00Z", current: true }]);
  return { theirs, moved };
};

async function clashed() {
  const { theirs, moved } = conflictOver();
  const env = await open({
    publish: async () => {
      throw new ApiError("conflict", 409, "revision_conflict", "moved", { current: 14 });
    },
    loopRead: (state) => (state.publishes.length > 0 ? moved : loopRead()),
    process: (id) => (id === 14 ? theirs : gangolfRevision()),
  });
  typeBody(env.view, "My prompt, edited.");
  await settleValidation(env);
  await publishNow(env);
  await later();
  return { env, theirs, moved };
}

test("a clash left unsettled survives a second reapply after the loop moved again and is offered again", async () => {
  const { env, theirs } = await clashed();
  assert.equal(env.store.load(3).conflicts.length, 1);
  const newest = gangolfRevision();
  newest.blueprint.nodes.find((n) => n.symbol === "assessment_template").body = "Their prompt.";
  newest.blueprint.maxVisits = 77;
  newest.process = { id: 15, name: "r4", hash: "sha256:newest" };
  const again = loopRead(15, [{ revision: 14, name: "r3", basedOn: 12, createdAt: "2026-12-04T10:00:00Z", current: false }, { revision: 15, name: "r4", basedOn: 14, createdAt: "2026-12-05T10:00:00Z", current: true }]);
  const client = { ...env.client, loop: async () => again, process: async (id) => (id === 15 ? newest : id === 14 ? theirs : gangolfRevision()) };
  const view = await editorView({ ...env.context, client }, { name: "edit", id: "3", select: "assessment_template" });
  await later();
  assert.match(text(banner(view, "stale")), /no longer its current revision/);
  button(view, "Reapply my changes onto the current revision").click();
  await later();
  const stored = env.store.load(3);
  assert.equal(stored.base.id, 15);
  assert.equal(stored.working.maxVisits, 77, "their unrelated change came along");
  assert.equal(stored.conflicts.length, 1, "the clash did not vanish");
  assert.equal(bodyOf(stored), "My prompt, edited.");
  assert.match(text(view), /Changes that clash \(1\)/);
  assert.match(text(byId(view, "publish-reason")), /Settle every clash/);
  button(view, "Keep mine").click();
  assert.equal(env.store.load(3).working.nodes.find((n) => n.symbol === "assessment_template").body, "My prompt, edited.");
});

test("a draft whose only change clashes with an empty note stays a draft, is resumed with its clash and names it on discard", async () => {
  const { env } = await clashed();
  const stored = env.store.load(3);
  assert.equal(stored.note, "");
  assert.equal(stored.conflicts.length, 1);
  assert.equal(bodyOf(stored), "My prompt, edited.", "the user's value is what the draft holds");
  const page = await loopView({ client: env.client, fail: () => {}, store: env.store }, { name: "loop", id: "3" });
  assert.match(text(page), /Unsaved draft based on r3/);
  assert.match(text(page), /1 change\./);
  const view = await editorView({ ...env.context, client: { ...env.client, loop: async () => conflictOver().moved } }, { name: "edit", id: "3", select: "" });
  await later();
  assert.match(text(view), /Changes that clash \(1\)/);
  button(view, "Discard draft").click();
  assert.match(text(view), /You will lose 1 change\./);
});

async function leftAndBack(whenLeft) {
  const { theirs, moved } = conflictOver();
  let alive = true;
  let release;
  const gate = new Promise((resolve) => (release = resolve));
  const reads = [];
  const env = await open({
    live: () => alive,
    publish: async () => {
      if (whenLeft === "publish") await gate;
      throw new ApiError("conflict", 409, "revision_conflict", "moved", { current: 14 });
    },
    loopRead: (state) => (state.publishes.length > 0 ? moved : loopRead()),
    process: async (id) => {
      reads.push(id);
      if (id === 14 && whenLeft === "reapply") await gate;
      return id === 14 ? theirs : gangolfRevision();
    },
  });
  typeBody(env.view, "First view.");
  await settleValidation(env);
  await publishNow(env);
  alive = false;
  const second = await editorView({ ...env.context, live: () => true }, { name: "edit", id: "3", select: "assessment_template" });
  await later();
  typeBody(second, "Second view.");
  release();
  await later();
  return { env, reads };
}


test("a 409 answered after the user left and came back does not reapply or overwrite the newer view's draft", async () => {
  const { env, reads } = await leftAndBack("publish");
  assert.equal(env.state.publishes.length, 1, "the request was out");
  const stored = env.store.load(3);
  assert.equal(stored.base.id, 12, "no reapply was stored by the view that was left");
  assert.equal(stored.conflicts.length, 0);
  assert.equal(bodyOf(stored), "Second view.");
  assert.equal(reads.includes(14), false, "the left view did not even read the new revision");
});

test("a reapply still reading when the user left and came back does not overwrite the newer view's draft", async () => {
  const { env, reads } = await leftAndBack("reapply");
  assert.equal(reads.includes(14), true, "the reapply was under way");
  const stored = env.store.load(3);
  assert.equal(stored.base.id, 12);
  assert.equal(stored.conflicts.length, 0);
  assert.equal(bodyOf(stored), "Second view.");
});

const input = (view, id, value) => {
  const field = byId(view, id);
  field.value = value;
  field.listeners.get(field.tag === "select" ? "change" : "input")();
  return field;
};
const statusOf = (view) => text(findAll(view, (n) => n.classes.has("validation-status"))[0]);
const focused = () => document.activeElement;

function assertHeadingRevealedWithoutFocusScroll() {
  const heading = focused();
  assert.equal(heading.tag, "h2", "scenario: focus is on a detail heading");
  assert.deepEqual(heading.focusOptions, { preventScroll: true }, "focus does not scroll on its own, so a visible heading stays put");
  assert.deepEqual(globalThis.scrolled.filter(([node]) => node === heading).at(-1), [heading, { block: "nearest" }], "the heading is brought into view by the least scroll");
}

test("the header says in words that the draft is unsaved, with the change count and its base", async () => {
  const env = await open();
  typeBody(env.view, "Edited.");
  assert.match(text(findAll(env.view, (n) => n.classes.has("title-row"))[0]), /Unsaved draft · 1 change · based on r2/);
  input(env.view, "max-visits", "9");
  assert.match(text(findAll(env.view, (n) => n.classes.has("title-row"))[0]), /Unsaved draft · 2 changes · based on r2/);
});

test("a step whose transition changed carries an edited mark and says so to a screen reader", async () => {
  const env = await open({}, "assess_situation");
  input(env.view, "row-0-to", "return_draft");
  const step = findAll(env.view, (n) => n.getAttribute("data-symbol") === "assess_situation" && n.classes.has("node"))[0];
  assert.equal(step.classes.has("edited"), true);
  assert.match(step.getAttribute("aria-label"), /edited/);
  assert.equal(findAll(step, (n) => n.classes.has("edited-tag") && text(n).includes("edited")).length, 1);
  const other = findAll(env.view, (n) => n.getAttribute("data-symbol") === "execute_tool" && n.classes.has("node"))[0];
  assert.equal(other.classes.has("edited"), false);
  assert.match(text(findAll(env.view, (n) => n.tag === "h2" && n.getAttribute("tabindex") === "-1" && text(n).includes("assess_situation"))[0]), /edited/);
});

test("the pending status reads as pending, and a rejection the page cannot place says why in one sentence instead of counting zero findings", async () => {
  const env = await open({ validate: async () => ({ valid: false, lint: [], warnings: [], error: { code: "invalid_definition", message: "invalid directed transition" } }) });
  assert.match(statusOf(env.view), /the server rejects this draft \(invalid directed transition\)/);
  assert.doesNotMatch(statusOf(env.view), /0 findings/);
  typeBody(env.view, "Again.");
  assert.match(statusOf(env.view), /Checking your latest change…/);
  assert.doesNotMatch(statusOf(env.view), /Out of date/);
});

test("a loader rejection about unreachable steps names them and links to their boxes", async () => {
  const env = await open({ validate: async () => ({ valid: false, lint: [], warnings: [], error: { code: "invalid_definition", message: "unreachable member step" } }) }, "check_draft");
  input(env.view, "row-1-to", "check_repair");
  await settleValidation(env);
  const banner = findAll(env.view, (n) => n.classes.has("loader-banner"))[0];
  assert.match(text(banner), /not reachable from the entry: .*repair_response/);
  const link = findAll(banner, (n) => n.tag === "button" && text(n) === "repair_response")[0];
  link.click();
  assert.equal(findAll(env.view, (n) => n.tag === "h2" && text(n).startsWith("repair_response")).length, 1);
  assert.equal(focused().tag, "h2", "focus goes to the detail heading");
  assert.equal(text(focused()).startsWith("repair_response"), true);
  assertHeadingRevealedWithoutFocusScroll();
});

test("the findings and the loader verdict sit below the editing area, so a result cannot push the edited field down", async () => {
  const env = await open({ validate: async () => ({ valid: false, lint: [{ symbol: "assess_situation", code: "self_edge", message: "x" }], warnings: [], error: { code: "c", message: "m" } }) });
  const layoutAt = env.view.children.findIndex((n) => n.classes.has("process-layout"));
  const findingsAt = env.view.children.findIndex((n) => n.all((c) => c.classes.has("loader-banner")).length > 0);
  assert.equal(layoutAt >= 0 && findingsAt > layoutAt, true);
  const panelRows = findAll(env.view, (n) => n.classes.has("row-finding"));
  assert.equal(panelRows.length, 0, "scenario: the selected member has no transition rows");
});

function withCode(symbol) {
  const revision = gangolfRevision();
  revision.blueprint.nodes.push({ symbol: "code_of", type: "process-step-code", name: "code_of", body: "def run(): pass" });
  revision.blueprint.edges.push({ from: "code_of", to: symbol, role: "code" });
  return revision;
}

const modesOf = (view, id) => findAll(byId(view, id), (n) => n.tag === "option").map((n) => n.getAttribute("value"));

test("a step without code offers the default and a condition, and a condition is checked where it is typed", async () => {
  const env = await open({}, "check_draft");
  assert.deepEqual(modesOf(env.view, "row-1-mode"), ["default", "when"]);
  assert.equal(findAll(byId(env.view, "row-0-mode"), (n) => n.tag === "option" && n.getAttribute("value") === "default")[0].disabled, true, "the step already has a default");
  input(env.view, "row-1-mode", "when");
  assert.match(text(byId(env.view, "row-1-when-error")), /Enter a condition/);
  assert.equal(byId(env.view, "publish").disabled, true);
  input(env.view, "row-1-when", '{"path":"reply","equals":"ACCEPT"}');
  await settleValidation(env);
  const edge = env.state.validations.at(-1).edges.find((e) => e.from === "check_draft" && e.to === "repair_response");
  assert.deepEqual({ name: edge.name, when: edge.when, default: edge.default }, { name: undefined, when: { path: "reply", equals: "ACCEPT" }, default: undefined });
  input(env.view, "row-1-mode", "default");
  assert.equal(byId(env.view, "row-1-when"), undefined, "the condition input leaves with its mode");
});

test("a step with code offers the default and a name, and a name is checked where it is typed", async () => {
  const env = await open({ revision: withCode("execute_tool") }, "execute_tool");
  assert.deepEqual(modesOf(env.view, "row-0-mode"), ["default", "name"]);
  input(env.view, "row-0-mode", "name");
  assert.match(text(byId(env.view, "row-0-name-error")), /Enter a name/);
  assert.equal(byId(env.view, "publish").disabled, true);
  input(env.view, "row-0-name", "2fast");
  assert.match(text(byId(env.view, "row-0-name-error")), /starts with a letter/);
  input(env.view, "row-0-name", "accept");
  assert.equal(text(byId(env.view, "row-0-name-error")), "");
  await settleValidation(env);
  const edge = env.state.validations.at(-1).edges.find((e) => e.from === "execute_tool" && e.to === "refresh_context");
  assert.deepEqual({ name: edge.name, when: edge.when, default: edge.default }, { name: "accept", when: undefined, default: undefined });
});

test("a transition added to a step with code and a default starts as a name that must be given", async () => {
  const env = await open({ revision: withCode("execute_tool") }, "execute_tool");
  button(env.view, "Add connection").click();
  assert.deepEqual(modesOf(env.view, "row-1-mode"), ["default", "name"]);
  assert.equal(byId(env.view, "row-1-mode").value, "name");
  assert.match(text(byId(env.view, "row-1-name-error")), /Enter a name/);
  assert.equal(byId(env.view, "validate").disabled, true);
});

test("a transition added to a step that has a default starts as a condition that must be given before the draft validates", async () => {
  const env = await open({}, "check_draft");
  button(env.view, "Add connection").click();
  assert.match(text(byId(env.view, "row-2-when-error")), /Enter a condition/);
  assert.equal(byId(env.view, "validate").disabled, true);
  const before = env.state.validations.length;
  input(env.view, "row-2-when", '{"path":"x","equals":1}');
  await settleValidation(env);
  assert.equal(env.state.validations.length, before + 1);
  button(env.view, "Remove").click();
});

test("max visits has no upper bound, names the catalogue's default, and refuses a value below one at the field, with the reason", async () => {
  const env = await open();
  assert.match(text(env.view), /Max visits \(at least 1\)/);
  assert.match(text(env.view), /the engine then allows 40/);
  for (const [value, reason] of [["0", /0 is below the lowest allowed value, 1/], ["-4", /-4 is below the lowest allowed value, 1/]]) {
    input(env.view, "max-visits", value);
    assert.match(text(byId(env.view, "max-visits-error")), reason);
    assert.equal(byId(env.view, "max-visits-error").hidden, false);
  }
  input(env.view, "max-visits", "70");
  assert.equal(byId(env.view, "max-visits-error").hidden, true);
  await settleValidation(env);
  assert.equal(env.state.validations.at(-1).maxVisits, 70);
});

test("activating a member chip keeps focus in the newly shown member, and Escape closes each confirmation and returns focus to its trigger", async () => {
  const env = await open({}, "assess_situation");
  const chip = findAll(env.view, (n) => n.tag === "button" && n.getAttribute("data-symbol") === "assessment_template")[0];
  chip.click();
  assert.equal(focused().tag, "h2");
  assert.equal(text(focused()), "assessment_template");
  assertHeadingRevealedWithoutFocusScroll();
  typeBody(env.view, "Escape me.");
  await settleValidation(env);
  button(env.view, "Save revision…").click();
  assert.ok(button(env.view, "Publish revision"));
  env.view.press("Escape");
  assert.equal(button(env.view, "Publish revision"), undefined);
  assert.equal(focused(), byId(env.view, "publish"));
  button(env.view, "Discard draft").click();
  assert.match(text(env.view), /You will lose/);
  env.view.press("Escape");
  assert.doesNotMatch(text(env.view), /You will lose/);
  assert.equal(focused(), byId(env.view, "discard"));
  assert.equal(env.store.load(3) !== null, true);
});

test("Escape on the loop page's discard confirmation keeps the draft and returns focus to Discard", async () => {
  const env = await open();
  typeBody(env.view, "Keep.");
  const page = await loopView({ client: env.client, fail: () => {}, store: env.store }, { name: "loop", id: "3" });
  button(page, "Discard").click();
  assert.match(text(page), /You will lose/);
  findAll(page, (n) => n.classes.has("draft-note"))[0].press("Escape");
  assert.doesNotMatch(text(page), /You will lose/);
  assert.equal(text(focused()), "Discard");
  assert.equal(env.store.load(3) !== null, true);
});

test("Ctrl+Enter from the prompt jumps to Publish when it is allowed and to Validate when it is not", async () => {
  const env = await open();
  env.view.listeners.get("keydown")({ key: "Enter", ctrlKey: true, preventDefault() {} });
  assert.equal(focused(), byId(env.view, "validate"));
  typeBody(env.view, "Go.");
  await settleValidation(env);
  env.view.listeners.get("keydown")({ key: "Enter", ctrlKey: true, preventDefault() {} });
  assert.equal(focused(), byId(env.view, "publish"));
});

test("a successful publish leaves a message naming the new revision for the loop page, which shows it as success", async () => {
  const flash = createFlash();
  const env = await open({ flash, publish: async () => ({ revision: { id: 99, name: "Gangolf chat · r4" } }) });
  typeBody(env.view, "Shipped.");
  await settleValidation(env);
  await publishNow(env);
  assert.equal(flash.peek(3), "Published as Gangolf chat · r4.");
  const page = await loopView({ client: env.client, fail: () => {}, store: env.store, flash }, { name: "loop", id: "3" });
  const success = findAll(page, (n) => n.classes.has("success") && text(n).includes("Published as Gangolf chat · r4."))[0];
  assert.ok(success);
  assert.equal(flash.peek(3), "", "the message is shown once");
});

test("a publish answered after the user left leaves no message for a later visit", async () => {
  const flash = createFlash();
  let alive = true;
  const env = await open({ flash, live: () => alive });
  typeBody(env.view, "Late.");
  await settleValidation(env);
  let release;
  const gate = new Promise((resolve) => (release = resolve));
  env.client.publish = async () => {
    await gate;
    return { revision: { id: 99, name: "r4" } };
  };
  button(env.view, "Save revision…").click();
  button(env.view, "Publish revision").click();
  await later();
  alive = false;
  release();
  await later();
  assert.equal(env.store.load(3), null, "the publish did happen");
  assert.equal(flash.peek(3), "");
});

test("each Check again reports its own result with its time: unreachable, nothing landed, then landed", async () => {
  let reachable = false;
  let landed = false;
  let tick = 0;
  const env = await open({
    now: () => new Date(2026, 11, 9, 14, 3, (tick += 1)),
    publish: async () => {
      throw new ApiError("network", 0, "", "network failure");
    },
    loopRead: (state) => {
      if (state.publishes.length === 0) return loopRead();
      if (!reachable) throw new ApiError("network", 0, "", "network failure");
      return landed ? loopRead(12, [{ revision: 13, name: "r3", basedOn: 12, createdAt: new Date(2026, 11, 9, 14, 10).toISOString(), current: false }]) : loopRead();
    },
  });
  typeBody(env.view, "Maybe.");
  await settleValidation(env);
  await publishNow(env);
  await later();
  const first = text(banner(env.view, "unknown"));
  assert.match(first, /The server cannot be reached/);
  assert.doesNotMatch(first, /no new revision/);
  assert.match(first, /Publishing again is safe/);
  button(env.view, "Check again").click();
  await later();
  const second = text(banner(env.view, "unknown"));
  assert.match(second, /cannot be reached/);
  assert.notEqual(second, first, "a second press shows its own time");
  reachable = true;
  button(env.view, "Check again").click();
  await later();
  const third = text(banner(env.view, "unknown"));
  assert.match(third, /Checked at .*: no new revision has appeared/);
  assert.doesNotMatch(third, /cannot be reached/);
  landed = true;
  button(env.view, "Check again").click();
  await later();
  assert.match(text(banner(env.view, "landed")), /probably landed as r3/);
});

test("the server's words in a failed publication read as their own sentence, and a long list of left-behind ids is collapsed", async () => {
  const ids = Array.from({ length: 21 }, (_, i) => 600 + i);
  const env = await open({
    publish: async () => {
      throw new ApiError("publication_failed", 502, "publication_incomplete", "the publication stopped before it was complete", { allocated: ids });
    },
  });
  typeBody(env.view, "Half.");
  await settleValidation(env);
  await publishNow(env);
  await later();
  const failure = banner(env.view, "failure");
  assert.match(text(failure), /try again\. The publication stopped before it was complete\./);
  const details = findAll(failure, (n) => n.tag === "details");
  assert.equal(details.length, 1);
  assert.match(text(details[0]), /\(21\)/);
  assert.match(text(details[0]), /600, 601/);
});

test("the publish confirmation shows the note that will be stored, or says there is none", async () => {
  const env = await open();
  typeBody(env.view, "Noted.");
  await settleValidation(env);
  button(env.view, "Save revision…").click();
  assert.match(text(findAll(env.view, (n) => n.classes.has("confirm-publish"))[0]), /Note: No note/);
  env.view.press("Escape");
  input(env.view, "draft-note", "tone fix");
  button(env.view, "Save revision…").click();
  assert.match(text(findAll(env.view, (n) => n.classes.has("confirm-publish"))[0]), /Note: tone fix/);
});

test("a clash shows only what differs, marked by whose it is, with the first difference near the top of its list", async () => {
  const lines = (tail) => `${Array.from({ length: 24 }, (_, i) => `line ${i + 1}`).join("\n")}\n${tail}`;
  const base = gangolfRevision();
  base.blueprint.nodes.find((n) => n.symbol === "assessment_template").body = lines("end");
  const theirs = gangolfRevision();
  theirs.blueprint.nodes.find((n) => n.symbol === "assessment_template").body = lines("their paragraph");
  theirs.process = { id: 14, name: "r3", hash: "sha256:new" };
  const moved = loopRead(14, [{ revision: 14, name: "r3", basedOn: 12, createdAt: "2026-12-04T10:00:00Z", current: true }]);
  const env = await open({
    revision: base,
    publish: async () => {
      throw new ApiError("conflict", 409, "revision_conflict", "moved", { current: 14 });
    },
    loopRead: (state) => (state.publishes.length > 0 ? moved : loopRead()),
    process: (id) => (id === 14 ? theirs : base),
  });
  typeBody(env.view, lines("my paragraph"));
  await settleValidation(env);
  await publishNow(env);
  await later();
  const rows = findAll(env.view, (n) => n.tag === "li" && n.classes.has("diff-gap") || n.classes.has("diff-line"));
  assert.equal(rows.length <= 8, true, `a 25-line text shows ${rows.length} rows`);
  const firstChanged = rows.findIndex((n) => n.classes.has("diff-line") && !n.classes.has("same"));
  assert.equal(firstChanged >= 0 && firstChanged <= 2, true, "the first difference is at the top");
  const gutters = rows.map((n) => text(findAll(n, (c) => c.classes.has("gutter"))[0] || { textContent: "" }));
  assert.equal(gutters.includes("you +") && gutters.includes("they +") && gutters.includes("both −"), true, "added by you, added by them, and the line both replaced");
  assert.match(text(rows[0]), /unchanged/);
});

test("after a choice the header, the banner and the panel agree, and focus moves to the next clash, then to the summary", async () => {
  const { env } = await (async () => {
    const theirs = gangolfRevision();
    theirs.blueprint.nodes.find((n) => n.symbol === "assessment_template").body = "Their A.";
    theirs.blueprint.nodes.find((n) => n.symbol === "response_template").body = "Their B.";
    theirs.process = { id: 14, name: "r3", hash: "sha256:new" };
    const moved = loopRead(14, [{ revision: 14, name: "r3", basedOn: 12, createdAt: "2026-12-04T10:00:00Z", current: true }]);
    const e = await open({
      publish: async () => {
        throw new ApiError("conflict", 409, "revision_conflict", "moved", { current: 14 });
      },
      loopRead: (state) => (state.publishes.length > 0 ? moved : loopRead()),
      process: (id) => (id === 14 ? theirs : gangolfRevision()),
    });
    typeBody(e.view, "Mine A.");
    const chip = findAll(e.view, (n) => n.tag === "button" && n.getAttribute("data-symbol") === "response_template")[0];
    chip.click();
    typeBody(e.view, "Mine B.");
    await settleValidation(e);
    await publishNow(e);
    await later();
    return { env: e };
  })();
  assert.match(text(findAll(env.view, (n) => n.classes.has("title-row"))[0]), /based on r3/);
  assert.match(text(banner(env.view, "notice")), /2 of 2 changes clash/);
  button(env.view, "Keep mine").click();
  assert.match(text(banner(env.view, "notice")), /1 of 2 changes clash with it and needs your choice/);
  assert.equal(text(focused()).startsWith("node "), true, "focus is on the next undecided clash");
  assert.equal(focused().tag, "h3");
  findAll(env.view, (n) => n.tag === "button" && text(n) === "Keep theirs")[0].click();
  assert.doesNotMatch(text(banner(env.view, "notice")), /needs your choice|need your choice/);
  assert.match(text(banner(env.view, "notice")), /Every clash is settled/);
  assert.equal(focused().getAttribute("id"), "conflicts-summary");
  assert.match(text(findAll(env.view, (n) => n.classes.has("title-row"))[0]), /based on r3/);
});

test("a value typed into a clashed key after the clash opened survives the next reapply, and the clash stays open against the true base", async () => {
  const { env, theirs } = await clashed();
  typeBody(env.view, "Third, typed after the clash.");
  assert.equal(findAll(env.view, (n) => n.tag === "pre" && text(n).includes("Third, typed after the clash.")).length >= 1, true, "the Your change side is live");
  const newest = gangolfRevision();
  newest.blueprint.nodes.find((n) => n.symbol === "assessment_template").body = "Their prompt.";
  newest.blueprint.maxVisits = 5;
  newest.process = { id: 15, name: "r4", hash: "sha256:newest" };
  const again = loopRead(15, [{ revision: 14, name: "r3", basedOn: 12, createdAt: "2026-12-04T10:00:00Z", current: false }, { revision: 15, name: "r4", basedOn: 14, createdAt: "2026-12-05T10:00:00Z", current: true }]);
  const client = { ...env.client, loop: async () => again, process: async (id) => (id === 15 ? newest : id === 14 ? theirs : gangolfRevision()) };
  const view = await editorView({ ...env.context, client }, { name: "edit", id: "3", select: "" });
  await later();
  button(view, "Reapply my changes onto the current revision").click();
  await later();
  const stored = env.store.load(3);
  assert.equal(bodyOf(stored), "Third, typed after the clash.");
  assert.equal(stored.conflicts.length, 1);
  assert.equal(stored.conflicts[0].theirsRevision.name, "r4");
  assert.equal(stored.working.maxVisits, 5);
});

test("keeping mine after a later edit keeps that edit; keeping theirs takes their text without asking", async () => {
  const { env } = await clashed();
  typeBody(env.view, "Later edit.");
  button(env.view, "Use this result").click();
  assert.equal(bodyOf(env.store.load(3)), "Later edit.");
  assert.equal(env.store.load(3).conflicts[0].choice, "mine");
  button(env.view, "Decide again").click();
  button(env.view, "Keep theirs").click();
  assert.equal(bodyOf(env.store.load(3)), "Their prompt.");
  assert.equal(env.store.load(3).conflicts[0].choice, "theirs");
});

test("a clash kept as mine is not raised again when the loop moves on", async () => {
  const { env, theirs } = await clashed();
  button(env.view, "Keep mine").click();
  const newest = gangolfRevision();
  newest.blueprint.nodes.find((n) => n.symbol === "assessment_template").body = "Their prompt.";
  newest.blueprint.maxVisits = 5;
  newest.process = { id: 15, name: "r4", hash: "sha256:newest" };
  const again = loopRead(15, [{ revision: 14, name: "r3", basedOn: 12, createdAt: "2026-12-04T10:00:00Z", current: false }, { revision: 15, name: "r4", basedOn: 14, createdAt: "2026-12-05T10:00:00Z", current: true }]);
  const client = { ...env.client, loop: async () => again, process: async (id) => (id === 15 ? newest : id === 14 ? theirs : gangolfRevision()) };
  const view = await editorView({ ...env.context, client }, { name: "edit", id: "3", select: "" });
  await later();
  button(view, "Reapply my changes onto the current revision").click();
  await later();
  assert.equal(env.store.load(3).conflicts.length, 0);
  assert.equal(bodyOf(env.store.load(3)), "My prompt, edited.");
});

test("Combine both writes the user's lines first and then theirs, leaves the clash open, and Keep mine afterwards keeps the combined text", async () => {
  const lines = (tail) => `first\nsecond\n${tail}`;
  const base = gangolfRevision();
  base.blueprint.nodes.find((n) => n.symbol === "assessment_template").body = "first\nsecond";
  const theirs = gangolfRevision();
  theirs.blueprint.nodes.find((n) => n.symbol === "assessment_template").body = lines("their paragraph");
  theirs.process = { id: 14, name: "r3", hash: "sha256:new" };
  const moved = loopRead(14, [{ revision: 14, name: "r3", basedOn: 12, createdAt: "2026-12-04T10:00:00Z", current: true }]);
  const env = await open({ revision: base, publish: async () => { throw new ApiError("conflict", 409, "revision_conflict", "moved", { current: 14 }); }, loopRead: (state) => (state.publishes.length > 0 ? moved : loopRead()), process: (id) => (id === 14 ? theirs : base) });
  typeBody(env.view, lines("my paragraph"));
  await settleValidation(env);
  await publishNow(env);
  await later();
  button(env.view, "Combine both").click();
  assert.equal(bodyOf(env.store.load(3)), "first\nsecond\nmy paragraph\ntheir paragraph");
  assert.equal(env.store.load(3).conflicts[0].choice, null, "still open");
  assert.equal(byId(env.view, "publish").disabled, true);
  button(env.view, "Use this result").click();
  assert.equal(bodyOf(env.store.load(3)), "first\nsecond\nmy paragraph\ntheir paragraph");
});

test("a reapply is held while a field holds text that is not valid, and nothing is reapplied", async () => {
  const env = await open();
  typeBody(env.view, "Mine.");
  const moved = loopRead(14, [{ revision: 14, name: "r3", basedOn: 12, createdAt: "2026-12-04T10:00:00Z", current: true }]);
  const view = await editorView({ ...env.context, client: { ...env.client, loop: async () => moved } }, { name: "edit", id: "3", select: "assess_situation" });
  await later();
  input(view, "row-0-when", "{nope");
  const reapplyButton = button(banner(view, "stale"), "Reapply my changes onto the current revision");
  assert.equal(reapplyButton.disabled, true);
  assert.match(text(banner(view, "stale")), /Fix or clear the fields marked invalid first/);
  reapplyButton.click();
  await later();
  assert.equal(env.store.load(3).base.id, 12, "nothing was reapplied");
});

test("a publish answered after the user left and came back does not clear the newer view's draft", async () => {
  let release;
  const gate = new Promise((resolve) => (release = resolve));
  let alive = true;
  const env = await open({ live: () => alive });
  typeBody(env.view, "Sent.");
  await settleValidation(env);
  env.client.publish = async () => {
    await gate;
    return { revision: { id: 99, name: "r4" } };
  };
  button(env.view, "Save revision…").click();
  button(env.view, "Publish revision").click();
  await later();
  alive = false;
  const second = await editorView({ ...env.context, live: () => true }, { name: "edit", id: "3", select: "assessment_template" });
  await later();
  typeBody(second, "Second view, more work.");
  release();
  await later();
  assert.equal(bodyOf(env.store.load(3)), "Second view, more work.");
});

test("a revision created after the attempt but before the answer was lost is still claimed as the outcome", async () => {
  let clock = new Date(2026, 11, 9, 14, 0, 0);
  const env = await open({
    now: () => clock,
    publish: async () => {
      clock = new Date(2026, 11, 9, 14, 0, 9);
      throw new ApiError("network", 0, "", "network failure");
    },
    loopRead: (state) => (state.publishes.length > 0 ? loopRead(12, [{ revision: 13, name: "r3", basedOn: 12, createdAt: new Date(2026, 11, 9, 14, 0, 3).toISOString(), current: false }]) : loopRead()),
  });
  typeBody(env.view, "Maybe.");
  await settleValidation(env);
  await publishNow(env);
  await later();
  assert.match(text(banner(env.view, "landed")), /probably landed as r3/);
});

const EDGE_CLASHES = {
  when: { symbol: "check_draft", to: "return_draft", revision: () => gangolfRevision(), edit: (view) => input(view, "row-0-when", '{"path":"reply","equals":"OK"}'), row: 1, pend: (view) => input(view, "row-1-when", '{"path":') },
  name: { symbol: "execute_tool", to: "refresh_context", revision: () => withCode("execute_tool"), edit: (view) => { input(view, "row-0-mode", "name"); input(view, "row-0-name", "go"); }, row: 0, pend: (view) => input(view, "row-0-name", "2fast") },
};

async function clashedEdge(way) {
  const spec = EDGE_CLASHES[way];
  const theirs = spec.revision();
  theirs.blueprint.edges = theirs.blueprint.edges.filter((e) => !(e.from === spec.symbol && e.to === spec.to && !e.role));
  theirs.process = { id: 14, name: "r3", hash: "sha256:new" };
  const moved = loopRead(14, [{ revision: 14, name: "r3", basedOn: 12, createdAt: "2026-12-04T10:00:00Z", current: true }]);
  const env = await open({ revision: spec.revision(), publish: async () => { throw new ApiError("conflict", 409, "revision_conflict", "moved", { current: 14 }); }, loopRead: (state) => (state.publishes.length > 0 ? moved : loopRead()), process: (id) => (id === 14 ? theirs : spec.revision()) }, spec.symbol);
  spec.edit(env.view);
  await settleValidation(env);
  await publishNow(env);
  await later();
  spec.pend(env.view);
  return { env, spec };
}

test("keeping mine for a clashed transition keeps the text typed into its pending field", async () => {
  const { env, spec } = await clashedEdge("name");
  button(env.view, "Keep mine").click();
  assert.deepEqual(Object.keys(env.store.load(3).invalid), [`name:${spec.symbol}:${spec.row}`]);
  assert.equal(byId(env.view, `row-${spec.row}-name`) !== undefined, true, "the field that holds it is still shown");
});

function gatedPublish() {
  let release;
  const gate = new Promise((resolve) => (release = resolve));
  return { release, publish: async () => { await gate; return { revision: { id: 99, name: "r4" } }; } };
}

test("the note is held while a publish is in flight and free again when the publish fails", async () => {
  let release;
  const gate = new Promise((resolve) => (release = resolve));
  const env = await open({ publish: async () => { await gate; throw new ApiError("other", 502, "publication_incomplete", "no", { allocated: [] }); } });
  typeBody(env.view, "Sent.");
  await settleValidation(env);
  assert.equal(byId(env.view, "draft-note").disabled, false);
  button(env.view, "Save revision…").click();
  button(env.view, "Publish revision").click();
  await later();
  assert.equal(byId(env.view, "draft-note").disabled, true, "held in flight");
  release();
  await later();
  assert.equal(banner(env.view, "failure") !== undefined, true, "the publish failed");
  assert.equal(byId(env.view, "draft-note").disabled, false);
});

test("text that reaches the note while a publish is in flight is not cleared by the answer", async () => {
  const held = gatedPublish();
  const env = await open({ publish: held.publish });
  typeBody(env.view, "Sent.");
  await settleValidation(env);
  button(env.view, "Save revision…").click();
  button(env.view, "Publish revision").click();
  await later();
  const note = byId(env.view, "draft-note");
  note.value = "typed during flight";
  note.listeners.get("input")();
  held.release();
  await later();
  assert.equal(env.state.publishes[0].body.note, "", "the request carried the note as it was");
  assert.equal(env.store.load(3).note, "typed during flight", "the draft with the later note is still stored");
});

test("a publish answered after the user came back and changed only the note does not clear that note", async () => {
  const held = gatedPublish();
  let alive = true;
  const env = await open({ live: () => alive, publish: held.publish });
  typeBody(env.view, "Sent.");
  await settleValidation(env);
  button(env.view, "Save revision…").click();
  button(env.view, "Publish revision").click();
  await later();
  alive = false;
  const second = await editorView({ ...env.context, live: () => true }, { name: "edit", id: "3", select: "assessment_template" });
  await later();
  const note = byId(second, "draft-note");
  note.value = "only the note";
  note.listeners.get("input")();
  held.release();
  await later();
  assert.equal(bodyOf(env.store.load(3)), "Sent.");
  assert.equal(env.store.load(3).note, "only the note");
});

test("an object-bodied clash offers no Combine both, and a text-bodied one does", () => {
  const text3 = { kind: "node", key: "t", label: "node t", baseAbsent: false, theirsAbsent: false, base: { body: "a" }, theirs: { body: "c" }, choice: null };
  const mine = { value: { body: "b" }, absent: false };
  assert.equal(combinable(text3, mine), true);
  const object = { key: "s", kind: "action" };
  assert.equal(combinable({ ...text3, base: { body: object } }, mine), false);
  assert.equal(combinable(text3, { value: { body: object }, absent: false }), false);
  assert.equal(combinable({ ...text3, theirs: { body: object } }, mine), false);
  const panel = conflictPanel({ conflicts: [{ ...text3, base: { body: object }, theirs: { body: object } }], currentOf: () => ({ value: { body: object }, absent: false }), disabled: false, onChoose: () => {}, onCombine: () => {} });
  assert.equal(button(panel, "Keep mine") !== undefined, true, "the panel was built");
  assert.equal(button(panel, "Combine both"), undefined);
});

test("a validation answer, with or without findings, rebuilds neither the detail panel nor its text area", async () => {
  const lint = [{ symbol: "assessment_template", code: "x", message: "m" }];
  let answers = 0;
  const env = await open({ validate: async () => (answers++ === 0 ? VALID : { valid: false, lint, warnings: [], error: { code: "c", message: "m" } }) });
  const panelOf = () => findAll(env.view, (n) => n.classes.has("edit-panel"))[0];
  const before = { panel: panelOf(), area: byId(env.view, "body-edit") };
  assert.equal(answers, 1, "a validation had answered");
  typeBody(env.view, "A change.");
  await settleValidation(env);
  assert.equal(answers, 2, "the second answer carried findings");
  assert.equal(panelOf(), before.panel);
  assert.equal(byId(env.view, "body-edit"), before.area);
});

test("a transition is never offered back to its own step", async () => {
  const env = await open({}, "check_draft");
  const options = (id) => findAll(byId(env.view, id), (n) => n.tag === "option").map((n) => n.getAttribute("value"));
  assert.equal(options("row-0-to").length > 1, true);
  assert.equal(options("row-0-to").includes("check_draft"), false);
  button(env.view, "Add connection").click();
  assert.equal(options("row-2-to").includes("check_draft"), false);
  assert.notEqual(byId(env.view, "row-2-to").value, "check_draft");
});

test("a step with no other step to lead to cannot add a transition", async () => {
  const revision = gangolfRevision();
  revision.blueprint.nodes = revision.blueprint.nodes.filter((n) => n.symbol === "recall_context");
  revision.blueprint.edges = [];
  const env = await open({ revision }, "recall_context");
  assert.equal(findAll(env.view, (n) => n.getAttribute("data-focus") === "add-row")[0].disabled, true);
});

async function twoParagraphs() {
  const base = gangolfRevision();
  base.blueprint.nodes.find((n) => n.symbol === "assessment_template").body = "first\nsecond";
  const theirs = gangolfRevision();
  theirs.blueprint.nodes.find((n) => n.symbol === "assessment_template").body = "first\nsecond\ntheir paragraph";
  theirs.process = { id: 14, name: "r3", hash: "sha256:new" };
  const moved = loopRead(14, [{ revision: 14, name: "r3", basedOn: 12, createdAt: "2026-12-04T10:00:00Z", current: true }]);
  const env = await open({ revision: base, publish: async () => { throw new ApiError("conflict", 409, "revision_conflict", "moved", { current: 14 }); }, loopRead: (state) => (state.publishes.length > 0 ? moved : loopRead()), process: (id) => (id === 14 ? theirs : base) });
  typeBody(env.view, "first\nsecond\nmy paragraph");
  await settleValidation(env);
  await publishNow(env);
  await later();
  return env;
}

test("pressing Combine both again adds nothing and the button says it is done", async () => {
  const env = await twoParagraphs();
  const combine = button(env.view, "Combine both");
  combine.click();
  combine.click();
  const once = "first\nsecond\nmy paragraph\ntheir paragraph";
  assert.equal(bodyOf(env.store.load(3)), once);
  assert.equal(button(env.view, "Combine both"), undefined);
  const done = button(env.view, "Already combined");
  assert.equal(done.disabled, true);
  done.click();
  assert.equal(bodyOf(env.store.load(3)), once);
});

test("a settled clash offers no act that could part its label from the text, only to decide again", async () => {
  const env = await twoParagraphs();
  button(env.view, "Combine both").click();
  button(env.view, "Use this result").click();
  const once = bodyOf(env.store.load(3));
  assert.equal(button(env.view, "Combine both"), undefined);
  assert.equal(button(env.view, "Use this result"), undefined);
  assert.equal(button(env.view, "Keep theirs"), undefined);
  assert.match(text(env.view), /used your result/);
  assert.equal(unresolvedOf(env.view), "0");
  button(env.view, "Decide again").click();
  assert.equal(env.store.load(3).conflicts[0].choice, null);
  assert.match(text(banner(env.view, "notice")), /1 of 1 change clashes/);
  assert.match(text(byId(env.view, "publish-reason")), /Settle every clash/);
  assert.equal(bodyOf(env.store.load(3)), once, "reopening writes nothing");
  assert.equal(focused().tag, "h3");
  button(env.view, "Keep theirs").click();
  assert.equal(bodyOf(env.store.load(3)), "first\nsecond\ntheir paragraph");
  assert.match(text(env.view), /kept theirs/);
  assert.equal(button(env.view, "Combine both"), undefined);
});

const unresolvedOf = (view) => byId(view, "conflicts-summary").getAttribute("data-open");

test("the closing button says Keep mine until the value changed, then Use this result, also after a later reapply", async () => {
  const { env, theirs } = await clashed();
  assert.equal(button(env.view, "Keep mine") !== undefined, true);
  typeBody(env.view, "Later edit.");
  assert.equal(button(env.view, "Keep mine"), undefined);
  assert.equal(button(env.view, "Use this result") !== undefined, true);
  assert.equal(env.store.load(3).conflicts[0].touched, true);
  const newest = gangolfRevision();
  newest.blueprint.nodes.find((n) => n.symbol === "assessment_template").body = "Their prompt.";
  newest.blueprint.maxVisits = 77;
  newest.process = { id: 15, name: "r4", hash: "sha256:newest" };
  const again = loopRead(15, [{ revision: 14, name: "r3", basedOn: 12, createdAt: "2026-12-04T10:00:00Z", current: false }, { revision: 15, name: "r4", basedOn: 14, createdAt: "2026-12-05T10:00:00Z", current: true }]);
  const client = { ...env.client, loop: async () => again, process: async (id) => (id === 15 ? newest : id === 14 ? theirs : gangolfRevision()) };
  const view = await editorView({ ...env.context, client }, { name: "edit", id: "3", select: "assessment_template" });
  await later();
  button(view, "Reapply my changes onto the current revision").click();
  await later();
  assert.equal(button(view, "Use this result") !== undefined, true, "the clash is carried as touched");
});

test("each clash leads to the field that holds the user's value and puts focus in it", async () => {
  const { env } = await clashed();
  button(env.view, "Edit your value").click();
  assert.equal(focused().getAttribute("id"), "body-edit");
  const edge = await clashedEdge("when");
  button(edge.env.view, "Edit your value").click();
  assert.equal(focused().getAttribute("id"), "row-1-to");
});

test("after a 409 the banner is brought into view, with or without clashes", async () => {
  reset();
  const { env } = await clashed();
  assert.equal(scrolled.some(([node, options]) => node.classes.has("banners") && options.block === "center"), true);
});

test("when settling leaves the draft equal to the current revision, the banner says there is nothing to publish", async () => {
  const { env } = await clashed();
  assert.match(text(banner(env.view, "notice")), /1 change clashes/);
  button(env.view, "Keep theirs").click();
  const words = text(banner(env.view, "notice"));
  assert.match(words, /Every clash is settled/);
  assert.match(words, /nothing to publish/);
  assert.doesNotMatch(words, /validate, then publish/);
  assert.match(text(byId(env.view, "publish-reason")), /nothing to publish/);
});

test("a step whose prompt was edited carries the edited mark in the graph", async () => {
  const env = await open({}, "assessment_template");
  const boxOf = (symbol) => findAll(env.view, (n) => n.getAttribute("data-symbol") === symbol && n.classes.has("node"))[0];
  assert.equal(boxOf("assess_situation").classes.has("edited"), false);
  typeBody(env.view, "A changed prompt.");
  assert.equal(boxOf("assess_situation").classes.has("edited"), true, "the step that uses the prompt");
  assert.equal(boxOf("execute_tool").classes.has("edited"), false, "a step that does not");
});

test("a rejection about unreachable steps names them in the status line with a way to select each", async () => {
  const env = await open({ validate: async () => ({ valid: false, lint: [], warnings: [], error: { code: "invalid_definition", message: "unreachable member step" } }) }, "check_draft");
  input(env.view, "row-1-to", "check_repair");
  await settleValidation(env);
  const line = findAll(env.view, (n) => n.classes.has("validation-status"))[0];
  assert.match(text(line), /Not reachable from the entry: .*repair_response/);
  findAll(line, (n) => n.tag === "button" && text(n) === "repair_response")[0].click();
  assert.equal(findAll(env.view, (n) => n.tag === "h2" && text(n).startsWith("repair_response")).length, 1);
  assert.equal(focused().tag, "h2", "focus goes to the detail heading");
  assert.equal(text(focused()).startsWith("repair_response"), true);
  assertHeadingRevealedWithoutFocusScroll();
});

const pillOf = (view, index = 0) => text(findAll(findAll(view, (n) => n.getAttribute("data-conflict") === String(index))[0], (n) => n.tag === "h3")[0]);

async function checkClash() {
  const theirs = gangolfRevision();
  theirs.blueprint.nodes = theirs.blueprint.nodes.filter((n) => n.symbol !== "check_draft");
  theirs.blueprint.edges = theirs.blueprint.edges.filter((e) => e.from !== "check_draft" && e.to !== "check_draft");
  theirs.process = { id: 14, name: "r3", hash: "sha256:new" };
  const moved = loopRead(14, [{ revision: 14, name: "r3", basedOn: 12, createdAt: "2026-12-04T10:00:00Z", current: true }]);
  const env = await open({ publish: async () => { throw new ApiError("conflict", 409, "revision_conflict", "moved", { current: 14 }); }, loopRead: (state) => (state.publishes.length > 0 ? moved : loopRead()), process: (id) => (id === 14 ? theirs : gangolfRevision()) }, "check_draft");
  const definition = JSON.parse(byId(env.view, "body-edit").value);
  typeBody(env.view, JSON.stringify({ ...definition, edited: true }));
  input(env.view, "row-0-when", '{"path":"reply","equals":"OK"}');
  await settleValidation(env);
  await publishNow(env);
  await later();
  return env;
}

const keepTheirs = (view, index) => findAll(view, (n) => n.tag === "button" && text(n) === "Keep theirs")[index];

test("Keep theirs and Combine both are held while a field holds text that does not parse, with the reason at the controls and the field on screen", async () => {
  const env = await checkClash();
  assert.equal(env.store.load(3).conflicts.length, 2);
  input(env.view, "row-0-when", '{"path":');
  assert.deepEqual(Object.keys(env.store.load(3).invalid), ["when:check_draft:0"]);
  assert.equal(findAll(env.view, (n) => n.tag === "button" && text(n) === "Keep theirs").length, 2, "both clashes are open and offer it");
  assert.equal(findAll(env.view, (n) => n.tag === "button" && text(n) === "Keep theirs").every((b) => b.disabled), true);
  assert.equal(findAll(env.view, (n) => n.tag === "button" && text(n) === "Keep mine" || text(n) === "Use this result").every((b) => !b.disabled), true, "keeping mine writes nothing and stays open");
  assert.match(text(byId(env.view, "clash-held")), /Fix or clear the fields marked invalid first; taking theirs or combining/);
  const before = env.store.load(3);
  keepTheirs(env.view, 0).click();
  assert.deepEqual(env.store.load(3).working, before.working, "a forced press writes nothing");
  assert.equal(env.store.load(3).conflicts.every((c) => !c.choice), true);
  assert.deepEqual(Object.keys(env.store.load(3).invalid), ["when:check_draft:0"]);
  assert.equal(byId(env.view, "row-0-when").value, '{"path":', "the field that holds the text is on screen");
  input(env.view, "row-0-when", '{"path":"reply","equals":"OK"}');
  assert.equal(byId(env.view, "clash-held"), undefined, "the reason leaves with the text");
  assert.equal(keepTheirs(env.view, 0).disabled, false);
  keepTheirs(env.view, 0).click();
  assert.equal(env.store.load(3).working.nodes.some((n) => n.symbol === "check_draft"), false);
  assert.deepEqual(env.store.load(3).invalid, {});
});

test("Combine both is held with the same reason while a field holds text that does not parse", async () => {
  const env = await twoParagraphs();
  input(env.view, "max-visits", "x");
  assert.equal(button(env.view, "Combine both").disabled, true);
  assert.equal(button(env.view, "Keep mine").disabled, false);
  assert.match(text(byId(env.view, "clash-held")), /needs every field to read as valid/);
  button(env.view, "Combine both").click();
  assert.equal(bodyOf(env.store.load(3)), "first\nsecond\nmy paragraph");
  assert.equal(env.store.load(3).conflicts[0].combined, false);
  input(env.view, "max-visits", "5");
  button(env.view, "Combine both").click();
  assert.equal(bodyOf(env.store.load(3)), "first\nsecond\nmy paragraph\ntheir paragraph");
});

test("Combine both is offered once per clash: after one press, after a later edit and after Decide again", async () => {
  const env = await twoParagraphs();
  button(env.view, "Combine both").click();
  assert.equal(button(env.view, "Combine both"), undefined);
  assert.equal(button(env.view, "Already combined").disabled, true);
  typeBody(env.view, "first\nsecond\nmy paragraph\ntheir paragraph\nedited after");
  assert.equal(button(env.view, "Already combined").disabled, true, "also after a later edit");
  button(env.view, "Use this result").click();
  button(env.view, "Decide again").click();
  assert.equal(button(env.view, "Already combined").disabled, true, "also after deciding again");
  assert.equal(env.store.load(3).conflicts[0].combined, true);
});

test("a clash that was combined stays combined when a reapply carries it", async () => {
  const env = await twoParagraphs();
  button(env.view, "Combine both").click();
  const newest = gangolfRevision();
  newest.blueprint.nodes.find((n) => n.symbol === "assessment_template").body = "first\nsecond\ntheir paragraph";
  newest.blueprint.maxVisits = 9;
  newest.process = { id: 15, name: "r4", hash: "sha256:newest" };
  const again = loopRead(15, [{ revision: 14, name: "r3", basedOn: 12, createdAt: "2026-12-04T10:00:00Z", current: false }, { revision: 15, name: "r4", basedOn: 14, createdAt: "2026-12-05T10:00:00Z", current: true }]);
  const view = await editorView({ ...env.context, client: { ...env.client, loop: async () => again, process: async () => newest } }, { name: "edit", id: "3", select: "assessment_template" });
  await later();
  button(view, "Reapply my changes onto the current revision").click();
  await later();
  assert.equal(env.store.load(3).conflicts.length, 1);
  assert.equal(button(view, "Already combined").disabled, true);
});

test("editing first and then pressing Combine both is the first press and starts from the edited value", async () => {
  const env = await twoParagraphs();
  typeBody(env.view, "first\nsecond\nedited paragraph");
  button(env.view, "Combine both").click();
  assert.equal(bodyOf(env.store.load(3)), "first\nsecond\nedited paragraph\ntheir paragraph");
  assert.equal(button(env.view, "Already combined").disabled, true);
});

test("the publish-held reason leads to each pending field in one action, whichever step is selected", async () => {
  const env = await checkClash();
  input(env.view, "row-0-when", '{"path":');
  input(env.view, "max-visits", "x");
  findAll(env.view, (n) => n.tag === "button" && n.getAttribute("data-symbol") === "return_draft")[0].click();
  assert.equal(byId(env.view, "row-0-when"), undefined, "another step is open now");
  const links = findAll(byId(env.view, "publish-reason"), (n) => n.tag === "button");
  assert.deepEqual(links.map(text), ["check_draft condition, transition 1", "Max visits"]);
  links[0].click();
  assert.equal(focused().getAttribute("id"), "row-0-when");
  assert.equal(focused().value, '{"path":');
  links[1].click();
  assert.equal(focused().getAttribute("id"), "max-visits");
  const listed = findAll(env.view, (n) => n.classes.has("change-list"))[0];
  assert.equal(findAll(listed, (n) => n.tag === "button").length, 2, "the list of changes leads there too");
});

test("the pending link of a transition row other than the first focuses that row's field", async () => {
  const env = await open({}, "check_draft");
  button(env.view, "Add connection").click();
  input(env.view, "row-2-when", '{"path":');
  assert.deepEqual(Object.keys(env.store.load(3).invalid), ["when:check_draft:2"]);
  const links = findAll(byId(env.view, "publish-reason"), (n) => n.tag === "button");
  assert.deepEqual(links.map(text), ["check_draft condition, transition 3"]);
  links[0].click();
  assert.equal(focused().getAttribute("id"), "row-2-when");
  assert.equal(focused().value, '{"path":');
});

test("the pending link of a step's definition opens that step, not the one selected now", async () => {
  const env = await open({}, "check_draft");
  typeBody(env.view, "{");
  assert.deepEqual(Object.keys(env.store.load(3).invalid), ["body:check_draft"]);
  findAll(env.view, (n) => n.tag === "button" && n.getAttribute("data-symbol") === "return_draft")[0].click();
  assert.equal(findAll(env.view, (n) => n.tag === "h2" && text(n).startsWith("return_draft")).length, 1, "another step is open now");
  const links = findAll(byId(env.view, "publish-reason"), (n) => n.tag === "button");
  assert.deepEqual(links.map(text), ["check_draft definition"]);
  links[0].click();
  assert.equal(findAll(env.view, (n) => n.tag === "h2" && text(n).startsWith("check_draft")).length, 1);
  assert.equal(focused().getAttribute("id"), "body-edit");
  assert.equal(focused().value, "{");
});

test("after any sequence of acts every pending text has a field that shows it", async () => {
  let seed = 41;
  const next = (n) => {
    seed = (seed * 1103515245 + 12345) % 2147483648;
    return Math.floor(seed / 65536) % n;
  };
  const press = (view, label) => {
    const target = findAll(view, (n) => n.tag === "button" && text(n) === label && !n.disabled)[0];
    if (target) target.click();
  };
  const fieldOf = (key) => {
    const [kind, symbol, row] = key.split(":");
    return { when: `row-${row}-when`, name: `row-${row}-name`, body: "body-edit", field: "max-visits" }[kind] && { symbol, id: { when: `row-${row}-when`, name: `row-${row}-name`, body: "body-edit", field: "max-visits" }[kind] };
  };
  let acts = 0;
  let pendingSeen = 0;
  for (let run = 0; run < 14; run += 1) {
    const env = await checkClash();
    for (let step = 0; step < 16; step += 1) {
      const roll = next(11);
      const rows = findAll(env.view, (n) => n.classes.has("row")).length;
      const row = rows > 0 ? next(rows) : 0;
      if (roll === 0 && byId(env.view, `row-${row}-when`)) input(env.view, `row-${row}-when`, ['{"path":', '{"path":"reply","equals":"OK"}', ""][next(3)]);
      else if (roll === 1 && byId(env.view, `row-${row}-mode`)) input(env.view, `row-${row}-mode`, ["when", "default", "name"][next(3)]);
      else if (roll === 2) press(env.view, "Add connection");
      else if (roll === 3) {
        const remove = findAll(env.view, (n) => n.tag === "button" && (n.getAttribute("aria-label") || "").startsWith("Remove transition") && !n.disabled)[0];
        if (remove) remove.click();
      } else if (roll === 4) press(env.view, ["Keep mine", "Use this result"][next(2)]);
      else if (roll === 5) press(env.view, "Keep theirs");
      else if (roll === 6) press(env.view, "Combine both");
      else if (roll === 7) press(env.view, "Decide again");
      else if (roll === 8) input(env.view, "max-visits", ["x", "5", ""][next(3)]);
      else if (roll === 9 && byId(env.view, "body-edit")) typeBody(env.view, ["{", JSON.stringify({ version: 2, key: "check_draft", kind: "judgement" })][next(2)]);
      else if (roll === 10 && byId(env.view, `row-${row}-name`)) input(env.view, `row-${row}-name`, ["2fast", "go"][next(2)]);
      acts += 1;
      for (const key of Object.keys(env.store.load(3).invalid)) {
        pendingSeen += 1;
        const field = fieldOf(key);
        const link = findAll(byId(env.view, "publish-reason"), (n) => n.tag === "button" && n.classes.has("link"))[Object.keys(env.store.load(3).invalid).indexOf(key)];
        assert.ok(link, `the reason links to ${key}`);
        link.click();
        const shown = byId(env.view, field.id);
        assert.ok(shown, `${key} has a field ${field.id} once its owner is open`);
        assert.equal(shown.value, env.store.load(3).invalid[key], `the field shows the text held under ${key}`);
      }
    }
  }
  assert.equal(acts, 14 * 16);
  assert.equal(pendingSeen > 30, true, `the sweep held pending text ${pendingSeen} times`);
});

test("a clash kept as theirs and edited afterwards says so, and says kept theirs again when the value is typed back", async () => {
  const { env } = await clashed();
  button(env.view, "Keep theirs").click();
  assert.match(pillOf(env.view), /kept theirs$/);
  assert.equal(env.store.load(3).conflicts[0].choice, "theirs");
  typeBody(env.view, "Their prompt, then mine.");
  assert.match(pillOf(env.view), /kept theirs, then edited$/);
  assert.equal(env.store.load(3).conflicts[0].choice, "theirs", "nothing reopened");
  assert.equal(unresolvedOf(env.view), "0");
  typeBody(env.view, "Their prompt.");
  assert.match(pillOf(env.view), /kept theirs$/);
});

test("the pill after Use this result reads used your result, and a clash kept as it was reads kept mine", async () => {
  const { env } = await clashed();
  typeBody(env.view, "Later edit.");
  button(env.view, "Use this result").click();
  assert.match(pillOf(env.view), /used your result$/);
  button(env.view, "Decide again").click();
  assert.match(pillOf(env.view), /undecided$/);
  const fresh = await clashed();
  button(fresh.env.view, "Keep mine").click();
  assert.match(pillOf(fresh.env.view), /kept mine$/);
  assert.match(text(fresh.env.view), /the same button reads Use this result/);
});

test("the reapplied banner never says nothing to publish while the draft has changes", async () => {
  const { env } = await clashed();
  button(env.view, "Keep theirs").click();
  assert.match(text(banner(env.view, "notice")), /nothing to publish/);
  typeBody(env.view, "Their prompt, then more.");
  assert.doesNotMatch(text(banner(env.view, "notice")), /nothing to publish/);
  assert.match(text(banner(env.view, "notice")), /validate, then publish/);
  assert.match(text(findAll(env.view, (n) => n.classes.has("title-row"))[0]), /1 change/);
  typeBody(env.view, "Their prompt.");
  assert.match(text(banner(env.view, "notice")), /nothing to publish/);
});

test("an edit that leaves the banner's words as they are does not replace the banner", async () => {
  const { env } = await clashed();
  const shown = banner(env.view, "notice");
  assert.match(text(shown), /1 of 1 change clashes with it and needs your choice/);
  typeBody(env.view, "My prompt, edited again.");
  assert.equal(bodyOf(env.store.load(3)), "My prompt, edited again.", "the edit happened");
  assert.equal(banner(env.view, "notice"), shown, "the same banner element is still shown");
  button(env.view, "Use this result").click();
  assert.notEqual(banner(env.view, "notice"), shown, "a change of words does replace it");
});

test("keeping theirs for a transition and then removing its row says kept theirs, then edited", async () => {
  const theirs = gangolfRevision();
  theirs.blueprint.edges.find((e) => e.from === "check_draft" && e.to === "return_draft").when = { path: "reply", equals: "YES" };
  theirs.process = { id: 14, name: "r3", hash: "sha256:new" };
  const moved = loopRead(14, [{ revision: 14, name: "r3", basedOn: 12, createdAt: "2026-12-04T10:00:00Z", current: true }]);
  const env = await open({ publish: async () => { throw new ApiError("conflict", 409, "revision_conflict", "moved", { current: 14 }); }, loopRead: (state) => (state.publishes.length > 0 ? moved : loopRead()), process: (id) => (id === 14 ? theirs : gangolfRevision()) }, "check_draft");
  input(env.view, "row-0-when", '{"path":"reply","equals":"OK"}');
  await settleValidation(env);
  await publishNow(env);
  await later();
  assert.equal(env.store.load(3).conflicts.length, 1);
  button(env.view, "Keep theirs").click();
  assert.match(pillOf(env.view), /kept theirs$/);
  assert.equal(byId(env.view, "row-0-when").value, '{"path":"reply","equals":"YES"}', "their condition is in the row");
  findAll(env.view, (n) => n.tag === "button" && (n.getAttribute("aria-label") || "").startsWith("Remove transition 1"))[0].click();
  assert.equal(env.store.load(3).working.edges.some((e) => e.from === "check_draft" && e.to === "return_draft"), false, "the row is gone");
  assert.match(pillOf(env.view), /kept theirs, then edited$/);
});

test("a forced press on Already combined writes nothing, also after the text was edited", async () => {
  const env = await twoParagraphs();
  button(env.view, "Combine both").click();
  typeBody(env.view, "first\nsecond\nedited paragraph");
  const done = button(env.view, "Already combined");
  assert.equal(done.disabled, true);
  done.click();
  assert.equal(bodyOf(env.store.load(3)), "first\nsecond\nedited paragraph");
  assert.equal(env.store.load(3).conflicts[0].combined, true);
});

test("in a stale draft the reason for the held reapply leads to each pending field in one action", async () => {
  const env = await open({}, "assess_situation");
  input(env.view, "max-visits", "7");
  const moved = loopRead(14, [{ revision: 14, name: "r3", basedOn: 12, createdAt: "2026-12-04T10:00:00Z", current: true }]);
  const view = await editorView({ ...env.context, client: { ...env.client, loop: async () => moved } }, { name: "edit", id: "3", select: "assess_situation" });
  await later();
  input(view, "row-0-when", "{nope");
  input(view, "max-visits", "x");
  assert.deepEqual(Object.keys(env.store.load(3).invalid), ["when:assess_situation:0", "field:maxVisits"]);
  findAll(view, (n) => n.tag === "button" && n.getAttribute("data-symbol") === "return_draft")[0].click();
  assert.equal(byId(view, "row-0-when"), undefined, "another step is open now");
  const links = findAll(banner(view, "stale"), (n) => n.tag === "button" && n.classes.has("link"));
  assert.deepEqual(links.map(text), ["assess_situation condition, transition 1", "Max visits"]);
  links[0].click();
  assert.equal(focused().getAttribute("id"), "row-0-when");
  assert.equal(focused().value, "{nope");
  findAll(view, (n) => n.tag === "button" && n.getAttribute("data-symbol") === "return_draft")[0].click();
  findAll(banner(view, "stale"), (n) => n.tag === "button" && n.classes.has("link"))[1].click();
  assert.equal(focused().getAttribute("id"), "max-visits");
});

test("a step whose member was edited keeps its edited mark in the graph when the draft is reloaded", async () => {
  const first = await open({}, "assessment_template");
  typeBody(first.view, "A changed prompt.");
  const view = await editorView(first.context, { name: "edit", id: "3", select: "assessment_template" });
  await later();
  const boxOf = (symbol) => findAll(view, (n) => n.getAttribute("data-symbol") === symbol && n.classes.has("node"))[0];
  assert.equal(boxOf("assess_situation").classes.has("edited"), true, "the step that uses the edited prompt");
  assert.equal(boxOf("execute_tool").classes.has("edited"), false);
});

test("a row whose mode the step's code no longer allows is shown as it is, says why and can be changed", async () => {
  const theirs = withCode("check_draft");
  theirs.process = { id: 14, name: "r3", hash: "sha256:new" };
  const moved = loopRead(14, [{ revision: 14, name: "r3", basedOn: 12, createdAt: "2026-12-04T10:00:00Z", current: true }]);
  const env = await open({ publish: async () => { throw new ApiError("conflict", 409, "revision_conflict", "moved", { current: 14 }); }, loopRead: (state) => (state.publishes.length > 0 ? moved : loopRead()), process: (id) => (id === 14 ? theirs : gangolfRevision()) }, "check_draft");
  input(env.view, "row-0-when", '{"path":"reply","equals":"OK"}');
  await settleValidation(env);
  await publishNow(env);
  await later();
  assert.equal(env.store.load(3).conflicts.length, 0);
  const options = findAll(byId(env.view, "row-0-mode"), (n) => n.tag === "option");
  assert.deepEqual(options.map((o) => o.getAttribute("value")).sort(), ["default", "name", "when"]);
  const shown = options.find((o) => o.getAttribute("value") === "when");
  assert.ok(shown, "the row's own mode is listed");
  assert.equal(shown.getAttribute("disabled") !== null, true);
  assert.match(text(shown), /Condition: not allowed here, this step has code and picks a name; choose another/);
  assert.equal(byId(env.view, "row-0-mode").value, "when");
  assert.equal(byId(env.view, "row-0-when").value, '{"path":"reply","equals":"OK"}', "the condition itself is shown");
  input(env.view, "row-0-mode", "name");
  assert.equal(byId(env.view, "row-0-mode").value, "name");
  assert.equal(findAll(byId(env.view, "row-0-mode"), (n) => n.tag === "option" && n.getAttribute("value") === "when").length, 0, "the forbidden choice is gone once left");
});
