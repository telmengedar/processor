import test from "node:test";
import assert from "node:assert/strict";
import { ApiError, createClient } from "../static/js/api.js";
import { edgeText, formatElapsed } from "../static/js/format.js";
import { createRunPager } from "../static/js/pager.js";
import { parseRoute, runHash, runsHash } from "../static/js/router.js";
import { fromBound, incompleteNotice, mayBeIncomplete, ordinalWord, rangeError, runQuery, statusTone, stepLabel, toBound, traceStory, usageText } from "../static/js/runmodel.js";
import { createTokenStore } from "../static/js/token.js";
import { gangolfRevision } from "./fixtures.mjs";
import { findAll, installFakeDom } from "./fakedom.mjs";

installFakeDom();
const { runsView, runView } = await import("../static/js/runs.js");
const { processView } = await import("../static/js/views.js");

const none = { enqueued: 5, written: 5, failed: 0, droppedQueueFull: 0, droppedShutdown: 0 };

function summary(n, status = "completed") {
  return { runId: `r${n}`, process: { id: 7, name: "Chat", hash: "sha256:abc" }, via: "workflow", startedAt: "2026-12-02T09:07:00Z", elapsedMs: 1500, status };
}

function clientOf(handlers) {
  const calls = [];
  const client = {
    runs: async (query) => {
      calls.push(query);
      return handlers.runs(query, calls.length);
    },
    run: async (id) => handlers.run(id),
    process: async (id) => handlers.process(id),
  };
  return { client, calls, fail: (e) => calls.push({ failed: e }) };
}

const text = (node) => node.textContent;
const rowOf = (view, ordinal) => findAll(view, (n) => n.tag === "tr" && n.dataset.ordinal === String(ordinal))[0];
const panelOf = (view) => findAll(view, (n) => n.classes.has("panel"))[0];
const badges = (root) => findAll(root, (n) => n.classes.has("badge")).map(text);

test("the incomplete notice appears exactly when a failure or drop counter is above zero", () => {
  assert.equal(mayBeIncomplete(none), false);
  assert.equal(mayBeIncomplete(undefined), false);
  for (const counter of ["failed", "droppedQueueFull", "droppedShutdown"]) {
    assert.equal(mayBeIncomplete({ ...none, [counter]: 1 }), true, counter);
  }
  assert.equal(mayBeIncomplete({ ...none, enqueued: 9, written: 4 }), false);
  assert.match(incompleteNotice({ ...none, failed: 2, droppedShutdown: 3 }), /2 failed to write, 3 dropped at shutdown/);
  assert.equal(incompleteNotice({ ...none, droppedQueueFull: 4 }), "This list may be incomplete: since the service started, 4 dropped because the queue was full.");
  assert.equal(incompleteNotice({ ...none, failed: 1 }), "This list may be incomplete: since the service started, 1 failed to write.");
  assert.equal(incompleteNotice({ ...none, droppedShutdown: 2 }), "This list may be incomplete: since the service started, 2 dropped at shutdown.");
});

test("an unknown or unrecognised status never takes the completed tone", () => {
  assert.equal(statusTone("completed"), "ok");
  assert.equal(statusTone("failed"), "bad");
  assert.equal(statusTone("unknown"), "warn");
  assert.equal(statusTone("mystery"), "warn");
});

test("a running or interrupted run is offered as a filter, warns and shows no elapsed time", async () => {
  for (const status of ["running", "interrupted"]) {
    assert.equal(parseRoute(`#/runs?status=${status}`).status, status);
    const c = clientOf({ runs: () => ({ runs: [{ ...summary(1, status), elapsedMs: 0 }], recording: none }) });
    const view = await runsView(c, { id: "", status, from: "", to: "" });
    assert.equal(c.calls[0].status, status);
    assert.deepEqual(badges(view), [status]);
    assert.ok(findAll(view, (n) => n.tag === "option").some((o) => text(o).toLowerCase() === status), status);
    assert.ok(!text(view).includes("0 ms"), status);
    const detail = await runView(clientOf({ run: () => record({ status, elapsedMs: 0, process: { id: 7, name: "", hash: "" }, trace: [], output: undefined }) }), { runId: "abc", step: "" });
    assert.ok(!text(detail).includes("elapsed "), status);
    assert.ok(!text(detail).includes("hash "), status);
  }
});

