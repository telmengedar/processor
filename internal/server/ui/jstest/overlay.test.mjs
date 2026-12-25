import test from "node:test";
import assert from "node:assert/strict";
import { ApiError } from "../static/js/api.js";
import { buildModel } from "../static/js/model.js";
import { layout } from "../static/js/layout.js";
import { buildOverlay, landedText, nextVisit, overlayFacts, overlayVerdict, summaryText, takenText, visitText } from "../static/js/overlay.js";
import { traceStory } from "../static/js/runmodel.js";
import { parseRoute, processHash } from "../static/js/router.js";
import { GANGOLF_TOOL_RUN, gangolfRevision, runOver } from "./fixtures.mjs";
import { findAll, installFakeDom } from "./fakedom.mjs";

installFakeDom();
const { runView } = await import("../static/js/runs.js");
const { processView } = await import("../static/js/views.js");

const text = (node) => node.textContent;
const nodeOf = (view, symbol) => findAll(view, (n) => n.dataset.symbol === symbol && n.getAttribute("role") === "button")[0];
const selectedRow = (view) => findAll(view, (n) => n.tag === "tr" && n.classes.has("selected")).map((n) => n.dataset.ordinal);
const selectedNodes = (view) => findAll(view, (n) => n.getAttribute("role") === "button" && n.classes.has("selected")).map((n) => n.dataset.symbol);
const rowOf = (view, ordinal) => findAll(view, (n) => n.tag === "tr" && n.dataset.ordinal === String(ordinal))[0];
const currentEdges = (view) => findAll(view, (n) => n.classes.has("edge") && n.classes.has("current"));
const statusOf = (view) => text(findAll(view, (n) => n.getAttribute("role") === "status" && n.classes.has("muted"))[0]);

function modelOf() {
  const revision = gangolfRevision();
  const model = buildModel(revision);
  return { revision, model, placed: layout(model) };
}

function clientFor(revision, record, extra = {}) {
  return { run: async () => record, process: async () => revision, runs: async () => ({ runs: [] }), ...extra };
}

test("the verdict lets a run through only when the revision is loadable, of the same process and of the same hash", () => {
  const { revision } = modelOf();
  const record = runOver(revision, GANGOLF_TOOL_RUN);
  assert.deepEqual(overlayVerdict({ revision, failure: null, record }), { ok: true, code: "", message: "" });
  const changed = overlayVerdict({ revision, failure: null, record: { ...record, process: { ...record.process, hash: "sha256:" + "f".repeat(64) } } });
  assert.equal(changed.ok, false);
  assert.equal(changed.code, "hash-mismatch");
  assert.match(changed.message, /The process has changed since this run/);
  assert.match(changed.message, /ffffffffff/);
  assert.match(changed.message, /abc/);
  const shared = "sha256:" + "a".repeat(20);
  const twins = overlayVerdict({ revision: { ...revision, process: { ...revision.process, hash: shared + "1" } }, failure: null, record: { ...record, process: { ...record.process, hash: shared + "2" } } });
  assert.equal(twins.code, "hash-mismatch");
  assert.ok(twins.message.includes(`hash ${shared}2, but this process now has ${shared}1.`));
  const none = overlayVerdict({ revision, failure: null, record: { ...record, process: { ...record.process, hash: "" } } });
  assert.equal(none.code, "no-hash");
  assert.equal(overlayVerdict({ revision, failure: null, record: { ...record, process: { ...record.process, id: 8 } } }).code, "other-process");
  const broken = overlayVerdict({ revision: { ...revision, integrity: { status: "not_loadable", code: "member_drift", message: "a member changed" }, blueprint: undefined }, failure: null, record });
  assert.equal(broken.code, "not-loadable");
  assert.match(broken.message, /member_drift: a member changed/);
});

test("an ordinary hash mismatch names both hashes in their short forms, not the full digests", () => {
  const { revision } = modelOf();
  const record = runOver(revision, GANGOLF_TOOL_RUN);
  const full = "sha256:" + "f".repeat(64);
  const changed = overlayVerdict({ revision, failure: null, record: { ...record, process: { ...record.process, hash: full } } });
  assert.equal(changed.code, "hash-mismatch");
  assert.ok(changed.message.includes(`the run recorded revision hash ${"f".repeat(12)}\u2026, but this process now has abc.`));
  assert.ok(!changed.message.includes("f".repeat(13)));
});

test("a revision that is gone or cannot be read is told apart", () => {
  const { record } = { record: runOver(gangolfRevision(), ["recall_context"]) };
  const gone = overlayVerdict({ revision: null, failure: new ApiError("not_found", 404, "", "x"), record });
  assert.equal(gone.code, "gone");
  assert.match(gone.message, /no longer exists/);
  const down = overlayVerdict({ revision: null, failure: new ApiError("network", 0, "", "x"), record });
  assert.equal(down.code, "unreadable");
  assert.match(down.message, /Cannot reach the service/);
  assert.equal(overlayVerdict({ revision: null, failure: null, record }).code, "unreadable");
});

