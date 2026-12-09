import test from "node:test";
import assert from "node:assert/strict";
import { ApiError } from "../static/js/api.js";
import { adoptionFailure, adoptionState, conflictText, historyRows, newerThanCurrent, revisionLabel, STALE_TEXT } from "../static/js/loopmodel.js";
import { findAll, installFakeDom } from "./fakedom.mjs";

installFakeDom();
const { loopView, loopsView } = await import("../static/js/loops.js");
const { adoptionControl, adoptionPlacement } = await import("../static/js/adopt.js");
const { titleSetter } = await import("../static/js/title.js");
const { processView } = await import("../static/js/views.js");
const { gangolfRevision } = await import("./fixtures.mjs");

function loopRead(current = 12) {
  const history = [
    { revision: 11, name: "r1", createdAt: "2026-12-01T10:00:00Z", note: "adopted", current: current === 11 },
    { revision: 12, name: "r2", basedOn: 11, createdAt: "2026-12-02T10:00:00Z", note: "", current: current === 12 },
    { revision: 13, name: "r3", basedOn: 12, createdAt: "2026-12-03T10:00:00Z", note: "tone", current: current === 13 },
  ];
  const now = history.find((entry) => entry.revision === current);
  return { id: 3, name: "Gangolf chat", description: "The chat loop", current: { id: current, name: now.name, hash: "sha256:0123456789abcdef0123" }, integrity: { status: "loadable" }, changedAt: "2026-12-03T10:00:00Z", history };
}

function failure(kind, status, code, message, details) {
  return new ApiError(kind, status, code, message, details);
}

const text = (node) => node.textContent;
const buttons = (root, label) => findAll(root, (n) => n.tag === "button" && text(n) === label);
const rowsOf = (root) => findAll(root, (n) => n.tag === "tr" && n.parent && n.parent.tag === "tbody");
const alerts = (root) => findAll(root, (n) => n.getAttribute("role") === "alert" && !n.hidden).map(text);
const later = () => new Promise((resolve) => setTimeout(resolve, 5));

function reset() {
  history.calls.length = 0;
  globalThis.window = { location: { hash: "#/start" } };
  document.activeElement = null;
}

function submit(form) {
  return form.listeners.get("submit")({ preventDefault() {} });
}

test("the history is ordered newest first and names what each revision is based on", () => {
  const rows = historyRows(loopRead());
  assert.deepEqual(rows.map((row) => row.name), ["r3", "r2", "r1"]);
  assert.deepEqual(rows.map((row) => row.basedOn), ["r2", "r1", ""]);
  assert.deepEqual(rows.map((row) => row.current), [false, true, false]);
  const same = { history: [{ revision: 1, name: "a", createdAt: "2026-12-01T00:00:00Z" }, { revision: 2, name: "b", createdAt: "2026-12-01T00:00:00Z" }] };
  assert.deepEqual(historyRows(same).map((row) => row.revision), [2, 1]);
  assert.equal(historyRows({ history: [{ revision: 5, name: "", createdAt: "x", basedOn: 99 }] })[0].basedOn, "revision 99");
});

test("revision labels fall back to the id and the conflict text names the current revision", () => {
  const loop = loopRead(13);
  assert.equal(revisionLabel(loop, 12), "r2");
  assert.equal(revisionLabel(loop, 99), "revision 99");
  assert.equal(conflictText(loop), "The loop changed meanwhile. Current is now r3. Nothing was changed.");
  assert.equal(conflictText(loopRead(11)), "The loop changed meanwhile. Current is now r1. Nothing was changed.");
  assert.doesNotMatch(STALE_TEXT, /Current is now/);
});

test("only a loadable revision that the operator does not manage may be adopted", () => {
  assert.equal(adoptionState({ operatorManaged: false, integrity: { status: "loadable" } }).allowed, true);
  assert.equal(adoptionState({ operatorManaged: true, integrity: { status: "loadable" } }).allowed, false);
  assert.match(adoptionState({ operatorManaged: true, integrity: { status: "loadable" } }).reason, /operator/);
  const broken = adoptionState({ operatorManaged: false, integrity: { status: "not_loadable" } });
  assert.equal(broken.allowed, false);
  assert.match(broken.reason, /does not load/);
});

test("each adoption refusal has its own wording and only the taken name belongs to the name field", () => {
  const word = (kind, message = "server") => adoptionFailure(failure(kind, 409, "c", message));
  assert.equal(word("name_taken").field, "name");
  assert.match(word("name_taken").text, /already carries this name/);
  assert.deepEqual(word("revision_in_loop", "the revision is already a member of loop 5"), { field: "", loop: 5, text: "This revision is already part of loop 5, so it cannot become another loop." });
  const withDetails = adoptionFailure(new ApiError("revision_in_loop", 409, "revision_in_loop", "odd", { loop: 8 }));
  assert.equal(withDetails.loop, 8);
  assert.match(adoptionFailure(new ApiError("revision_in_loop", 409, "revision_in_loop", "odd")).text, /already part of another loop/);
  assert.match(word("operator_managed").text, /task operator/);
  assert.equal(word("rejected", "does not load now").text, "does not load now");
  assert.match(word("not_found").text, /no longer exists/);
  assert.match(word("loops_unavailable").text, /not configured/);
  assert.match(word("graph_unavailable").text, /unreachable/);
  assert.match(word("network").text, /may or may not/);
  assert.equal(word("other", "odd").text, "odd");
  const texts = ["name_taken", "revision_in_loop", "operator_managed", "rejected", "not_found", "loops_unavailable", "graph_unavailable", "network"].map((kind) => word(kind, "m").text);
  assert.equal(new Set(texts).size, texts.length, "every refusal has its own sentence");
});