test("day filters become UTC bounds and the query keeps only what is set", () => {
  assert.equal(fromBound("2026-12-01"), "2026-12-01T00:00:00Z");
  assert.equal(toBound("2026-12-01"), "2026-12-02T00:00:00Z");
  assert.equal(toBound("2026-12-31"), "2027-01-01T00:00:00Z");
  assert.equal(toBound("2028-02-28"), "2028-02-29T00:00:00Z");
  assert.equal(toBound("2026-02-31"), "");
  assert.equal(fromBound("2026-12-02"), toBound("2026-12-01"));
  assert.equal(fromBound(""), "");
  assert.deepEqual(runQuery({ id: "7", status: "failed", from: "2026-12-01", to: "" }), { process: "7", status: "failed", from: "2026-12-01T00:00:00Z", to: "" });
  assert.deepEqual(runQuery({ id: "", status: "", from: "", to: "2026-12-05" }), { process: "", status: "", from: "", to: "2026-12-06T00:00:00Z" });
});

test("run routes carry their filter and step, drop invalid values and round-trip", () => {
  assert.deepEqual(parseRoute("#/processes/7/runs?status=failed&from=2026-12-01&to=2026-12-02"), { name: "runs", id: "7", status: "failed", from: "2026-12-01", to: "2026-12-02" });
  assert.deepEqual(parseRoute("#/runs?status=bogus&from=yesterday&to=2026-02-31"), { name: "runs", id: "", status: "", from: "", to: "" });
  assert.deepEqual(parseRoute("#/runs/abc?step=3"), { name: "run", runId: "abc", step: "3" });
  assert.deepEqual(parseRoute("#/runs/abc?step=0"), { name: "run", runId: "abc", step: "" });
  const filter = { status: "unknown", from: "2026-12-01", to: "" };
  assert.deepEqual(parseRoute(runsHash("7", filter)), { name: "runs", id: "7", ...{ status: "unknown", from: "2026-12-01", to: "" } });
  assert.equal(runsHash(""), "#/runs");
  assert.equal(runHash("abc", "2"), "#/runs/abc?step=2");
  assert.equal(runHash("abc"), "#/runs/abc");
});

test("elapsed times, edges, usage and step labels format for display", () => {
  assert.equal(formatElapsed(450), "450 ms");
  assert.equal(formatElapsed(1800), "1.8 s");
  assert.equal(formatElapsed(125000), "2 min 5 s");
  assert.equal(formatElapsed(999), "999 ms");
  assert.equal(formatElapsed(1000), "1.0 s");
  assert.equal(formatElapsed(59949), "59.9 s");
  assert.equal(formatElapsed(59960), "1 min 0 s");
  assert.equal(formatElapsed(119600), "2 min 0 s");
  assert.equal(formatElapsed(undefined), "");
  assert.equal(edgeText({ context: '{"kind":"process-transition","default":true}' }), "default");
  assert.equal(edgeText({ context: '{"name":"retry","kind":"process-transition"}' }), "retry");
  assert.equal(edgeText({ context: '{"kind":"process-transition","when":{"path":"kind","equals":"tool"}}' }), 'kind = "tool"');
  assert.equal(edgeText({ context: "not json" }), "not json");
  for (const raw of ["5", "null", '"text"', "[1]", "true"]) assert.equal(edgeText({ context: raw }), raw, raw);
  assert.equal(edgeText({ context: "" }), "unconditional");
  assert.equal(usageText({ usage: { inTokens: 980, outTokens: 70 } }), "980 in / 70 out");
  assert.equal(usageText({}), "");
  assert.equal(stepLabel([{ stepId: 5, key: "check" }], 5), "check (5)");
  assert.equal(stepLabel([], 9), "9");
});

