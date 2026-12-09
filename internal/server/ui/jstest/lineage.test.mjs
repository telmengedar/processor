import test from "node:test";
import assert from "node:assert/strict";
import { ApiError } from "../static/js/api.js";
import { findAll, installFakeDom } from "./fakedom.mjs";

installFakeDom();
const { processView, processListView } = await import("../static/js/views.js");
const { gangolfRevision } = await import("./fixtures.mjs");

const text = (node) => node.textContent;
const links = (root) => findAll(root, (n) => n.tag === "a").map((n) => [text(n), n.getAttribute("href")]);
const lineageOf = (root) => findAll(root, (n) => n.getAttribute("data-lineage") !== null);
const run = (client, revision) => processView({ client: { process: async () => revision, runs: async () => ({ runs: [], recording: {} }), loops: async () => ({ loops: [] }), ...client }, fail: () => {}, live: () => true }, { id: "7", select: "", run: "" });

const loop = {
  id: 3,
  name: "Gangolf chat",
  history: [
    { revision: 6, name: "first", createdAt: "2026-12-01T10:00:00Z" },
    { revision: 7, name: "second", basedOn: 6, createdAt: "2026-12-02T10:00:00Z" },
    { revision: 8, name: "third", basedOn: 7, createdAt: "2026-12-03T10:00:00Z" },
    { revision: 9, name: "branch", basedOn: 7, createdAt: "2026-12-04T10:00:00Z" },
  ],
};

test("a revision in a loop names the loop, the revision it was based on and those that followed", async () => {
  const view = await run({ loop: async () => loop }, { ...gangolfRevision(), loop: 3, predecessor: 6, successors: [8, 9] });
  const [context] = lineageOf(view);
  assert.ok(context, "the scenario happened: a loop context is shown");
  assert.match(text(context), /Revision of loop Gangolf chat/);
  assert.match(text(context), /based on first/);
  assert.match(text(context), /followed by third, branch/);
  assert.deepEqual(links(context), [["Gangolf chat", "#/loops/3"], ["first", "#/processes/6"], ["third", "#/processes/8"], ["branch", "#/processes/9"]]);
});

test("the first and the newest revision of a loop show only the side they have", async () => {
  const first = await run({ loop: async () => loop }, { ...gangolfRevision(), loop: 3, successors: [7] });
  assert.match(text(lineageOf(first)[0]), /followed by second/);
  assert.doesNotMatch(text(lineageOf(first)[0]), /based on/);
  const newest = await run({ loop: async () => loop }, { ...gangolfRevision(), loop: 3, predecessor: 8, successors: [] });
  assert.match(text(lineageOf(newest)[0]), /based on third/);
  assert.doesNotMatch(text(lineageOf(newest)[0]), /followed by/);
});

test("a revision outside any loop shows no loop context", async () => {
  const reads = [];
  const view = await run({ loop: async (id) => (reads.push(id), loop) }, { ...gangolfRevision(), successors: [] });
  assert.ok(findAll(view, (n) => n.tag === "h1").length > 0, "the scenario happened: the process view rendered");
  assert.equal(lineageOf(view).length, 0);
  assert.deepEqual(reads, []);
});

test("a loop that cannot be read leaves the links labelled by id, and a rejected token ends the view", async () => {
  const down = async () => { throw new ApiError("network", 0, "", "down"); };
  const view = await run({ loop: down }, { ...gangolfRevision(), loop: 3, predecessor: 6, successors: [8] });
  assert.deepEqual(links(lineageOf(view)[0]), [["loop 3", "#/loops/3"], ["revision 6", "#/processes/6"], ["revision 8", "#/processes/8"]]);
  const denied = async () => { throw new ApiError("unauthorized", 401, "", "no"); };
  await assert.rejects(run({ loop: denied }, { ...gangolfRevision(), loop: 3 }), (e) => e.kind === "unauthorized");
});

test("a revision that does not load still shows its loop context", async () => {
  const broken = { ...gangolfRevision(), integrity: { status: "not_loadable", message: "x" }, blueprint: null, members: [], loop: 3, predecessor: 6, successors: [] };
  const view = await run({ loop: async () => loop }, broken);
  assert.match(text(lineageOf(view)[0]), /Revision of loop Gangolf chat.*based on first/);
});

test("the process list names the loop of a row and marks a row that has successors", async () => {
  const rows = [
    { id: 8, name: "newest", created: "2026-12-03T10:00:00Z", loop: 3, successors: [] },
    { id: 7, name: "older", created: "2026-12-02T10:00:00Z", loop: 3, successors: [8] },
    { id: 5, name: "free", created: "2026-12-01T10:00:00Z", successors: [] },
  ];
  const view = await processListView({ client: { processes: async () => ({ processes: rows }) }, fail: () => {} });
  const body = findAll(view, (n) => n.tag === "tr" && n.parent && n.parent.tag === "tbody");
  assert.equal(body.length, 3, "the scenario happened: three rows rendered");
  assert.deepEqual(body.map((row) => /superseded/.test(text(row))), [false, true, false]);
  assert.deepEqual(body.map((row) => findAll(row, (n) => n.tag === "a" && /^loop /.test(text(n))).map((a) => [text(a), a.getAttribute("href")])), [[["loop 3", "#/loops/3"]], [["loop 3", "#/loops/3"]], []]);
});