function pages(...list) {
  let at = 0;
  return {
    calls: [],
    async loops(query) {
      this.calls.push(query);
      const page = list[at];
      at += 1;
      return page;
    },
  };
}

const summary = (id, name, extra = {}) => ({ id, name, description: "", current: { id: id * 10, name: `${name}-r1` }, revisions: 3, changedAt: "2026-12-03T10:00:00Z", ...extra });

test("the loops list shows name, current revision, count and last change, and pages by cursor", async () => {
  reset();
  const client = pages({ loops: [summary(3, "Gangolf chat", { description: "desc" })], continue: 8 }, { loops: [summary(4, "Other")] });
  const view = await loopsView({ client, fail: (e) => assert.fail(e) });
  let rows = rowsOf(view);
  assert.equal(rows.length, 1);
  const links = findAll(rows[0], (n) => n.tag === "a").map((a) => [text(a), a.getAttribute("href")]);
  assert.deepEqual(links, [["Gangolf chat", "#/loops/3"], ["Gangolf chat-r1", "#/processes/30"]]);
  assert.match(text(rows[0]), /3/);
  assert.match(text(rows[0]), /2026-12-03 10:00 UTC/);
  assert.match(text(rows[0]), /desc/);
  const more = buttons(view, "Load more")[0];
  assert.equal(more.hidden, false);
  await more.click();
  assert.equal(client.calls[1].cursor, 8);
  rows = rowsOf(view);
  assert.equal(rows.length, 2);
  assert.equal(more.hidden, true);
  assert.deepEqual(history.calls, []);
});

test("an empty loops list says how to create the first loop", async () => {
  reset();
  const view = await loopsView({ client: pages({ loops: [] }), fail: () => {} });
  const empty = findAll(view, (n) => n.classes.has("empty"))[0];
  assert.equal(empty.hidden, false);
  assert.match(text(empty), /No loops yet\. Open a process and choose Create loop from this revision\./);
  assert.equal(findAll(view, (n) => n.tag === "table")[0].hidden, true);
});

test("loops_unavailable is an inline notice with a link to the processes, not the full-page error", async () => {
  reset();
  const down = { loops: async () => { throw failure("loops_unavailable", 503, "loops_unavailable", "m"); }, loop: async () => { throw failure("loops_unavailable", 503, "loops_unavailable", "m"); } };
  for (const view of [await loopsView({ client: down, fail: () => {} }), await loopView({ client: down, fail: () => {} }, { id: "3" })]) {
    assert.equal(view.classes.has("notice"), true);
    assert.equal(view.getAttribute("role"), "status");
    assert.match(text(view), /not configured/);
    assert.equal(findAll(view, (n) => n.tag === "a")[0].getAttribute("href"), "#/processes");
    assert.equal(findAll(view, (n) => n.classes.has("error")).length, 0);
  }
});

test("other first-page failures of the loops views are thrown to the page", async () => {
  const broken = { loops: async () => { throw failure("graph_unavailable", 502, "graph_unavailable", "m"); }, loop: async () => { throw failure("not_found", 404, "not_found", "m"); } };
  await assert.rejects(loopsView({ client: broken, fail: () => {} }), (e) => e.kind === "graph_unavailable");
  await assert.rejects(loopView({ client: broken, fail: () => {} }, { id: "3" }), (e) => e.kind === "not_found");
});

test("a later page failure goes to fail and keeps the button usable", async () => {
  reset();
  const seen = [];
  let calls = 0;
  const client = { loops: async () => (calls++ === 0 ? { loops: [summary(1, "A")], continue: 2 } : Promise.reject(failure("network", 0, "", "m"))) };
  const view = await loopsView({ client, fail: (e) => seen.push(e.kind) });
  const more = buttons(view, "Load more")[0];
  await more.click();
  assert.deepEqual(seen, ["network"]);
  assert.equal(more.disabled, false);
});

function deferred() {
  let resolve;
  const promise = new Promise((r) => (resolve = r));
  return { promise, resolve };
}

test("CF-1: building the loops views writes no history and no location, also when the answer is late", { timeout: 3000 }, async () => {
  reset();
  const wait = deferred();
  const client = { loops: async () => (await wait.promise, { loops: [summary(1, "A")] }), loop: async () => (await wait.promise, loopRead()), setCurrent: async () => loopRead(13) };
  const pending = [loopsView({ client, fail: () => {} }), loopView({ client, fail: () => {} }, { id: "3" })];
  window.location.hash = "#/somewhere-newer";
  wait.resolve();
  const views = await Promise.all(pending);
  await later();
  assert.equal(views.length, 2);
  assert.ok(rowsOf(views[0]).length > 0 && rowsOf(views[1]).length > 0, "the scenario happened: both views built");
  assert.deepEqual(history.calls, []);
  assert.equal(window.location.hash, "#/somewhere-newer");
});