test("visit counts equal the rows per step, taken counts equal the trace edges, and the loop-back is the one back edge", () => {
  const { revision, model, placed } = modelOf();
  const record = runOver(revision, GANGOLF_TOOL_RUN);
  const overlay = buildOverlay(model, record);
  assert.equal(overlay.ok, true);
  assert.equal(record.trace.length, 12);
  assert.deepEqual([...overlay.visits].map(([symbol, ordinals]) => [symbol, ordinals.length]), [["recall_context", 1], ["assess_situation", 1], ["execute_tool", 2], ["refresh_context", 2], ["assess_again", 2], ["load_persona", 1], ["compose_response", 1], ["check_draft", 1], ["return_draft", 1]]);
  assert.deepEqual(overlay.visits.get("execute_tool"), [3, 6]);
  const facts = overlayFacts(model, placed, overlay);
  assert.equal(facts.taken, record.trace.filter((row) => row.edge).length);
  assert.equal(facts.taken, 11);
  assert.equal(facts.visited, 9);
  assert.equal(facts.steps, 12);
  assert.equal(facts.loopBacks, 1);
  const back = facts.list.filter((item) => item.back);
  assert.deepEqual(back.map((item) => `${item.from}>${item.to}`), ["assess_again>execute_tool"]);
  assert.deepEqual(back[0].ordinals, [5]);
  assert.equal(overlay.rowTransition.get("5"), model.transitions.find((t) => t.from === "assess_again" && t.to === "execute_tool").index);
  assert.equal(overlay.rowTransition.has("12"), false);
  assert.deepEqual(overlay.end, { symbol: "return_draft", ordinal: 12, status: "completed" });
  assert.equal(overlay.failed.size, 0);
  assert.equal(summaryText(facts, overlay), "Visited 9 of 12 steps; 11 transitions (1 loop-back); ended at return_draft.");
});

test("a failed run marks the failing step and where it ended", () => {
  const { revision, model, placed } = modelOf();
  const record = runOver(revision, ["recall_context", "assess_situation"], { status: "failed" });
  record.trace[1].error = { code: "model_failed", message: "m" };
  const overlay = buildOverlay(model, record);
  assert.deepEqual([...overlay.failed], ["assess_situation"]);
  assert.deepEqual(overlay.end, { symbol: "assess_situation", ordinal: 2, status: "failed" });
  assert.match(summaryText(overlayFacts(model, placed, overlay), overlay), /failed at assess_situation\.$/);
  const unknown = buildOverlay(model, runOver(revision, ["recall_context"], { status: "" }));
  assert.equal(unknown.end.status, "unknown");
  assert.match(summaryText(overlayFacts(model, placed, unknown), unknown), /ended \(status unknown\) at recall_context\.$/);
});

test("a trace row naming a step the revision lacks refuses the overlay and names the step", () => {
  const { revision, model } = modelOf();
  const record = runOver(revision, GANGOLF_TOOL_RUN);
  record.trace[4] = { ...record.trace[4], stepId: 999999, key: "ghost" };
  const overlay = buildOverlay(model, record);
  assert.equal(overlay.ok, false);
  assert.match(overlay.message, /step 999999 \(ghost\)/);
});

test("an edge between steps joined by several transitions resolves by its recorded context, and an undecidable one is left out and counted", () => {
  const revision = {
    process: { id: 3, name: "p", hash: "sha256:h" },
    integrity: { status: "loadable" },
    blueprint: {
      entry: "a",
      nodes: [{ symbol: "a", type: "process-step", name: "a", body: { kind: "action" } }, { symbol: "b", type: "process-step", name: "b", body: { kind: "action" } }],
      edges: [{ from: "a", to: "b", when: { path: "k", equals: 1 } }, { from: "a", to: "b", when: { path: "k", equals: 2 } }],
    },
    provenance: { a: { node: 10 }, b: { node: 11 } },
  };
  const model = buildModel(revision);
  const row = (context) => ({ ordinal: 1, stepId: 10, key: "a", edge: { sourceId: 10, targetId: 11, context }, context: [], offered: [] });
  const end = { ordinal: 2, stepId: 11, key: "b", context: [], offered: [] };
  const second = buildOverlay(model, { trace: [row(JSON.stringify({ when: { path: "k", equals: 2 } })), end] });
  assert.deepEqual([...second.taken.keys()], [1]);
  assert.equal(second.unplaced, 0);
  const unreadable = buildOverlay(model, { trace: [row("not json"), end] });
  assert.equal(unreadable.taken.size, 0);
  assert.equal(unreadable.unplaced, 1);
});

