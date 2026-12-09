import test from "node:test";
import assert from "node:assert/strict";
import { ApiError } from "../static/js/api.js";
import { findAll, installFakeDom } from "./fakedom.mjs";

installFakeDom();
const { processView, processListView } = await import("../static/js/views.js");
const { gangolfRevision } = await import("./fixtures.mjs");

const text = (node) => node.textContent;
const links = (root) => findAll(root, (n) => n.tag === "a").map((n) => [text(n), n.getAttribute("href")]);
const buttons = (root, label) => findAll(root, (n) => n.tag === "button" && text(n) === label);
const lineageOf = (root) => findAll(root, (n) => n.getAttribute("data-lineage") !== null);
const run = (client, revision) => processView({ client: { process: async () => revision, runs: async () => ({ runs: [], recording: {} }), loops: async () => ({ loops: [] }), ...client }, fail: () => {}, live: () => true }, { id: "7", select: "", run: "" });

const loop = {
  id: 3,
  name: "Gangolf chat",
  current: { id: 7, name: "second" },
  history: [
    { revision: 6, name: "first", createdAt: "2026-12-01T10:00:00Z" },
    { revision: 7, name: "second", basedOn: 6, createdAt: "2026-12-02T10:00:00Z" },
    { revision: 8, name: "third", basedOn: 7, createdAt: "2026-12-03T10:00:00Z" },
    { revision: 9, name: "branch", basedOn: 7, createdAt: "2026-12-04T10:00:00Z" },
  ],
};
const member = (id, extra) => ({ ...gangolfRevision(), process: { ...gangolfRevision().process, id }, loop: 3, ...extra });
const denied = async () => { throw new ApiError("unauthorized", 401, "", "no"); };
const down = async () => { throw new ApiError("network", 0, "", "down"); };

test("the current revision of a loop says so and names its loop, its predecessor and its successors", async () => {
  const view = await run({ loop: async () => loop }, member(7, { predecessor: 6, successors: [8, 9] }));
  const [context] = lineageOf(view);
  assert.ok(context, "the scenario happened: a loop context is shown");
  assert.equal(text(context), "Revision of loop Gangolf chat \u00b7 current \u00b7 based on first \u00b7 followed by third, branch");
  assert.deepEqual(links(context), [["Gangolf chat", "#/loops/3"], ["first", "#/processes/6"], ["third", "#/processes/8"], ["branch", "#/processes/9"]]);
});

test("a revision that is not current says so and links the revision the loop runs", async () => {
  const view = await run({ loop: async () => loop }, member(8, { predecessor: 7, successors: [] }));
  const [context] = lineageOf(view);
  assert.equal(text(context), "Revision of loop Gangolf chat \u00b7 not current; the loop runs second \u00b7 based on second");
  assert.deepEqual(links(context), [["Gangolf chat", "#/loops/3"], ["second", "#/processes/7"], ["second", "#/processes/7"]]);
});

test("the first and the newest revision of a loop show only the side they have", async () => {
  const first = await run({ loop: async () => loop }, member(6, { successors: [7] }));
  assert.match(text(lineageOf(first)[0]), /followed by second/);
  assert.doesNotMatch(text(lineageOf(first)[0]), /based on/);
  const newest = await run({ loop: async () => loop }, member(8, { predecessor: 7, successors: [] }));
  assert.match(text(lineageOf(newest)[0]), /based on second/);
  assert.doesNotMatch(text(lineageOf(newest)[0]), /followed by/);
});

test("the loop is named once and read once per view, and no adoption control stands beside it", async () => {
  const reads = [];
  const view = await run({ loop: async (id) => (reads.push(id), loop) }, member(7, { predecessor: 6, successors: [] }));
  assert.equal(lineageOf(view).length, 1, "the scenario happened: the loop context is shown");
  assert.deepEqual(reads, [3]);
  assert.equal(findAll(view, (n) => n.tag === "a" && text(n) === "Gangolf chat").length, 1);
  assert.doesNotMatch(text(view), /Part of loop/);
  assert.equal(buttons(view, "Create loop from this revision").length, 0);
});

test("a revision outside any loop shows no loop context and keeps its create-loop control", async () => {
  const reads = [];
  const view = await run({ loop: async (id) => (reads.push(id), loop) }, { ...gangolfRevision(), successors: [] });
  assert.equal(buttons(view, "Create loop from this revision").length, 1, "the scenario happened: the process view rendered with its control");
  assert.equal(lineageOf(view).length, 0);
  assert.deepEqual(reads, []);
});