function loopClient(overrides = {}) {
  const calls = [];
  let state = loopRead(12);
  return {
    calls,
    async loop(id) {
      calls.push(["loop", id]);
      return state;
    },
    async setCurrent(id, change) {
      calls.push(["setCurrent", id, change]);
      if (overrides.setCurrent) return overrides.setCurrent(change, (next) => (state = next));
      state = loopRead(change.revisionId);
      return state;
    },
    set(next) {
      state = next;
    },
  };
}

async function pageOf(client, fail = (e) => assert.fail(e)) {
  return loopView({ client, fail }, { id: "3" });
}

const makeButton = (view, name) => findAll(view, (n) => n.tag === "button" && n.getAttribute("aria-label") === `Make ${name} current`)[0];

test("the loop page shows the current revision, the graph link, the callers sentence and the history newest first", async () => {
  reset();
  const view = await pageOf(loopClient());
  assert.equal(text(findAll(view, (n) => n.tag === "h1")[0]), "Gangolf chat");
  const current = findAll(view, (n) => n.classes.has("loop-current"))[0];
  assert.match(text(current), /r2/);
  assert.match(text(current), /0123456789ab…/);
  assert.match(text(current), /loadable/);
  const graph = findAll(current, (n) => n.tag === "a" && text(n) === "View the current revision as a graph")[0];
  assert.equal(graph.getAttribute("href"), "#/processes/12");
  assert.match(text(view), /does not change what callers run; callers that pin a process id keep running it\./);
  const rows = rowsOf(view);
  assert.deepEqual(rows.map((row) => text(row.children[0].children[0])), ["r3", "r2", "r1"]);
  assert.match(text(rows[1]), /current/);
  assert.equal(buttons(rows[1], "Make current").length, 0, "the current revision offers no make-current");
  assert.equal(findAll(view, (n) => n.tag === "button" && text(n) === "Make current").length, 2);
  assert.equal(findAll(rows[0], (n) => n.tag === "a").map((a) => a.getAttribute("href")).every((href) => href === "#/processes/13"), true);
});

test("a not-loadable current revision is flagged with the reason", async () => {
  const client = loopClient();
  client.set({ ...loopRead(12), integrity: { status: "not_loadable", code: "not_found", message: "the revision no longer exists" } });
  const view = await pageOf(client);
  const current = findAll(view, (n) => n.classes.has("loop-current"))[0];
  assert.match(text(current), /not loadable/);
  assert.match(text(current), /no longer exists/);
});

test("make current asks first, naming from and to, and sends nothing until confirmed", async () => {
  reset();
  const client = loopClient();
  const view = await pageOf(client);
  makeButton(view, "r3").click();
  const question = findAll(view, (n) => n.classes.has("confirm-question"))[0];
  assert.equal(text(question), "Make r3 current instead of r2?");
  assert.match(text(findAll(view, (n) => n.classes.has("confirm-note"))[0]), /callers that pin a process id keep running it/);
  assert.equal(document.activeElement, buttons(view, "Cancel")[0], "focus lands on a control, not on text");
  assert.ok(text(findAll(view, (n) => n.classes.has("confirm-note"))[0]).length <= 140);
  assert.deepEqual(client.calls.filter((call) => call[0] === "setCurrent"), []);
  assert.equal(makeButton(view, "r1").disabled, true, "another make-current is held while one is being confirmed");
});

test("confirming sends the revision the row names with the current id the page showed as the base", async () => {
  reset();
  const client = loopClient();
  const view = await pageOf(client);
  makeButton(view, "r1").click();
  assert.equal(findAll(view, (n) => n.classes.has("confirm")).length, 1);
  await buttons(view, "Make r1 current")[0].click();
  const writes = client.calls.filter((call) => call[0] === "setCurrent");
  assert.deepEqual(writes, [["setCurrent", "3", { revisionId: 11, baseRevision: 12 }]]);
  const rows = rowsOf(view);
  assert.match(text(rows[2]), /current/);
  assert.equal(findAll(view, (n) => n.classes.has("confirm")).length, 0);
  const notice = findAll(view, (n) => n.getAttribute("role") === "status")[0];
  assert.equal(text(notice), "Success. r1 is now current.");
  assert.equal(notice.classes.has("success"), true);
  assert.equal(document.activeElement, notice);
  assert.deepEqual(history.calls, []);
  assert.equal(window.location.hash, "#/start");
});