test("the run client sends the filters and the run id, and the token stays in the header", async () => {
  const urls = [];
  const tokenStore = createTokenStore({ getItem: () => "secret", setItem() {}, removeItem() {} });
  const fetch = async (url, init) => {
    urls.push({ url, auth: init.headers.Authorization });
    return { ok: true, status: 200, json: async () => ({}) };
  };
  const client = createClient({ fetch, tokenStore });
  await client.runs({ cursor: 20, process: 7, status: "failed", from: "2026-12-01T00:00:00Z" });
  await client.runs();
  await client.run("a/b");
  assert.equal(urls[0].url, "/workflow/runs?count=20&continue=20&process=7&status=failed&from=2026-12-01T00%3A00%3A00Z");
  assert.equal(urls[1].url, "/workflow/runs?count=20");
  assert.equal(urls[2].url, "/workflow/runs/a%2Fb");
  assert.ok(urls.every((u) => u.auth === "Bearer secret" && !u.url.includes("secret")));
});

test("the run pager follows continue and drops a response from a replaced filter", async () => {
  const pending = [];
  const pager = createRunPager((query) => new Promise((resolve) => pending.push({ query, resolve })));
  const first = pager.reset({ status: "failed" });
  pending[0].resolve({ runs: [1], continue: 20, recording: none });
  assert.deepEqual(await first, { runs: [1], hasMore: true, recording: none });
  const more = pager.more();
  assert.deepEqual(pending[1].query, { status: "failed", cursor: 20 });
  const replaced = pager.reset({ status: "unknown" });
  pending[1].resolve({ runs: [2], recording: none });
  assert.equal(await more, null);
  pending[2].resolve({ runs: [3], recording: none });
  assert.deepEqual(await replaced, { runs: [3], hasMore: false, recording: none });
});

test("the runs list shows the notice only for a lossy recorder and pages with continue", async () => {
  const lossy = clientOf({ runs: (query, n) => (n === 1 ? { runs: [summary(1), summary(2, "unknown")], continue: 2, recording: { ...none, droppedQueueFull: 1 } } : { runs: [summary(3, "failed")], recording: { ...none, droppedQueueFull: 1 } }) });
  const view = await runsView(lossy, { id: "", status: "", from: "", to: "" });
  const [notice] = findAll(view, (n) => n.classes.has("notice"));
  assert.equal(notice.hidden, false);
  assert.match(text(notice), /may be incomplete/);
  assert.deepEqual(badges(view), ["completed", "unknown"]);
  assert.equal(findAll(view, (n) => n.tag === "tbody")[0].children.length, 2);
  const [more] = findAll(view, (n) => n.tag === "button" && text(n) === "Load more");
  assert.equal(more.hidden, false);
  await more.click();
  await new Promise((resolve) => setImmediate(resolve));
  assert.equal(findAll(view, (n) => n.tag === "tbody")[0].children.length, 3);
  assert.equal(lossy.calls[1].cursor, 2);
  assert.equal(more.hidden, true);

  const clean = clientOf({ runs: () => ({ runs: [summary(1)], recording: none }) });
  const calm = await runsView(clean, { id: "7", status: "failed", from: "", to: "" });
  assert.equal(clean.calls[0].process, "7");
  assert.equal(clean.calls[0].status, "failed");
  assert.equal(findAll(calm, (n) => n.classes.has("notice"))[0].hidden, true);
});

test("an unknown status row reads unknown, never completed", async () => {
  const c = clientOf({ runs: () => ({ runs: [summary(1, "unknown")], recording: none }) });
  const view = await runsView(c, { id: "", status: "", from: "", to: "" });
  assert.deepEqual(badges(view), ["unknown"]);
});

test("an empty list says nothing was recorded yet, or that the filters match nothing", async () => {
  const c = clientOf({ runs: () => ({ runs: [], recording: none }) });
  const plain = await runsView(c, { id: "", status: "", from: "", to: "" });
  assert.match(text(plain), /No recorded runs yet; recording started at deployment/);
  const narrowed = await runsView(c, { id: "", status: "failed", from: "", to: "" });
  assert.match(text(narrowed), /No recorded run matches these filters/);
});

test("runs_unavailable renders a normal notice, any other failure propagates", async () => {
  const off = clientOf({ runs: () => Promise.reject(new ApiError("runs_unavailable", 503, "runs_unavailable", "x")) });
  const view = await runsView(off, { id: "", status: "", from: "", to: "" });
  assert.match(text(view), /Run recording is not configured on this instance/);
  const broken = clientOf({ runs: () => Promise.reject(new ApiError("graph_unavailable", 502, "graph_unavailable", "x")) });
  await assert.rejects(runsView(broken, { id: "", status: "", from: "", to: "" }), (e) => e.kind === "graph_unavailable");
});