test("a click on a step lands on the first visit, then the next, wrapping, and on nothing for a step never visited", () => {
  assert.deepEqual(nextVisit([3, 6], ""), { ordinal: 3, index: 1, of: 2 });
  assert.deepEqual(nextVisit([3, 6], "3"), { ordinal: 6, index: 2, of: 2 });
  assert.deepEqual(nextVisit([3, 6], "6"), { ordinal: 3, index: 1, of: 2 });
  assert.deepEqual(nextVisit([3, 6], "4"), { ordinal: 3, index: 1, of: 2 });
  assert.deepEqual(nextVisit([4], "4"), { ordinal: 4, index: 1, of: 1 });
  assert.equal(nextVisit([], "4"), null);
  assert.equal(visitText([]), "not visited by this run");
  assert.equal(visitText([2]), "visited once");
  assert.equal(visitText([2, 5, 9]), "visited 3 times");
  assert.equal(landedText("execute_tool", { ordinal: 6, index: 2, of: 2 }), "execute_tool: 2nd of 2 visits, trace step 6.");
  assert.equal(landedText("load_persona", { ordinal: 9, index: 1, of: 1 }), "load_persona: trace step 9.");
});

test("the run view lays the run over its graph and the graph and the trace select each other", async () => {
  const { revision } = modelOf();
  const record = runOver(revision, GANGOLF_TOOL_RUN);
  history.calls.length = 0;
  const view = await runView({ client: clientFor(revision, record) }, { runId: "run1", step: "" });
  assert.match(text(view), /Visited 9 of 12 steps; 11 transitions \(1 loop-back\); ended at return_draft\./);
  assert.equal(nodeOf(view, "execute_tool").getAttribute("aria-label"), "execute_tool, action, visited 2 times");
  assert.equal(nodeOf(view, "repair_response").getAttribute("aria-label"), "repair_response, judgement, not visited by this run");
  assert.match(nodeOf(view, "return_draft").getAttribute("aria-label"), /visited once, ended here$/);
  assert.equal(text(findAll(nodeOf(view, "execute_tool"), (n) => n.classes.has("visit-count"))[0]), "×2");
  assert.deepEqual(findAll(view, (n) => n.classes.has("edge") && n.classes.has("taken")).length, 9);

  rowOf(view, 5).click();
  assert.deepEqual(selectedNodes(view), ["assess_again"]);
  assert.equal(currentEdges(view).length, 1);
  assert.equal(currentEdges(view)[0].dataset.index, String(modelOf().model.transitions.findIndex((t) => t.from === "assess_again" && t.to === "execute_tool")));
  rowOf(view, 12).click();
  assert.deepEqual(selectedNodes(view), ["return_draft"]);
  assert.equal(currentEdges(view).length, 0);

  nodeOf(view, "execute_tool").click();
  assert.deepEqual(selectedRow(view), ["3"]);
  assert.deepEqual(selectedNodes(view), ["execute_tool"]);
  assert.equal(statusOf(view), "execute_tool: 1st of 2 visits, trace step 3.");
  nodeOf(view, "execute_tool").click();
  assert.deepEqual(selectedRow(view), ["6"]);
  assert.equal(statusOf(view), "execute_tool: 2nd of 2 visits, trace step 6.");
  assert.deepEqual(history.calls.at(-1), [null, "", "#/runs/run1?step=6"]);
});

test("a click on a step the run never visited changes nothing and says so", async () => {
  const { revision } = modelOf();
  const view = await runView({ client: clientFor(revision, runOver(revision, GANGOLF_TOOL_RUN)) }, { runId: "run1", step: "4" });
  assert.deepEqual(selectedRow(view), ["4"]);
  const before = history.calls.length;
  nodeOf(view, "repair_response").click();
  assert.deepEqual(selectedRow(view), ["4"]);
  assert.deepEqual(selectedNodes(view), ["refresh_context"]);
  assert.equal(history.calls.length, before);
  assert.equal(statusOf(view), "repair_response not visited by this run.");
});

test("building a run view with a selected step highlights it on the graph without writing history", async () => {
  const { revision } = modelOf();
  history.calls.length = 0;
  const view = await runView({ client: clientFor(revision, runOver(revision, GANGOLF_TOOL_RUN)) }, { runId: "run1", step: "8" });
  assert.deepEqual(selectedNodes(view), ["assess_again"]);
  assert.deepEqual(history.calls, []);
});