test("a conflict says nothing was changed, re-reads the loop and shows the new current revision", async () => {
  reset();
  const client = loopClient({
    setCurrent: (change, set) => {
      set(loopRead(13));
      throw failure("conflict", 409, "revision_conflict", "the loop's current revision is 13", { current: 13 });
    },
  });
  const view = await pageOf(client);
  makeButton(view, "r1").click();
  await buttons(view, "Make r1 current")[0].click();
  assert.deepEqual(client.calls.map((call) => call[0]), ["loop", "setCurrent", "loop"]);
  const notice = findAll(view, (n) => n.getAttribute("role") === "status")[0];
  assert.equal(text(notice), "Caution. The loop changed meanwhile. Current is now r3. Nothing was changed.");
  assert.equal(notice.classes.has("caution"), true);
  assert.equal(notice.classes.has("success"), false);
  const rows = rowsOf(view);
  assert.match(text(rows[0]), /current/);
  assert.equal(findAll(view, (n) => n.classes.has("confirm")).length, 0);
});

test("a conflict names the revision the re-read confirms, not the one the refusal reported", async () => {
  reset();
  const client = loopClient({ setCurrent: (change, set) => { set(loopRead(11)); throw failure("conflict", 409, "revision_conflict", "m", { current: 13 }); } });
  const view = await pageOf(client);
  makeButton(view, "r3").click();
  await buttons(view, "Make r3 current")[0].click();
  assert.equal(text(findAll(view, (n) => n.getAttribute("role") === "status")[0]), "Caution. The loop changed meanwhile. Current is now r1. Nothing was changed.");
});

test("when the re-read fails the page names no current revision, says it may be out of date and holds make-current until refreshed", async () => {
  reset();
  const client = loopClient({ setCurrent: () => { throw failure("conflict", 409, "revision_conflict", "m", { current: 13 }); } });
  const view = await pageOf(client);
  client.loop = async () => { throw failure("network", 0, "", "m"); };
  makeButton(view, "r1").click();
  await buttons(view, "Make r1 current")[0].click();
  const notice = findAll(view, (n) => n.getAttribute("role") === "status")[0];
  assert.equal(text(notice), `Caution. ${STALE_TEXT} Refresh`);
  assert.doesNotMatch(text(view), /Current is now/);
  assert.match(text(findAll(view, (n) => n.classes.has("loop-current"))[0]), /Out of date/);
  assert.equal(findAll(view, (n) => n.classes.has("newer") && /newer than/.test(text(n))).length, 0, "no claim about newer revisions either");
  assert.equal(findAll(view, (n) => n.tag === "button" && text(n) === "Make current").every((b) => b.disabled), true);
  assert.equal(findAll(view, (n) => n.tag === "button" && text(n) === "Make current").length, 2);
  client.loop = async () => loopRead(13);
  await buttons(view, "Refresh")[0].click();
  assert.equal(text(findAll(view, (n) => n.getAttribute("role") === "status")[0]), "Success. The page is up to date.");
  assert.doesNotMatch(text(view), /Out of date/);
  assert.equal(findAll(view, (n) => n.tag === "button" && text(n) === "Make current").every((b) => !b.disabled), true);
  assert.match(text(rowsOf(view)[0]), /current/);
});

test("a failed refresh keeps the page marked as out of date, and a rejected token during it ends the view", async () => {
  reset();
  const seen = [];
  const client = loopClient({ setCurrent: () => { throw failure("conflict", 409, "revision_conflict", "m", {}); } });
  const view = await pageOf(client, (e) => seen.push(e.kind));
  client.loop = async () => { throw failure("network", 0, "", "m"); };
  makeButton(view, "r1").click();
  await buttons(view, "Make r1 current")[0].click();
  await buttons(view, "Refresh")[0].click();
  assert.match(text(findAll(view, (n) => n.classes.has("loop-current"))[0]), /Out of date/);
  assert.equal(buttons(view, "Refresh").length, 1);
  client.loop = async () => { throw failure("unauthorized", 401, "unauthorized", "m"); };
  await buttons(view, "Refresh")[0].click();
  assert.deepEqual(seen, ["unauthorized"]);
});

test("a rejected token ends the view", async () => {
  reset();
  const seen = [];
  const denied = loopClient({ setCurrent: () => { throw failure("unauthorized", 401, "unauthorized", "m"); } });
  const second = await pageOf(denied, (e) => seen.push(e.kind));
  makeButton(second, "r1").click();
  await buttons(second, "Make r1 current")[0].click();
  assert.deepEqual(seen, ["unauthorized"]);
});

test("a rejected token on the re-read after a successful write ends the view and shows no success", async () => {
  reset();
  const seen = [];
  const client = loopClient();
  const view = await pageOf(client, (e) => seen.push(e.kind));
  client.loop = async () => { throw failure("unauthorized", 401, "unauthorized", "m"); };
  makeButton(view, "r3").click();
  await buttons(view, "Make r3 current")[0].click();
  assert.deepEqual(seen, ["unauthorized"]);
  assert.equal(client.calls.filter((call) => call[0] === "setCurrent").length, 1, "the scenario happened: the write was sent");
  assert.doesNotMatch(text(view), /Success/);
});

test("a rejected token on the re-read after a conflict ends the view", async () => {
  reset();
  const seen = [];
  const client = loopClient({ setCurrent: () => { throw failure("conflict", 409, "revision_conflict", "m", {}); } });
  const view = await pageOf(client, (e) => seen.push(e.kind));
  client.loop = async () => { throw failure("unauthorized", 401, "unauthorized", "m"); };
  makeButton(view, "r3").click();
  await buttons(view, "Make r3 current")[0].click();
  assert.deepEqual(seen, ["unauthorized"]);
});