function record(extra = {}) {
  return {
    runId: "abc",
    process: { id: 7, name: "Chat", hash: "sha256:abc" },
    via: "workflow",
    startedAt: "2026-12-02T09:07:00Z",
    elapsedMs: 1500,
    status: "completed",
    arguments: { a: 1 },
    output: { reply: "x" },
    trace: [
      { ordinal: 1, stepId: 11, key: "assess", kind: "judgement", outcome: "completed", elapsedMs: 5, context: [{ key: "persona", node: 4, hash: "sha256:aa", included: true }, { key: "history", node: 5, hash: "sha256:bb", included: false }], offered: [4, 5], edge: { sourceId: 11, targetId: 12, linkType: "U", context: '{"default":true}' } },
      { ordinal: 2, stepId: 12, key: "finish", kind: "return", outcome: "returned", elapsedMs: 5, context: null, offered: null },
    ],
    ...extra,
  };
}

test("truncation markers appear exactly when the flags are set", async () => {
  const plain = await runView(clientOf({ run: () => record() }), { runId: "abc", step: "" });
  assert.ok(!badges(plain).includes("truncated"));
  const cut = await runView(clientOf({ run: () => record({ arguments: '{"a":', argumentsTruncated: true }) }), { runId: "abc", step: "" });
  assert.equal(badges(cut).filter((b) => b === "truncated").length, 1);
  const both = await runView(clientOf({ run: () => record({ argumentsTruncated: true, outputTruncated: true }) }), { runId: "abc", step: "" });
  assert.equal(badges(both).filter((b) => b === "truncated").length, 2);
});

test("selecting a trace row shows each admission as included or cut with the cut ones first, and the edge taken", async () => {
  const view = await runView(clientOf({ run: () => record() }), { runId: "abc", step: "" });
  assert.match(text(view), /Select a trace row/);
  rowOf(view, 1).click();
  const panel = panelOf(view);
  assert.deepEqual(badges(panel), ["cut", "included"]);
  assert.match(text(panel), /1 included, 1 cut/);
  assert.match(text(panel), /default → finish \(12\)/);
  assert.match(text(panel), /4, 5/);
  assert.equal(rowOf(view, 1).querySelector("button").getAttribute("aria-pressed"), "true");
  rowOf(view, 2).click();
  assert.match(text(panelOf(view)), /No context admissions were recorded for this step/);
  assert.equal(rowOf(view, 1).querySelector("button").getAttribute("aria-pressed"), "false");
});

test("offered tools are named from the process revision, falling back to the id", async () => {
  const revision = { process: { id: 7, hash: "sha256:abc" }, integrity: { status: "not_loadable" }, blueprint: { nodes: [{ symbol: "search", name: "Search the web" }] }, provenance: { search: { node: 4 } } };
  const named = await runView(clientOf({ run: () => record(), process: () => revision }), { runId: "abc", step: "1" });
  assert.match(text(panelOf(named)), /Search the web \(4\), 5/);
  const failing = await runView(clientOf({ run: () => record(), process: () => Promise.reject(new ApiError("graph_unavailable", 502, "", "x")) }), { runId: "abc", step: "1" });
  assert.match(text(panelOf(failing)), /4, 5/);
  const members = await runView(clientOf({ run: () => record(), process: () => ({ process: { id: 7, hash: "sha256:abc" }, integrity: { status: "not_loadable" }, members: [{ id: 5, name: "Persona" }] }) }), { runId: "abc", step: "1" });
  assert.match(text(panelOf(members)), /4, Persona \(5\)/);
});

test("the process is read once per run view, to lay the run over its graph, whether or not a step offered anything", async () => {
  const fetched = [];
  const quiet = record({ trace: [{ ordinal: 1, stepId: 1, key: "a", kind: "code", outcome: "completed", elapsedMs: 1, context: [], offered: [] }] });
  await runView(clientOf({ run: () => quiet, process: (id) => fetched.push(id) && Promise.reject(new ApiError("graph_unavailable", 502, "", "x")) }), { runId: "abc", step: "" });
  assert.deepEqual(fetched, [7]);
});