test("a run whose hash differs from the revision gets a notice and no graph, while its trace still shows", async () => {
  const { revision } = modelOf();
  const record = runOver(revision, GANGOLF_TOOL_RUN, { process: { id: 7, name: "Gangolf", hash: "sha256:" + "0".repeat(64) } });
  const view = await runView({ client: clientFor(revision, record) }, { runId: "run1", step: "" });
  assert.match(text(view), /This run is shown without its graph/);
  assert.match(text(view), /The process has changed since this run/);
  assert.equal(findAll(view, (n) => n.getAttribute("role") === "button" && n.dataset.symbol).length, 0);
  assert.equal(findAll(view, (n) => n.tag === "tr" && n.dataset.ordinal).length, 12);
  rowOf(view, 3).click();
  assert.deepEqual(selectedRow(view), ["3"]);
});

test("an unreadable revision and a trace with a foreign step each give a notice with their own reason", async () => {
  const { revision } = modelOf();
  const record = runOver(revision, GANGOLF_TOOL_RUN);
  const gone = await runView({ client: clientFor(revision, record, { process: () => Promise.reject(new ApiError("not_found", 404, "", "x")) }) }, { runId: "run1", step: "" });
  assert.match(text(gone), /no longer exists/);
  const down = await runView({ client: clientFor(revision, record, { process: () => Promise.reject(new ApiError("graph_unavailable", 502, "", "x")) }) }, { runId: "run1", step: "" });
  assert.match(text(down), /could not be read \(The graph is unreachable/);
  const foreign = runOver(revision, GANGOLF_TOOL_RUN);
  foreign.trace[0].stepId = 424242;
  const refused = await runView({ client: clientFor(revision, foreign) }, { runId: "run1", step: "" });
  assert.match(text(refused), /step 424242 \(recall_context\), which this revision does not contain/);
});

test("Escape on the graph clears the selection on both sides and the status line", async () => {
  const { revision } = modelOf();
  const view = await runView({ client: clientFor(revision, runOver(revision, GANGOLF_TOOL_RUN)) }, { runId: "run1", step: "" });
  nodeOf(view, "execute_tool").click();
  assert.deepEqual(selectedRow(view), ["3"]);
  assert.equal(statusOf(view), "execute_tool: 1st of 2 visits, trace step 3.");
  findAll(view, (n) => n.classes.has("run-workspace"))[0].press("Escape");
  assert.deepEqual(selectedRow(view), []);
  assert.deepEqual(selectedNodes(view), []);
  assert.equal(statusOf(view), "");
});

const endTagOf = (view, symbol) => text(findAll(nodeOf(view, symbol), (n) => n.classes.has("end-tag"))[0]);

test("the end tag on the graph reads FAILED on the failing step, ENDED on a completed run and ENDED ? on any other status", async () => {
  const { revision } = modelOf();
  const steps = ["recall_context", "assess_situation"];
  const open = (record) => runView({ client: clientFor(revision, record) }, { runId: "run1", step: "" });
  const failing = runOver(revision, steps, { status: "failed" });
  failing.trace[1].error = { code: "model_failed", message: "m" };
  const failed = await open(failing);
  assert.equal(endTagOf(failed, "assess_situation"), "FAILED");
  assert.equal(endTagOf(failed, "recall_context"), "");
  const completed = await open(runOver(revision, steps, { status: "completed" }));
  assert.equal(endTagOf(completed, "assess_situation"), "ENDED");
  for (const status of ["", "failed", "running"]) {
    const other = await open(runOver(revision, steps, { status }));
    assert.equal(endTagOf(other, "assess_situation"), "ENDED ?", status);
  }
});

function runsOf(revision, ids) {
  return ids.map((runId, i) => ({ runId, process: { id: revision.process.id, name: "x", hash: i === 2 ? "sha256:other" : revision.process.hash }, startedAt: `2026-12-02T09:0${i}:00Z`, elapsedMs: 500, status: i === 1 ? "failed" : "completed" }));
}

test("an interrupted run without a hash is offered as interrupted, not as another revision", async () => {
  const { revision } = modelOf();
  const lost = { runId: "r0", process: { id: revision.process.id, name: "", hash: "" }, startedAt: "2026-12-02T09:00:00Z", elapsedMs: 0, status: "interrupted" };
  const client = clientFor(revision, null, { runs: async () => ({ runs: [lost] }) });
  const view = await processView({ client }, { id: "7", select: "", run: "" });
  const options = findAll(pickerOf(view), (n) => n.tag === "option").map(text);
  assert.equal(options[1], "2026-12-02 09:00 UTC · interrupted");
});

function pickerOf(view) {
  return findAll(view, (n) => n.tag === "select")[0];
}

async function choose(view, runId) {
  const picker = pickerOf(view);
  picker.value = runId;
  await picker.listeners.get("change")();
}

const reportOf = (view) => text(findAll(view, (n) => n.classes.has("overlay-report"))[0]);

test("the process view lists the latest runs, marks those of another revision, and lays a chosen run over the graph", async () => {
  const { revision } = modelOf();
  const asked = [];
  const records = new Map([["r0", runOver(revision, GANGOLF_TOOL_RUN, { runId: "r0" })], ["r1", runOver(revision, ["recall_context", "assess_situation"], { runId: "r1", status: "failed" })]]);
  const client = clientFor(revision, null, { runs: async (query) => (asked.push(query), { runs: runsOf(revision, ["r0", "r1", "r2"]) }), run: async (id) => records.get(id) });
  history.calls.length = 0;
  const view = await processView({ client }, { id: "7", select: "", run: "" });
  assert.deepEqual(asked, [{ process: 7, count: 20 }]);
  const options = findAll(pickerOf(view), (n) => n.tag === "option").map(text);
  assert.equal(options.length, 4);
  assert.match(options[2], /failed/);
  assert.match(options[3], /revision changed$/);
  assert.equal(findAll(view, (n) => n.classes.has("taken")).length, 0);
  assert.deepEqual(history.calls, []);

  await choose(view, "r0");
  assert.match(reportOf(view), /Visited 9 of 12 steps; 11 transitions \(1 loop-back\)/);
  assert.equal(findAll(view, (n) => n.classes.has("edge") && n.classes.has("taken")).length, 9);
  assert.deepEqual(history.calls.at(-1), [null, "", "#/processes/7?run=r0"]);
  const link = findAll(view, (n) => n.tag === "a" && text(n) === "Open its trace")[0];
  assert.equal(link.getAttribute("href"), "#/runs/r0");

  nodeOf(view, "execute_tool").click();
  const panel = findAll(view, (n) => n.tag === "div" && n.classes.has("panel"))[0];
  assert.match(text(panel), /execute_tool was visited 2 times/);
  const visits = findAll(panel, (n) => n.tag === "a").map((n) => [text(n), n.getAttribute("href")]);
  assert.deepEqual(visits, [["1st visit, trace step 3", "#/runs/r0?step=3"], ["2nd visit, trace step 6", "#/runs/r0?step=6"]]);
  assert.deepEqual(history.calls.at(-1), [null, "", "#/processes/7?select=execute_tool&run=r0"]);
  nodeOf(view, "repair_response").click();
  assert.match(text(findAll(view, (n) => n.tag === "div" && n.classes.has("panel"))[0]), /repair_response was not visited by this run/);

  await choose(view, "");
  assert.equal(findAll(view, (n) => n.classes.has("edge") && n.classes.has("taken")).length, 0);
  assert.doesNotMatch(text(findAll(view, (n) => n.tag === "div" && n.classes.has("panel"))[0]), /In the shown run/);
  assert.equal(history.calls.at(-1)[2], "#/processes/7?select=repair_response");
});

test("a chosen run of another revision shows the notice, no overlay, and keeps the run in the address", async () => {
  const { revision } = modelOf();
  const other = runOver(revision, GANGOLF_TOOL_RUN, { runId: "r2", process: { id: 7, name: "x", hash: "sha256:other" } });
  const client = clientFor(revision, null, { runs: async () => ({ runs: runsOf(revision, ["r0", "r1", "r2"]) }), run: async () => other });
  history.calls.length = 0;
  const view = await processView({ client }, { id: "7", select: "", run: "" });
  await choose(view, "r2");
  assert.match(reportOf(view), /The process has changed since this run/);
  assert.equal(findAll(view, (n) => n.classes.has("taken")).length, 0);
  assert.equal(findAll(view, (n) => n.classes.has("overlaid")).length, 0);
  assert.deepEqual(history.calls.at(-1), [null, "", "#/processes/7?run=r2"]);
  nodeOf(view, "execute_tool").click();
  assert.equal(history.calls.at(-1)[2], "#/processes/7?select=execute_tool&run=r2");
});

test("building a process view with a run in the address lays it over without writing history, even when the run is not in the latest list", async () => {
  const { revision } = modelOf();
  const record = runOver(revision, GANGOLF_TOOL_RUN, { runId: "old" });
  let release;
  const client = clientFor(revision, null, { runs: async () => ({ runs: runsOf(revision, ["r0"]) }), run: () => new Promise((resolve) => (release = resolve)) });
  history.calls.length = 0;
  const building = processView({ client }, { id: "7", select: "", run: "old" });
  await new Promise((resolve) => setTimeout(resolve, 0));
  release(record);
  const view = await building;
  assert.deepEqual(history.calls, []);
  assert.equal(pickerOf(view).value, "old");
  assert.equal(findAll(pickerOf(view), (n) => n.tag === "option").length, 3);
  assert.equal(findAll(view, (n) => n.classes.has("edge") && n.classes.has("taken")).length, 9);
});

test("only the latest choice shows, and an answer for a view that is gone is discarded", async () => {
  const { revision } = modelOf();
  const waiting = new Map();
  const client = clientFor(revision, null, { runs: async () => ({ runs: runsOf(revision, ["r0", "r1"]) }), run: (id) => new Promise((resolve) => waiting.set(id, resolve)) });
  let gone = false;
  history.calls.length = 0;
  const view = await processView({ client, live: () => !gone }, { id: "7", select: "", run: "" });
  const first = choose(view, "r0");
  const second = choose(view, "r1");
  waiting.get("r1")(runOver(revision, ["recall_context", "assess_situation"], { runId: "r1" }));
  await second;
  waiting.get("r0")(runOver(revision, GANGOLF_TOOL_RUN, { runId: "r0" }));
  await first;
  assert.match(reportOf(view), /Visited 2 of 12 steps/);
  assert.deepEqual(history.calls.map((call) => call[2]), ["#/processes/7?run=r1"]);
  assert.equal(pickerOf(view).value, "r1");

  const third = choose(view, "r0");
  gone = true;
  waiting.get("r0")(runOver(revision, GANGOLF_TOOL_RUN, { runId: "r0" }));
  await third;
  assert.deepEqual(history.calls.map((call) => call[2]), ["#/processes/7?run=r1"]);
  assert.equal(findAll(view, (n) => n.classes.has("edge") && n.classes.has("taken")).length, 1);
});

test("a run that cannot be read says so, leaves the graph plain and drops it from the address", async () => {
  const { revision } = modelOf();
  const client = clientFor(revision, null, { runs: async () => ({ runs: runsOf(revision, ["r0"]) }), run: () => Promise.reject(new ApiError("not_found", 404, "", "x")) });
  history.calls.length = 0;
  const view = await processView({ client }, { id: "7", select: "", run: "" });
  await choose(view, "r0");
  assert.match(reportOf(view), /The run cannot be shown/);
  assert.match(reportOf(view), /No such run/);
  assert.equal(pickerOf(view).value, "");
  assert.deepEqual(history.calls.at(-1), [null, "", "#/processes/7"]);
});

test("without run recording the process view says so and still draws the graph", async () => {
  const { revision } = modelOf();
  const off = clientFor(revision, null, { runs: () => Promise.reject(new ApiError("runs_unavailable", 503, "runs_unavailable", "x")) });
  const view = await processView({ client: off }, { id: "7", select: "", run: "" });
  assert.match(text(view), /Run recording is not configured on this instance, so no run can be shown on the graph/);
  assert.equal(findAll(view, (n) => n.tag === "select").length, 0);
  assert.equal(findAll(view, (n) => n.getAttribute("role") === "button" && n.dataset.symbol).length > 0, true);
  const broken = clientFor(revision, null, { runs: () => Promise.reject(new ApiError("graph_unavailable", 502, "graph_unavailable", "x")) });
  assert.match(text(await processView({ client: broken }, { id: "7", select: "", run: "" })), /The runs of this process could not be listed/);
});

test("the process route carries the run and the hash builder writes it only when there is one", () => {
  assert.deepEqual(parseRoute("#/processes/7?select=a&run=r9"), { name: "process", id: "7", select: "a", run: "r9" });
  assert.equal(processHash(7, "a", { run: "r9" }), "#/processes/7?select=a&run=r9");
  assert.equal(processHash(7, "", { run: "r9" }), "#/processes/7?run=r9");
  assert.equal(processHash(7, "a", { run: "" }), "#/processes/7?select=a");
  assert.equal(processHash(7), "#/processes/7");
});

function retryRevision() {
  const symbols = ["initialize", "attempt", "check", "retry", "finish"];
  const edges = [["initialize", "attempt"], ["attempt", "check"], ["check", "retry"], ["retry", "attempt"], ["check", "finish"]];
  const provenance = Object.fromEntries(symbols.map((symbol, i) => [symbol, { node: 500 + i }]));
  return {
    process: { id: 9, name: "retry", hash: "sha256:retry" },
    integrity: { status: "loadable" },
    blueprint: { entry: "initialize", nodes: symbols.map((symbol) => ({ symbol, type: "process-step", name: symbol, body: { kind: "code" } })), edges: edges.map(([from, to]) => ({ from, to, default: true })) },
    provenance,
  };
}

const RETRY_RUN = ["initialize", "attempt", "check", "retry", "attempt", "check", "retry", "attempt", "check", "finish"];

test("the graph and the trace agree on what a loop-back is, on the Gangolf and retry runs", () => {
  for (const [revision, symbols] of [[gangolfRevision(), GANGOLF_TOOL_RUN], [retryRevision(), RETRY_RUN]]) {
    const model = buildModel(revision);
    const record = runOver(revision, symbols);
    const overlay = buildOverlay(model, record);
    const facts = overlayFacts(model, layout(model), overlay);
    const stories = traceStory(record.trace);
    const fromGraph = record.trace.map((row) => {
      const item = facts.list.find((candidate) => candidate.ordinals.includes(row.ordinal));
      return item ? item.back : null;
    });
    const fromTrace = stories.map((story) => (story.next ? story.next.loopBack : null));
    assert.deepEqual(fromGraph, fromTrace);
    assert.ok(fromTrace.includes(true));
    assert.equal(facts.loopBacks, fromTrace.filter(Boolean).length);
  }
});

test("the loop-back taken is drawn as a loop with its count, away from the forward counts, and the legend names it", async () => {
  const revision = retryRevision();
  const view = await runView({ client: clientFor(revision, runOver(revision, RETRY_RUN)) }, { runId: "run1", step: "" });
  const loop = findAll(view, (n) => n.classes.has("edge") && n.classes.has("back"))[0];
  assert.equal(loop.classes.has("taken"), true);
  assert.equal(text(findAll(loop, (n) => n.classes.has("loop-tag"))[0]), "↩ loop ×2");
  const forward = findAll(view, (n) => n.classes.has("edge") && !n.classes.has("back") && n.classes.has("taken"));
  assert.deepEqual(forward.map((edge) => text(findAll(edge, (n) => n.classes.has("edge-label"))[0])).sort(), ["", "", "×2", "×3"]);
  assert.match(text(findAll(view, (n) => n.classes.has("legend"))[0]), /↩ loop-back ×n/);
  assert.match(text(view), /Visited 5 of 5 steps; 9 transitions \(2 loop-backs\); ended at finish\./);
});

test("with a graph the trace is compact beside it and stepping never scrolls the page, only the trace", async () => {
  const { revision } = modelOf();
  const view = await runView({ client: clientFor(revision, runOver(revision, GANGOLF_TOOL_RUN)) }, { runId: "run1", step: "9" });
  const workspace = findAll(view, (n) => n.classes.has("run-workspace"))[0];
  assert.deepEqual(workspace.children.map((child) => child.getAttribute("class")), ["run-graph", "trace-pane", "run-panel"]);
  assert.equal(findAll(view, (n) => n.tag === "table" && n.classes.has("trace") && n.classes.has("compact")).length, 1);
  const scroller = findAll(view, (n) => n.classes.has("trace-scroll"))[0];
  const row = rowOf(view, 9);
  Object.assign(row, { offsetTop: 300, offsetHeight: 30 });
  Object.assign(scroller, { clientHeight: 200, scrollTop: 0 });
  globalThis.scrolled.length = 0;
  await new Promise((resolve) => setTimeout(resolve, 5));
  assert.equal(scroller.scrollTop, 215);
  assert.equal(globalThis.scrolled.length, 0);
  rowOf(view, 2).click();
  assert.deepEqual(globalThis.scrolled.at(-1), [rowOf(view, 2), { block: "nearest" }]);
  const before = globalThis.scrolled.length;
  nodeOf(view, "execute_tool").click();
  assert.equal(globalThis.scrolled.length, before);
});

test("without a graph the run view keeps the plain layout, notice, trace and panel in order", async () => {
  const { revision } = modelOf();
  const record = runOver(revision, GANGOLF_TOOL_RUN, { process: { id: 7, name: "G", hash: "sha256:0" } });
  const view = await runView({ client: clientFor(revision, record) }, { runId: "run1", step: "" });
  assert.equal(findAll(view, (n) => n.classes.has("run-workspace")).length, 0);
  assert.equal(findAll(view, (n) => n.classes.has("process-layout")).length, 1);
  assert.equal(findAll(view, (n) => n.tag === "table" && n.classes.has("compact")).length, 0);
});

test("the words for a transition the run took or did not take", () => {
  assert.equal(takenText(0, false), "not taken by this run");
  assert.equal(takenText(0, true), "not taken by this run");
  assert.equal(takenText(1, false), "taken once");
  assert.equal(takenText(1, true), "taken once (loop back)");
  assert.equal(takenText(3, true), "taken 3 times (loop back)");
});

test("the panel says for each transition out whether the shown run took it and how often", async () => {
  const { revision } = modelOf();
  const record = runOver(revision, GANGOLF_TOOL_RUN, { runId: "r0" });
  const client = clientFor(revision, null, { runs: async () => ({ runs: runsOf(revision, ["r0"]) }), run: async () => record });
  const view = await processView({ client }, { id: "7", select: "", run: "" });
  nodeOf(view, "assess_again").click();
  const outs = () => findAll(findAll(view, (n) => n.tag === "div" && n.classes.has("panel"))[0], (n) => n.tag === "button" && text(n).includes("→")).map(text);
  assert.deepEqual(outs(), ["kind = \"tool\" → execute_tool", "kind = \"reply\" → load_persona"]);
  await choose(view, "r0");
  assert.deepEqual(outs(), ["kind = \"tool\" → execute_tool · taken once (loop back)", "kind = \"reply\" → load_persona · taken once"]);
  nodeOf(view, "check_draft").click();
  assert.deepEqual(outs(), ["reply = \"ACCEPT\" → return_draft · taken once", "default → repair_response · not taken by this run"]);
  nodeOf(view, "execute_tool").click();
  assert.deepEqual(outs(), ["default → refresh_context · taken 2 times"]);
});

test("a late failure of an older choice does not blank the select or clear the overlay of the newer choice that succeeded", async () => {
  const { revision } = modelOf();
  const waiting = new Map();
  const client = clientFor(revision, null, { runs: async () => ({ runs: runsOf(revision, ["r0", "r1"]) }), run: (id) => new Promise((resolve, reject) => waiting.set(id, { resolve, reject })) });
  history.calls.length = 0;
  const view = await processView({ client }, { id: "7", select: "", run: "" });
  const older = choose(view, "r0");
  const newer = choose(view, "r1");
  waiting.get("r1").resolve(runOver(revision, ["recall_context", "assess_situation"], { runId: "r1" }));
  await newer;
  waiting.get("r0").reject(new ApiError("graph_unavailable", 502, "", "x"));
  await older;
  assert.equal(pickerOf(view).value, "r1");
  assert.match(reportOf(view), /Visited 2 of 12 steps/);
  assert.doesNotMatch(reportOf(view), /cannot be shown/);
  assert.equal(findAll(view, (n) => n.classes.has("edge") && n.classes.has("taken")).length, 1);
  assert.deepEqual(history.calls.map((call) => call[2]), ["#/processes/7?run=r1"]);
});

function parallel(edges, symbols = ["a", "b"]) {
  return {
    process: { id: 3, name: "p", hash: "sha256:h" },
    integrity: { status: "loadable" },
    blueprint: { entry: "a", nodes: symbols.map((symbol) => ({ symbol, type: "process-step", name: symbol, body: { kind: "action" } })), edges: edges.map((edge) => ({ from: "a", to: "b", ...edge })) },
    provenance: Object.fromEntries(symbols.map((symbol, i) => [symbol, { node: 10 + i }])),
  };
}

function viaContext(edges, context) {
  const model = buildModel(parallel(edges));
  const trace = [{ ordinal: 1, stepId: 10, key: "a", edge: { sourceId: 10, targetId: 11, context }, context: [], offered: [] }, { ordinal: 2, stepId: 11, key: "b", context: [], offered: [] }];
  const overlay = buildOverlay(model, { trace });
  return { taken: [...overlay.taken.keys()], unplaced: overlay.unplaced };
}

test("parallel transitions are told apart by name, by predicate and by the default flag, and the same context twice is never guessed", () => {
  const named = [{ name: "first", default: true }, { name: "second", default: true }];
  assert.deepEqual(viaContext(named, JSON.stringify({ name: "second", default: true })), { taken: [1], unplaced: 0 });
  assert.deepEqual(viaContext(named, JSON.stringify({ name: "first", default: true })), { taken: [0], unplaced: 0 });
  const flagged = [{ default: true }, { when: { path: "k", equals: 1 } }];
  assert.deepEqual(viaContext(flagged, JSON.stringify({ default: true })), { taken: [0], unplaced: 0 });
  assert.deepEqual(viaContext(flagged, JSON.stringify({ when: { path: "k", equals: 1 } })), { taken: [1], unplaced: 0 });
  assert.deepEqual(viaContext(flagged, JSON.stringify({ when: { path: "k", equals: 2 } })), { taken: [], unplaced: 1 });
  const twins = [{ when: { path: "k", equals: 1 } }, { when: { path: "k", equals: 1 } }];
  assert.deepEqual(viaContext(twins, JSON.stringify({ when: { path: "k", equals: 1 } })), { taken: [], unplaced: 1 });
  const same = [{ default: true }, { default: true }];
  assert.deepEqual(viaContext(same, JSON.stringify({ default: true })), { taken: [], unplaced: 1 });
});

test("a context that is not an object, or is missing, decides nothing between parallel transitions", () => {
  const two = [{ name: "first" }, { name: "second" }];
  for (const context of ["[1]", "null", "7", "", "{broken"]) assert.deepEqual(viaContext(two, context), { taken: [], unplaced: 1 }, context);
  const bare = [{ name: "first" }, {}];
  for (const context of ["[1]", "null", "7", "", "{broken"]) assert.deepEqual(viaContext(bare, context), { taken: [], unplaced: 1 }, context);
});

test("a single transition between two steps is the one taken whatever the recorded context says", () => {
  const one = [{ name: "only", default: true }];
  for (const context of ["{broken", "null", JSON.stringify({ name: "other" }), ""]) assert.deepEqual(viaContext(one, context), { taken: [0], unplaced: 0 }, context);
});