test("the title callback writes only while the view is current", () => {
  const doc = { title: "start" };
  let current = true;
  const set = titleSetter(() => current, doc);
  set("Gangolf chat · Processor");
  assert.equal(doc.title, "Gangolf chat · Processor");
  current = false;
  set("Late · Processor");
  assert.equal(doc.title, "Gangolf chat · Processor");
});

test("Escape does not close the adoption form while the create request is in flight, and a later refusal lands in the open form", { timeout: 3000 }, async () => {
  reset();
  const wait = deferred();
  const { form, control } = adoption({ createLoop: async () => { await wait.promise; throw failure("name_taken", 409, "loop_name_taken", "m"); } });
  control.click();
  const sending = submit(form);
  form.press("Escape");
  assert.equal(form.hidden, false);
  wait.resolve();
  await sending;
  assert.equal(form.hidden, false);
  assert.deepEqual(alerts(form), ["Another loop already carries this name. Choose a different name."]);
});

test("the opener closes an open form on a second press", () => {
  reset();
  const { form, control } = adoption({});
  control.click();
  assert.equal(form.hidden, false);
  control.click();
  assert.equal(form.hidden, true);
  assert.equal(control.getAttribute("aria-expanded"), "false");
  assert.equal(document.activeElement, control);
});

test("after a refusal that no retry can change, Create loop stays disabled and a submit sends nothing", async () => {
  for (const [kind, status, code] of [["revision_in_loop", 409, "revision_in_loop"], ["operator_managed", 409, "operator_managed"]]) {
    reset();
    const calls = [];
    const { form } = adoption({ createLoop: async () => (calls.push(1), Promise.reject(failure(kind, status, code, "the revision is already a member of loop 5"))) });
    await submit(form);
    assert.equal(buttons(form, "Create loop")[0].disabled, true, kind);
    await submit(form);
    assert.equal(calls.length, 1, kind);
  }
  reset();
  const { form } = adoption({ createLoop: async () => { throw failure("name_taken", 409, "loop_name_taken", "m"); } });
  await submit(form);
  assert.equal(buttons(form, "Create loop")[0].disabled, false, "a taken name can be fixed and retried");
});

test("a refusal because the revision does not load is shown inline and the confirmation stays", async () => {
  reset();
  const client = loopClient({ setCurrent: () => { throw failure("rejected", 422, "invalid_request", "the revision does not load now"); } });
  const view = await pageOf(client);
  makeButton(view, "r1").click();
  await buttons(view, "Make r1 current")[0].click();
  assert.deepEqual(alerts(view), ["the revision does not load now"]);
  assert.equal(buttons(view, "Make r1 current").length, 1);
  assert.equal(buttons(view, "Make r1 current")[0].disabled, false);
  assert.equal(rowsOf(view).filter((row) => text(row).includes("current") && row.classes.has("selected")).length, 1);
});

test("a confirmation in flight cannot be sent twice", { timeout: 3000 }, async () => {
  reset();
  const wait = deferred();
  const client = loopClient({ setCurrent: async (change, set) => { await wait.promise; set(loopRead(change.revisionId)); return loopRead(change.revisionId); } });
  const view = await pageOf(client);
  makeButton(view, "r3").click();
  const first = buttons(view, "Make r3 current")[0].click();
  const again = buttons(view, "Make r3 current")[0];
  assert.equal(again.disabled, true);
  await again.click();
  wait.resolve();
  await first;
  assert.equal(client.calls.filter((call) => call[0] === "setCurrent").length, 1);
});

test("cancelling sends nothing and returns focus to the control it came from", async () => {
  reset();
  const client = loopClient();
  const view = await pageOf(client);
  makeButton(view, "r3").click();
  buttons(view, "Cancel")[0].click();
  assert.equal(findAll(view, (n) => n.classes.has("confirm")).length, 0);
  assert.equal(document.activeElement, makeButton(view, "r3"));
  assert.deepEqual(client.calls.filter((call) => call[0] === "setCurrent"), []);
});

test("every make-current control names its own revision, the question and the request", async () => {
  reset();
  for (const [name, id] of [["r1", 11], ["r3", 13]]) {
    const client = loopClient();
    const view = await pageOf(client);
    makeButton(view, name).click();
    assert.match(text(findAll(view, (n) => n.classes.has("confirm-question"))[0]), new RegExp(`Make ${name} current`));
    await buttons(view, `Make ${name} current`)[0].click();
    assert.equal(client.calls.find((call) => call[0] === "setCurrent")[2].revisionId, id);
  }
});

const revision = (extra = {}) => ({ process: { id: 7, name: "Chat", hash: "sha256:abc" }, operatorManaged: false, integrity: { status: "loadable" }, ...extra });

function adoption(client, extra = {}, placement) {
  const fails = [];
  const { control, panel } = adoptionControl({ client, fail: (e) => fails.push(e.kind), ...extra }, revision(), placement);
  return { control, fails, form: panel, inputs: findAll(panel, (n) => n.tag === "input") };
}