function looping() {
  const edge = (to) => ({ sourceId: 0, targetId: to, linkType: "U", context: '{"default":true}' });
  const row = (ordinal, stepId, key, to) => ({ ordinal, stepId, key, kind: "action", outcome: "completed", elapsedMs: 1, context: [], offered: [], ...(to ? { edge: edge(to) } : {}) });
  return record({ trace: [row(1, 1, "start", 2), row(2, 2, "act", 3), row(3, 3, "check", 2), row(4, 2, "act", 3), row(5, 3, "check", 2), row(6, 2, "act", 3), row(7, 3, "check", 4), row(8, 4, "done")] });
}

test("repeated steps show their visit number and only the edge that goes back is marked, the same on every visit", async () => {
  const view = await runView(clientOf({ run: () => looping() }), { runId: "abc", step: "" });
  assert.match(text(rowOf(view, 1)), /start.*→ act/);
  assert.match(text(rowOf(view, 2)), /act1st visit/);
  assert.match(text(rowOf(view, 4)), /act2nd visit/);
  assert.match(text(rowOf(view, 6)), /act3rd visit/);
  for (const ordinal of [3, 5]) assert.match(text(rowOf(view, ordinal)), /↩ loop back to act/, String(ordinal));
  for (const ordinal of [2, 4, 6]) assert.match(text(rowOf(view, ordinal)), /→ check/, String(ordinal));
  assert.match(text(rowOf(view, 7)), /→ done/);
  assert.match(text(rowOf(view, 8)), /end of run/);
  assert.ok(!/visit/.test(text(rowOf(view, 1))));
  assert.deepEqual([1, 2, 3, 4, 5, 6, 7, 8].map((o) => rowOf(view, o).classes.has("loopback")), [false, false, true, false, true, false, false, false]);
});

test("the Gangolf tool cycle has exactly one loop back, on assess_again going to execute_tool, on every visit", () => {
  const row = (ordinal, stepId, to) => ({ ordinal, stepId, key: `s${stepId}`, edge: { targetId: to } });
  const trace = [row(1, 1, 2), row(2, 2, 3), row(3, 3, 4), row(4, 4, 5), row(5, 5, 3), row(6, 3, 4), row(7, 4, 5), row(8, 5, 6), row(9, 6, 7)];
  assert.deepEqual(traceStory(trace).map((s) => s.next.loopBack), [false, false, false, false, true, false, false, false, false]);
});

test("after a visit limit the edge target is not navigable when the handler row followed instead of the target", async () => {
  const row = (ordinal, stepId, key, to, extra = {}) => ({ ordinal, stepId, key, kind: "code", outcome: "completed", elapsedMs: 1, context: [], offered: [], ...(to ? { edge: { targetId: to, context: '{"default":true}' } } : {}), ...extra });
  const trace = [row(1, 10, "attempt", 11), row(2, 11, "check", 10), row(3, 10, "attempt", 11), row(4, 99, "on_error", 0, { exception: true })];
  assert.equal(traceStory(trace)[2].next.ordinal, null);
  assert.equal(traceStory(trace)[0].next.ordinal, 2);
  const stopped = await runView(clientOf({ run: () => record({ trace }) }), { runId: "abc", step: "3" });
  assert.equal(findAll(panelOf(stopped), (n) => n.getAttribute("data-action") === "edge").length, 0);
  assert.match(text(panelOf(stopped)), /→ check/);
  const first = await runView(clientOf({ run: () => record({ trace }) }), { runId: "abc", step: "1" });
  assert.equal(findAll(panelOf(first), (n) => n.getAttribute("data-action") === "edge").length, 1);
});

test("a step whose edge points to itself is a loop-back", () => {
  const trace = [{ ordinal: 1, stepId: 1, key: "a", edge: { targetId: 2 } }, { ordinal: 2, stepId: 2, key: "b", edge: { targetId: 2 } }, { ordinal: 3, stepId: 2, key: "b", edge: { targetId: 3 } }];
  assert.deepEqual(traceStory(trace).map((s) => s.next.loopBack), [false, true, false]);
});

test("a next step that never appears in the trace is named as a step id, not a bare number", async () => {
  const lone = record({ trace: [{ ordinal: 1, stepId: 1, key: "a", kind: "code", outcome: "completed", elapsedMs: 1, context: [], offered: [], edge: { targetId: 558, context: '{"default":true}' } }] });
  const view = await runView(clientOf({ run: () => lone }), { runId: "abc", step: "1" });
  assert.match(text(rowOf(view, 1)), /→ step 558/);
  assert.match(text(panelOf(view)), /default → step 558/);
});