test("a loop that cannot be read leaves the links labelled by id and says nothing of the standing", async () => {
  const view = await run({ loop: down }, member(8, { predecessor: 6, successors: [9] }));
  const [context] = lineageOf(view);
  assert.equal(text(context), "Revision of loop loop 3 \u00b7 based on revision 6 \u00b7 followed by revision 9");
  assert.deepEqual(links(context), [["loop 3", "#/loops/3"], ["revision 6", "#/processes/6"], ["revision 9", "#/processes/9"]]);
});

test("a rejected token ends the view for a loadable, an operator-managed and a not loadable revision alike", async () => {
  const broken = { integrity: { status: "not_loadable", message: "x" }, blueprint: null, members: [] };
  for (const extra of [{}, { operatorManaged: true }, broken]) {
    await assert.rejects(run({ loop: denied }, member(7, extra)), (e) => e.kind === "unauthorized");
  }
});

test("a revision that does not load or is operator-managed still shows its loop context", async () => {
  const broken = member(7, { integrity: { status: "not_loadable", message: "x" }, blueprint: null, members: [], predecessor: 6, successors: [] });
  assert.match(text(lineageOf(await run({ loop: async () => loop }, broken))[0]), /Revision of loop Gangolf chat \u00b7 current \u00b7 based on first/);
  const managed = await run({ loop: async () => loop }, member(7, { operatorManaged: true }));
  assert.match(text(lineageOf(managed)[0]), /Revision of loop Gangolf chat \u00b7 current/);
  assert.match(text(managed), /belongs to the task operator/);
});

const listing = (loops, processes) => processListView({ client: { loops: async () => ({ loops }), processes: async () => ({ processes }) }, fail: () => {} });
const rowsOf = (view) => findAll(view, (n) => n.tag === "tr" && n.parent && n.parent.tag === "tbody");
const processes = [
  { id: 8, name: "newest", created: "2026-12-03T10:00:00Z", loop: 3, successors: [] },
  { id: 7, name: "second", created: "2026-12-02T10:00:00Z", loop: 3, successors: [8] },
  { id: 6, name: "first", created: "2026-12-01T10:00:00Z", loop: 3, successors: [7] },
  { id: 5, name: "free", created: "2026-12-01T09:00:00Z", successors: [] },
];

test("the process list names each loop and marks only the current revision, in the word the loop page uses", async () => {
  const rows = rowsOf(await listing([{ id: 3, name: "Gangolf chat", current: { id: 7 } }], processes));
  assert.equal(rows.length, 4, "the scenario happened: four rows rendered");
  assert.deepEqual(rows.map((row) => /current/.test(text(row))), [false, true, false, false]);
  assert.deepEqual(rows.map((row) => /superseded/.test(text(row))), [false, false, false, false]);
  const loopLinks = rows.map((row) => findAll(row, (n) => n.tag === "a" && n.getAttribute("href") === "#/loops/3").map(text));
  assert.deepEqual(loopLinks, [["Gangolf chat"], ["Gangolf chat"], ["Gangolf chat"], []]);
});

test("the process list has no unlabelled column and marks an operator-managed process beside its name", async () => {
  const view = await listing([], [{ ...processes[0], operatorManaged: true }, processes[3]]);
  const heads = findAll(view, (n) => n.tag === "th").map(text);
  assert.deepEqual(heads, ["Name", "Id", "Created", "Loop"]);
  const rows = rowsOf(view);
  assert.equal(rows.length, 2, "the scenario happened: two rows rendered");
  assert.deepEqual(rows.map((row) => findAll(row, (n) => n.tag === "td").length), [4, 4]);
  assert.deepEqual(rows.map((row) => text(findAll(row, (n) => n.tag === "td")[0])), ["newest operator-managed", "free"]);
});

test("the process list reads the loop list once, and falls back to ids and no mark when it cannot", async () => {
  let reads = 0;
  const counted = { loops: async () => (reads++, { loops: [{ id: 3, name: "Gangolf chat", current: { id: 7 } }] }), processes: async () => ({ processes }) };
  await processListView({ client: counted, fail: () => {} });
  assert.equal(reads, 1);
  const view = await processListView({ client: { loops: down, processes: async () => ({ processes }) }, fail: () => {} });
  const rows = rowsOf(view);
  assert.equal(rows.length, 4, "the scenario happened: the list rendered without the loop list");
  assert.deepEqual(rows.map((row) => findAll(row, (n) => n.tag === "a" && /^loop /.test(text(n))).map(text)), [["loop 3"], ["loop 3"], ["loop 3"], []]);
  assert.deepEqual(rows.map((row) => /current/.test(text(row))), [false, false, false, false]);
  await assert.rejects(processListView({ client: { loops: denied, processes: async () => ({ processes }) }, fail: () => {} }), (e) => e.kind === "unauthorized");
});