test("the adoption control is absent for operator-managed and not-loadable revisions, with the reason", () => {
  for (const [extra, reason] of [[{ operatorManaged: true }, /operator/], [{ integrity: { status: "not_loadable" } }, /does not load/]]) {
    const { control, panel } = adoptionControl({ client: {}, fail: () => {} }, revision(extra));
    assert.equal(control.tag === "button" || findAll(control, (n) => n.tag === "button").length > 0, false);
    assert.equal(panel, null);
    assert.match(text(control), reason);
  }
  const offered = adoptionControl({ client: {}, fail: () => {} }, revision());
  assert.equal(text(offered.control), "Create loop from this revision");
  assert.equal(offered.control.tag, "button");
});

test("the form is closed until asked for, prefilled with the revision name, and cancel closes it again", () => {
  reset();
  const { control, form, inputs } = adoption({});
  assert.equal(form.hidden, true);
  assert.equal(control.getAttribute("aria-expanded"), "false");
  const opener = control;
  opener.click();
  assert.equal(form.hidden, false);
  assert.equal(opener.getAttribute("aria-expanded"), "true");
  assert.equal(inputs[0].value, "Chat");
  assert.equal(document.activeElement, inputs[0]);
  buttons(form, "Cancel")[0].click();
  assert.equal(form.hidden, true);
  assert.equal(document.activeElement, opener);
  opener.click();
  assert.equal(form.hidden, false);
  const escape = form.press("Escape");
  assert.equal(form.hidden, true, "Escape closes the form");
  assert.equal(opener.getAttribute("aria-expanded"), "false");
  assert.equal(document.activeElement, opener);
  assert.equal(escape.key, "Escape");
});

test("a revision that loops cannot take in shows a reason in place of the control, and a listed owner is linked", () => {
  const unavailable = adoptionControl({ client: {}, fail: () => {} }, revision(), { unavailable: true, owner: null });
  assert.equal(unavailable.panel, null);
  assert.match(text(unavailable.control), /Loops are not configured on this instance/);
  const owned = adoptionControl({ client: {}, fail: () => {} }, revision(), { unavailable: false, owner: { id: 568, name: "Retry counter" } });
  assert.equal(owned.panel, null);
  assert.equal(text(owned.control), "Part of loop Retry counter");
  assert.equal(findAll(owned.control, (n) => n.tag === "a")[0].getAttribute("href"), "#/loops/568");
});

test("a revision that belongs to a loop is placed by the revision read and named by one read of that loop", async () => {
  const listed = [];
  const read = [];
  const client = { loops: async (query) => (listed.push(query), { loops: [] }), loop: async (id) => (read.push(id), { id, name: "Retry counter" }) };
  const member = revision({ loop: 5 });
  const placement = await adoptionPlacement(client, member);
  assert.deepEqual(placement, { unavailable: false, owner: { id: 5, name: "Retry counter" } });
  assert.deepEqual(read, [5]);
  assert.deepEqual(listed, [], "ownership is read from the revision, not from the loop listing");
  const owned = adoptionControl({ client, fail: () => {} }, member, placement);
  assert.equal(owned.panel, null);
  assert.equal(text(owned.control), "Part of loop Retry counter");
  assert.equal(findAll(owned.control, (n) => n.tag === "a")[0].getAttribute("href"), "#/loops/5");
  assert.equal(findAll(owned.control, (n) => n.tag === "button").length, 0);
  assert.doesNotMatch(text(owned.control), /Create loop/);
});

test("when the owning loop cannot be read the control still says the revision is part of a loop, by id", async () => {
  const broken = { loop: async () => { throw failure("network", 0, "", "m"); } };
  const member = revision({ loop: 5 });
  const placement = await adoptionPlacement(broken, member);
  assert.deepEqual(placement, { unavailable: false, owner: { id: 5 } });
  const owned = adoptionControl({ client: broken, fail: () => {} }, member, placement);
  assert.equal(owned.panel, null);
  assert.equal(text(owned.control), "Part of loop 5");
  assert.equal(findAll(owned.control, (n) => n.tag === "a")[0].getAttribute("href"), "#/loops/5");
  assert.equal(findAll(owned.control, (n) => n.tag === "button").length, 0);
  const denied = { loop: async () => { throw failure("unauthorized", 401, "unauthorized", "m"); } };
  await assert.rejects(adoptionPlacement(denied, member), (e) => e.kind === "unauthorized");
});