test("a row without an edge names the row that followed", () => {
  const stories = traceStory([{ stepId: 1, key: "a" }, { stepId: 2, key: "b", ordinal: 2 }]);
  assert.equal(stories[0].next.key, "b");
  assert.equal(stories[0].next.loopBack, false);
  assert.equal(stories[1].next, null);
});

test("visit words follow English ordinals", () => {
  assert.deepEqual([1, 2, 3, 4, 11, 12, 13, 21, 22, 112].map(ordinalWord), ["1st", "2nd", "3rd", "4th", "11th", "12th", "13th", "21st", "22nd", "112th"]);
});

test("Previous, Next and the edge target move the selection and keep focus on a live control", async () => {
  const view = await runView(clientOf({ run: () => looping() }), { runId: "abc", step: "2" });
  const action = (name) => findAll(panelOf(view), (n) => n.getAttribute("data-action") === name)[0];
  assert.equal(action("prev").disabled, false);
  action("next").click();
  assert.match(text(panelOf(view)), /^3\. check/);
  assert.equal(document.activeElement.getAttribute("data-action"), "next");
  action("edge").click();
  assert.match(text(panelOf(view)), /^4\. act/);
  action("prev").click();
  action("prev").click();
  action("prev").click();
  assert.match(text(panelOf(view)), /^1\. start/);
  assert.equal(action("prev").disabled, true);
  assert.equal(document.activeElement.tag, "h2");
});

test("Down, Up, j, k and Escape walk and clear the selection from the trace", async () => {
  const view = await runView(clientOf({ run: () => looping() }), { runId: "abc", step: "" });
  const layout = findAll(view, (n) => n.classes.has("run-layout"))[0];
  history.calls.length = 0;
  assert.equal(layout.press("ArrowUp").defaultPrevented, true);
  assert.equal(rowOf(view, 1).classes.has("selected"), false);
  layout.press("ArrowDown");
  assert.equal(rowOf(view, 1).classes.has("selected"), true);
  assert.equal(document.activeElement, rowOf(view, 1).querySelector("button"));
  layout.press("j");
  layout.press("j");
  assert.equal(rowOf(view, 3).classes.has("selected"), true);
  layout.press("k");
  assert.equal(rowOf(view, 2).classes.has("selected"), true);
  for (let i = 0; i < 12; i += 1) layout.press("ArrowDown");
  assert.equal(rowOf(view, 8).classes.has("selected"), true);
  assert.deepEqual(history.calls.at(-1), [null, "", "#/runs/abc?step=8"]);
  layout.press("Escape");
  assert.equal(rowOf(view, 6).classes.has("selected"), false);
  assert.deepEqual(history.calls.at(-1), [null, "", "#/runs/abc"]);
  assert.match(text(panelOf(view)), /Select a trace row/);
});

test("Escape from the panel moves focus to the cleared panel's heading", async () => {
  const view = await runView(clientOf({ run: () => looping() }), { runId: "abc", step: "2" });
  const layout = findAll(view, (n) => n.classes.has("run-layout"))[0];
  panelOf(view).querySelector("button").focus();
  layout.press("Escape");
  assert.equal(document.activeElement.tag, "h2");
});

test("a deep link scrolls its row into view after the view is built, and a user selection keeps it in view", async () => {
  globalThis.scrolled.length = 0;
  const view = await runView(clientOf({ run: () => looping() }), { runId: "abc", step: "4" });
  const mine = () => globalThis.scrolled.filter(([element]) => element === rowOf(view, 4));
  assert.deepEqual(mine(), []);
  history.calls.length = 0;
  await new Promise((resolve) => setTimeout(resolve, 5));
  assert.deepEqual(history.calls, []);
  assert.equal(mine().length, 1);
  assert.equal(mine()[0][1].block, "center");
  rowOf(view, 5).click();
  assert.equal(globalThis.scrolled.at(-1)[0], rowOf(view, 5));
});

