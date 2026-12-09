import test from "node:test";
import assert from "node:assert/strict";
import { ApiError } from "../static/js/api.js";
import { findAll, installFakeDom } from "./fakedom.mjs";

installFakeDom();
const { editorView } = await import("../static/js/editor.js");
const { createDraftStore } = await import("../static/js/draftstore.js");
const { loopView, loopsView } = await import("../static/js/loops.js");
const { gangolfRevision } = await import("./fixtures.mjs");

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

const valid = { valid: true, lint: [], warnings: [] };

function setup(over = {}) {
  const revision = over.revision || gangolfRevision();
  const state = { loop: over.loop || loopRead(), revision, validations: [], publishes: [], reads: 0 };
  const client = {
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
      return over.validate ? over.validate(blueprint, state) : valid;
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
  const context = { client, store, fail: (e) => failures.push(e), schedule: (run) => { queued.push(run); return () => {}; }, download: (name, content) => downloads.push({ name, content }), live: over.live };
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
  button(env.view, "Publish…").click();
  button(env.view, "Publish revision").click();
  await later();
}

test("opening the editor starts a draft on the current revision, validates it, and offers no publish for an unedited draft", async () => {
  const env = await open();
  assert.equal(env.state.validations.length, 1);
  assert.match(text(byId(env.view, "publish-reason")), /nothing to publish/);
  assert.equal(byId(env.view, "publish").disabled, true);
  assert.match(text(env.view), /Valid\. 0 findings, 0 warnings\./);
  assert.match(text(env.view), /draft based on r2/);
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
  const env = await open({ validate: async () => { calls += 1; if (calls === 2) await gate; return valid; } });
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
  assert.match(all, /The loader rejects this draft/);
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
  button(env.view, "Publish…").click();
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
  button(env.view, "Publish…").click();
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
  assert.equal(stored.conflicts[0].mine.body, "My prompt, edited.");
  assert.equal(stored.conflicts[0].theirs.body, "Their prompt.");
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
  assert.equal(stored.conflicts[0].mine.body, "My prompt, edited.");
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
  assert.equal(stored.working.nodes.find((n) => n.symbol === "assessment_template").body, "Their prompt.", "nothing differs from the base any more");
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

const bodyOf = (draft) => draft.working.nodes.find((n) => n.symbol === "assessment_template").body;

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