test("the placement lookup offers a revision in no loop, notes unconfigured loops and otherwise stays open", async () => {
  const asked = [];
  const listed = { loops: async (query) => (asked.push(query), { loops: [] }) };
  assert.deepEqual(await adoptionPlacement(listed, revision()), { unavailable: false, owner: null });
  assert.equal(asked.length, 1, "the listing was consulted for loop configuration");
  const offered = adoptionControl({ client: listed, fail: () => {} }, revision(), { unavailable: false, owner: null });
  assert.equal(offered.control.tag, "button");
  assert.notEqual(offered.panel, null);
  const down = { loops: async () => { throw failure("loops_unavailable", 503, "loops_unavailable", "m"); } };
  assert.deepEqual(await adoptionPlacement(down, revision()), { unavailable: true, owner: null });
  const odd = { loops: async () => { throw failure("network", 0, "", "m"); } };
  assert.deepEqual(await adoptionPlacement(odd, revision()), { unavailable: false, owner: null });
  assert.deepEqual(await adoptionPlacement({}, revision()), { unavailable: false, owner: null });
  const denied = { loops: async () => { throw failure("unauthorized", 401, "unauthorized", "m"); } };
  await assert.rejects(adoptionPlacement(denied, revision()), (e) => e.kind === "unauthorized");
  let counted = 0;
  const counting = { loops: async () => { counted += 1; return { loops: [] }; } };
  await adoptionPlacement(counting, revision({ operatorManaged: true }));
  await adoptionPlacement(counting, revision({ integrity: { status: "not_loadable" } }));
  assert.equal(counted, 0, "revisions that cannot be adopted need no lookup");
});

test("a created loop opens when the view is still current and does not when the user left", { timeout: 3000 }, async () => {
  for (const [alive, expected] of [[true, "#/loops/9"], [false, "#/start"]]) {
    reset();
    const calls = [];
    const wait = deferred();
    const client = { createLoop: async (body) => (calls.push(body), await wait.promise, { loop: { id: 9 } }) };
    const { form, inputs } = adoption(client, { live: () => alive });
    inputs[0].value = "  My loop ";
    inputs[1].value = "about";
    inputs[2].value = " first ";
    const sending = submit(form);
    wait.resolve();
    await sending;
    await later();
    assert.deepEqual(calls, [{ name: "My loop", description: "about", adopt: 7, note: "first" }]);
    assert.equal(window.location.hash, expected);
    assert.deepEqual(history.calls, []);
  }
});

test("a view left while the create request is in flight is not navigated afterwards", { timeout: 3000 }, async () => {
  reset();
  const wait = deferred();
  let stillHere = true;
  const client = { createLoop: async () => (await wait.promise, { loop: { id: 9 } }) };
  const { form } = adoption(client, { live: () => stillHere });
  const sending = submit(form);
  stillHere = false;
  window.location.hash = "#/runs";
  wait.resolve();
  await sending;
  await later();
  assert.equal(window.location.hash, "#/runs");
});

test("an empty name is refused at the field and nothing is sent", async () => {
  reset();
  const calls = [];
  const { form, inputs } = adoption({ createLoop: async (body) => calls.push(body) });
  inputs[0].value = "   ";
  await submit(form);
  assert.deepEqual(calls, []);
  assert.deepEqual(alerts(form), ["A loop needs a name."]);
  assert.equal(document.activeElement, inputs[0]);
});

test("each server refusal of an adoption renders its own state", async () => {
  const cases = [
    [failure("name_taken", 409, "loop_name_taken", "m"), "name", /already carries this name/],
    [failure("revision_in_loop", 409, "revision_in_loop", "the revision is already a member of loop 5"), "form", /This revision is already part of loop 5, so it cannot become another loop\./],
    [failure("operator_managed", 409, "operator_managed", "m"), "form", /task operator/],
    [failure("rejected", 422, "invalid_request", "the revision does not load now"), "form", /does not load now/],
    [failure("not_found", 404, "not_found", "m"), "form", /no longer exists/],
    [failure("graph_unavailable", 502, "graph_unavailable", "m"), "form", /unreachable/],
  ];
  for (const [error, where, pattern] of cases) {
    reset();
    const { form, inputs } = adoption({ createLoop: async () => { throw error; } });
    await submit(form);
    const shown = alerts(form);
    assert.equal(shown.length, 1, error.kind);
    assert.match(shown[0], pattern);
    const owner = findAll(form, (n) => n.getAttribute("role") === "alert" && !n.hidden)[0];
    assert.equal(owner.getAttribute("id") === "adopt-name-error", where === "name", error.kind);
    if (where === "name") assert.equal(document.activeElement, inputs[0]);
    const send = buttons(form, "Create loop")[0];
    assert.equal(send.disabled, error.kind === "revision_in_loop" || error.kind === "operator_managed", "a retry stays possible only where it can succeed");
    assert.equal(window.location.hash, "#/start");
  }
});

test("a rejected token during adoption goes to fail and nothing else is shown", async () => {
  reset();
  const { form, fails } = adoption({ createLoop: async () => { throw failure("unauthorized", 401, "unauthorized", "m"); } });
  await submit(form);
  assert.deepEqual(fails, ["unauthorized"]);
  assert.deepEqual(alerts(form), []);
});

test("a second submit while the first is in flight sends nothing", { timeout: 3000 }, async () => {
  reset();
  const wait = deferred();
  const calls = [];
  const { form } = adoption({ createLoop: async (body) => (calls.push(body), await wait.promise, { loop: { id: 9 } }) });
  const first = submit(form);
  assert.equal(buttons(form, "Create loop")[0].disabled, true);
  await submit(form);
  wait.resolve();
  await first;
  assert.equal(calls.length, 1);
});