test("a To date before the From date is refused with a message and nothing is fetched", async () => {
  assert.match(rangeError("2026-12-05", "2026-12-01"), /To date is before the From date/);
  assert.equal(rangeError("2026-12-01", "2026-12-01"), "");
  assert.equal(rangeError("2026-12-01", ""), "");
  const c = clientOf({ runs: () => ({ runs: [summary(1)], recording: none }) });
  const view = await runsView(c, { id: "", status: "", from: "2026-12-05", to: "2026-12-01" });
  assert.equal(c.calls.length, 0);
  const [problem] = findAll(view, (n) => n.classes.has("field-error"));
  assert.equal(problem.hidden, false);
  assert.match(text(problem), /To date is before the From date/);
  const ok = await runsView(c, { id: "", status: "", from: "2026-12-01", to: "2026-12-01" });
  assert.equal(c.calls.length, 1);
  assert.equal(findAll(ok, (n) => n.classes.has("field-error"))[0].hidden, true);
});

test("the run detail shows the unconfigured-recording notice and lets a missing run propagate", async () => {
  const off = await runView(clientOf({ run: () => Promise.reject(new ApiError("runs_unavailable", 503, "runs_unavailable", "x")) }), { runId: "abc", step: "" });
  assert.match(text(off), /Run recording is not configured on this instance/);
  await assert.rejects(runView(clientOf({ run: () => Promise.reject(new ApiError("not_found", 404, "not_found", "x")) }), { runId: "abc", step: "" }), (e) => e.kind === "not_found");
});

test("a run error and an empty trace are shown", async () => {
  const view = await runView(clientOf({ run: () => record({ status: "failed", error: { code: "script_failed", message: "boom" }, trace: [] }) }), { runId: "abc", step: "" });
  assert.match(text(view), /script_failed/);
  assert.match(text(view), /This run recorded no steps/);
  assert.ok(badges(view).includes("failed"));
});

test("the error code shows in the list row and in the trace row", async () => {
  const failed = { ...summary(1, "failed"), errorCode: "script_failed" };
  const list = await runsView(clientOf({ runs: () => ({ runs: [failed], recording: none }) }), { id: "", status: "", from: "", to: "" });
  const [row] = findAll(list, (n) => n.tag === "tbody")[0].children;
  assert.match(text(row), /script_failed/);
  const withError = record({ trace: [{ ordinal: 1, stepId: 1, key: "k", kind: "code", outcome: "failed", elapsedMs: 1, context: [], offered: [], error: { code: "step_broke", message: "m" } }] });
  const detail = await runView(clientOf({ run: () => withError }), { runId: "abc", step: "" });
  const [traceRow] = findAll(detail, (n) => n.tag === "tbody")[0].children;
  assert.match(text(traceRow), /step_broke/);
});

test("a run recorded with a null trace shows no steps instead of failing", async () => {
  const view = await runView(clientOf({ run: () => record({ trace: null }) }), { runId: "abc", step: "" });
  assert.match(text(view), /Trace \(0 steps\)/);
  assert.match(text(view), /This run recorded no steps/);
});

test("building a run view writes nothing to the history, even when its fetch resolves late", async () => {
  history.calls.length = 0;
  let release;
  const slow = clientOf({ run: () => new Promise((resolve) => (release = resolve)) });
  const building = runView(slow, { runId: "abc", step: "2" });
  assert.deepEqual(history.calls, []);
  release(record());
  const view = await building;
  assert.deepEqual(history.calls, []);
  assert.match(text(panelOf(view)), /2\. finish/);
  rowOf(view, 1).click();
  assert.deepEqual(history.calls, [[null, "", "#/runs/abc?step=1"]]);
});

test("building a process view writes nothing to the history, even when its fetch resolves late", async () => {
  history.calls.length = 0;
  let release;
  const slow = { process: () => new Promise((resolve) => (release = resolve)) };
  const building = processView({ client: slow }, { id: "7", select: "recall_context" });
  assert.deepEqual(history.calls, []);
  release(gangolfRevision());
  const view = await building;
  assert.deepEqual(history.calls, []);
  assert.match(text(view), /recall_context/);
  const [pick] = findAll(view, (n) => n.tag === "button" && n.dataset.symbol === "recall_context");
  pick.click();
  assert.deepEqual(history.calls, [[null, "", "#/processes/7?select=recall_context"]]);
});