test("the process view offers adoption for a loadable revision and withholds it for an operator-managed one", async () => {
  reset();
  const client = (revisionRead) => ({ process: async () => revisionRead, runs: async () => ({ runs: [], recording: {} }) });
  const free = await processView({ client: client(gangolfRevision()), fail: () => {}, live: () => true }, { id: "7", select: "", run: "" });
  assert.equal(buttons(free, "Create loop from this revision").length, 1);
  const managed = await processView({ client: client({ ...gangolfRevision(), operatorManaged: true }), fail: () => {}, live: () => true }, { id: "7", select: "", run: "" });
  assert.equal(buttons(managed, "Create loop from this revision").length, 0);
  assert.match(text(managed), /belongs to the task operator and cannot become a loop/);
  const broken = await processView({ client: client({ ...gangolfRevision(), integrity: { status: "not_loadable", message: "x" }, blueprint: null, members: [] }), fail: () => {}, live: () => true }, { id: "7", select: "", run: "" });
  assert.equal(buttons(broken, "Create loop from this revision").length, 0);
  assert.match(text(broken), /does not load/);
});

test("Escape cancels an open confirmation, returns focus to its trigger and sends nothing", async () => {
  reset();
  const client = loopClient();
  const view = await pageOf(client);
  const quiet = view.press("Escape");
  assert.equal(quiet.key, "Escape");
  makeButton(view, "r3").click();
  assert.equal(findAll(view, (n) => n.classes.has("confirm")).length, 1, "the scenario happened: a confirmation is open");
  view.press("Escape");
  assert.equal(findAll(view, (n) => n.classes.has("confirm")).length, 0);
  assert.equal(document.activeElement, makeButton(view, "r3"));
  assert.deepEqual(client.calls.filter((call) => call[0] === "setCurrent"), []);
});

test("the current revision card says a newer revision exists and names it", async () => {
  reset();
  assert.deepEqual(newerThanCurrent(loopRead(12)), ["r3"]);
  assert.deepEqual(newerThanCurrent(loopRead(11)), ["r3", "r2"]);
  assert.deepEqual(newerThanCurrent(loopRead(13)), []);
  const view = await pageOf(loopClient());
  const card = findAll(view, (n) => n.classes.has("loop-current"))[0];
  assert.match(text(findAll(card, (n) => n.classes.has("newer"))[0]), /^r3 is newer than the current revision and is not current\.$/);
  const latest = loopClient();
  latest.set(loopRead(13));
  const second = await pageOf(latest);
  assert.equal(findAll(second, (n) => n.classes.has("newer")).length, 0);
});

test("the current badge is set apart from the revision name", async () => {
  const view = await pageOf(loopClient());
  const cell = rowsOf(view)[1].children[0];
  assert.equal(text(cell), "r2 current");
  assert.equal(findAll(cell, (n) => n.classes.has("lead")).length, 1);
});

test("the document title carries the loop name and follows every re-read", async () => {
  reset();
  const titles = [];
  const client = loopClient();
  const view = await loopView({ client, fail: () => {}, title: (t) => titles.push(t) }, { id: "3" });
  assert.deepEqual(titles, ["Gangolf chat · Processor"]);
  makeButton(view, "r3").click();
  await buttons(view, "Make r3 current")[0].click();
  assert.equal(titles.length >= 2, true);
  assert.equal(titles.every((t) => t === "Gangolf chat · Processor"), true);
});

test("after make current the page shows what the server says now, not the stale answer to the write", async () => {
  reset();
  const stale = { ...loopRead(13), changedAt: "2026-12-03T10:00:00Z" };
  const fresher = { ...loopRead(13), changedAt: "2026-12-08T21:57:00Z" };
  const client = loopClient({ setCurrent: () => stale });
  client.loop = async (id) => (client.calls.push(["loop", id]), client.reads++ === 0 ? loopRead(12) : fresher);
  client.reads = 0;
  const view = await pageOf(client);
  makeButton(view, "r3").click();
  await buttons(view, "Make r3 current")[0].click();
  assert.match(text(findAll(view, (n) => n.classes.has("loop-current"))[0]), /2026-12-08 21:57 UTC/);
  assert.deepEqual(client.calls.map((call) => call[0]), ["loop", "setCurrent", "loop"]);
});

test("a failed re-read after a successful write falls back to the answer to the write", async () => {
  reset();
  const client = loopClient();
  const view = await pageOf(client);
  client.loop = async () => { throw failure("network", 0, "", "m"); };
  makeButton(view, "r3").click();
  await buttons(view, "Make r3 current")[0].click();
  assert.equal(text(findAll(view, (n) => n.getAttribute("role") === "status")[0]), "Success. r3 is now current.");
});

test("a refusal because the revision is in a loop is a sentence with a link to that loop", async () => {
  reset();
  const { form } = adoption({ createLoop: async () => { throw failure("revision_in_loop", 409, "revision_in_loop", "the revision is already a member of loop 568"); } });
  await submit(form);
  const shown = findAll(form, (n) => n.getAttribute("role") === "alert" && !n.hidden)[0];
  assert.match(text(shown), /^This revision is already part of loop 568, so it cannot become another loop\./);
  assert.equal(findAll(shown, (n) => n.tag === "a")[0].getAttribute("href"), "#/loops/568");
});
