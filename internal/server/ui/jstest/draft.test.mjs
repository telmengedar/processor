import test from "node:test";
import assert from "node:assert/strict";
import { ApiError } from "../static/js/api.js";
import { bodyToText, changeSet, cloneBlueprint, editedSymbols, parseBody, parseMaxVisits, parseName, parseWhen, patchRow, rowMode, settleInvalid, shiftInvalid, stepSymbols, transitionRows, withBody, withField, withMode, withTransitions } from "../static/js/draftmodel.js";
import { armLeaveGuard, changeCount, createDraftStore, hasWork } from "../static/js/draftstore.js";
import { editability, landedRevision, newDraft, publishFailure } from "../static/js/editmodel.js";
import { countText, countsOf, mapFindings, mentions, rowFindings } from "../static/js/findings.js";
import { currentOf, reapply, settle } from "../static/js/merge.js";
import { combinedText, threeWay } from "../static/js/textdiff.js";
import { gangolfRevision } from "./fixtures.mjs";

function small() {
  return {
    version: 2,
    name: "p",
    entry: "a",
    exception: "",
    maxVisits: 5,
    nodes: [
      { symbol: "a", type: "process-step", name: "a", body: { key: "a", kind: "action" } },
      { symbol: "b", type: "process-step", name: "b", body: { key: "b", kind: "action" } },
      { symbol: "c", type: "process-step", name: "c", body: { key: "c", kind: "return" } },
      { symbol: "t", type: "process-prompt-template", name: "t", body: "hello" },
    ],
    edges: [
      { from: "a", to: "b", default: true },
      { from: "b", to: "c", default: true },
      { from: "t", to: "a", role: "prompt" },
    ],
  };
}

function memoryStorage(refuse = false) {
  const data = new Map();
  return {
    get length() {
      return data.size;
    },
    key: (i) => [...data.keys()][i] ?? null,
    getItem: (k) => (data.has(k) ? data.get(k) : null),
    setItem: (k, v) => {
      if (refuse) throw new Error("quota");
      data.set(k, v);
    },
    removeItem: (k) => data.delete(k),
    data,
  };
}

test("an unedited blueprint has no changes and the exported Gangolf blueprint round-trips through a copy", () => {
  const blueprint = gangolfRevision().blueprint;
  assert.deepEqual(changeSet(blueprint, cloneBlueprint(blueprint)), []);
  assert.notEqual(cloneBlueprint(blueprint).nodes, blueprint.nodes);
});

test("the change set names a body edit, a retargeted transition as remove plus add, and a field change", () => {
  const base = small();
  let work = withBody(base, "t", "changed");
  work = withTransitions(work, "a", [{ to: "c", name: "", when: null, default: true }]);
  work = withField(work, "maxVisits", 9);
  const lines = changeSet(base, work).map((c) => `${c.kind}:${c.key}:${c.change}`).sort();
  assert.deepEqual(lines, ["edge:a>b:removed", "edge:a>c:added", "field:maxVisits:changed", "node:t:changed"]);
  assert.equal(base.nodes[3].body, "hello", "editing works on a copy");
});

test("a key order difference is not a change, and a removed field is one", () => {
  const base = small();
  const work = cloneBlueprint(base);
  work.nodes[0].body = { kind: "action", key: "a" };
  assert.deepEqual(changeSet(base, work), []);
  assert.deepEqual(changeSet(base, withField(base, "maxVisits", undefined)).map((c) => c.change), ["removed"]);
});

test("a repeated endpoint pair keeps both edges in the change set", () => {
  const base = small();
  const work = cloneBlueprint(base);
  work.edges.push({ from: "a", to: "b", name: "again" });
  assert.deepEqual(changeSet(base, work).map((c) => c.key), ["a>b#2"]);
});

test("transition rows leave references alone and a replace keeps the position of the first old row", () => {
  const base = small();
  assert.deepEqual(transitionRows(base, "a"), [{ to: "b", name: "", when: null, default: true }]);
  const next = withTransitions(base, "a", [{ to: "c", name: "x", when: { path: "p", equals: 1 }, default: false }, { to: "b", name: "", when: null, default: true }]);
  assert.deepEqual(next.edges.map((e) => `${e.from}>${e.to}`), ["a>c", "a>b", "b>c", "t>a"]);
  assert.deepEqual(next.edges[0], { from: "a", to: "c", name: "x", when: { path: "p", equals: 1 } });
  assert.equal(next.edges[3].role, "prompt");
});

test("a transition row holds exactly one of default, condition or name, whichever way it is switched", () => {
  const rows = [{ to: "b", name: "", when: null, default: true }, { to: "c", name: "n", when: null, default: false }, { to: "d", name: "", when: { path: "p", equals: 1 }, default: false }];
  assert.deepEqual(rows.map((r) => rowMode(r, false)), ["default", "name", "when"]);
  for (const mode of ["default", "when", "name"]) {
    for (let i = 0; i < rows.length; i += 1) {
      const row = withMode(rows, i, mode)[i];
      const held = [row.default, Boolean(row.when), row.name !== ""].filter(Boolean).length;
      assert.equal(held <= 1, true, `${mode} on row ${i} holds ${held}`);
      assert.equal(row.default, mode === "default");
    }
  }
  assert.equal(withMode(rows, 1, "when")[1].when, null, "a new condition starts empty");
  assert.equal(rowMode({ to: "x", name: "", when: null, default: false }, true), "when", "a condition being typed counts as the condition mode");
  assert.deepEqual(patchRow(rows, 1, { name: "m" })[0], rows[0]);
});

test("the step key is locked, a body keeps its shape and bad JSON names its problem", () => {
  const step = { key: "a", kind: "action" };
  assert.deepEqual(parseBody(step, '{"key":"a","kind":"reply"}', "process-step"), { ok: true, body: { key: "a", kind: "reply" } });
  assert.match(parseBody(step, '{"key":"z","kind":"reply"}', "process-step").error, /step key is the symbol/);
  assert.equal(parseBody({ x: 1 }, '{"key":"z"}', "process-tool").ok, true, "only steps lock a key");
  assert.match(parseBody(step, "{", "process-step").error, /Not valid JSON/);
  assert.match(parseBody(step, "[1]", "process-step").error, /JSON object/);
  assert.deepEqual(parseBody("text", "anything {", "process-prompt-template"), { ok: true, body: "anything {" });
  assert.equal(bodyToText("plain"), "plain");
  assert.equal(bodyToText({ a: 1 }), '{\n  "a": 1\n}');
});

test("conditions, names and visit limits are read as the loader reads them", () => {
  assert.equal(parseWhen("  ").ok, false);
  assert.match(parseWhen("  ").error, /Enter a condition/);
  assert.deepEqual(parseWhen('{"path":"p.q","equals":1}'), { ok: true, when: { path: "p.q", equals: 1 } });
  assert.equal(parseWhen("nope").ok, false);
  assert.equal(parseWhen("[1]").ok, false);
  assert.match(parseWhen('{"equals":1}').error, /"path"/);
  assert.match(parseWhen('{"path":"a..b","equals":1}').error, /"path"/);
  assert.match(parseWhen('{"path":"a"}').error, /"equals"/);
  assert.deepEqual(parseName("reply-2"), { ok: true, name: "reply-2" });
  for (const bad of ["", "2fast", "has space", "dot.ted"]) assert.equal(parseName(bad).ok, false, bad);
  const limits = { low: 1, high: 32 };
  assert.deepEqual(parseMaxVisits("", limits), { ok: true, value: undefined });
  assert.deepEqual(parseMaxVisits("12", limits), { ok: true, value: 12 });
  assert.deepEqual(parseMaxVisits("32", limits), { ok: true, value: 32 });
  assert.match(parseMaxVisits("33", limits).error, /33 is above the highest allowed value, 32/);
  assert.match(parseMaxVisits("0", limits).error, /0 is below the lowest allowed value, 1/);
  for (const bad of ["-1", "1.5", "x"]) assert.equal(parseMaxVisits(bad, limits).ok, false, bad);
  assert.equal(parseMaxVisits("40", { low: 1, high: 64 }).ok, true, "the range is the catalogue's, not a constant");
});

test("removing a transition row re-keys the pending texts of that step only", () => {
  const invalid = { "when:a:0": "x", "when:a:1": "y", "when:a:2": "z", "when:b:1": "k", "body:a": "q" };
  assert.deepEqual(shiftInvalid(invalid, "a", 1), { "when:a:0": "x", "when:a:1": "z", "when:b:1": "k", "body:a": "q" });
  assert.deepEqual(shiftInvalid({ "name:a:0": "p", "name:a:1": "q", "name:a:2": "r" }, "a", 1), { "name:a:0": "p", "name:a:1": "r" });
});

test("taking theirs drops the pending texts of the settled key and moves those of the step's other rows with their rows", () => {
  const before = small();
  before.nodes.push({ symbol: "d", type: "process-step", name: "d", body: { key: "d", kind: "action" } });
  before.edges = [{ from: "a", to: "b", when: { path: "k", equals: 1 } }, { from: "a", to: "c", when: { path: "k", equals: 2 } }, { from: "a", to: "d", default: true }, { from: "b", to: "c", default: true }];
  const invalid = { "when:a:0": "settled", "when:a:1": "kept", "name:b:0": "other step", "body:t": "x", "field:maxVisits": "y" };
  const after = cloneBlueprint(before);
  after.edges = after.edges.filter((e) => !(e.from === "a" && e.to === "b"));
  assert.deepEqual(settleInvalid(invalid, before, after, { kind: "edge", key: "a>b" }), { "when:a:0": "kept", "name:b:0": "other step", "body:t": "x", "field:maxVisits": "y" });
  const reordered = cloneBlueprint(before);
  reordered.edges = [reordered.edges[2], reordered.edges[1], reordered.edges[0], reordered.edges[3]];
  assert.deepEqual(settleInvalid({ "when:a:1": "kept" }, before, reordered, { kind: "edge", key: "a>d" }), { "when:a:1": "kept" });
  assert.deepEqual(settleInvalid({ "when:a:0": "p", "when:a:1": "q" }, before, reordered, { kind: "edge", key: "a>d" }), { "when:a:2": "p", "when:a:1": "q" });
  assert.deepEqual(settleInvalid(invalid, before, before, { kind: "node", key: "t" }), { "when:a:0": "settled", "when:a:1": "kept", "name:b:0": "other step", "field:maxVisits": "y" });
  assert.deepEqual(settleInvalid(invalid, before, before, { kind: "field", key: "maxVisits" }), { "when:a:0": "settled", "when:a:1": "kept", "name:b:0": "other step", "body:t": "x" });
});

test("steps are listed by type", () => {
  assert.deepEqual(stepSymbols(small()), ["a", "b", "c"]);
});

const REVS = { from: { id: 1, name: "r1" }, to: { id: 2, name: "r2" } };
const re = (base, mine, theirs, carried = []) => reapply(base, mine, theirs, { carried, ...REVS });
const bodyIn = (blueprint) => blueprint.nodes.find((n) => n.symbol === "t").body;

test("a reapply takes the side that changed, agrees on equal changes and raises a clash holding the user's value for both-different", () => {
  const base = small();
  const mine = withField(withBody(base, "t", "mine"), "maxVisits", 7);
  const theirs = withField(withBody(base, "t", "theirs"), "entry", "b");
  const { merged, conflicts } = re(base, mine, theirs);
  assert.equal(merged.maxVisits, 7, "only mine changed it");
  assert.equal(merged.entry, "b", "only theirs changed it");
  assert.deepEqual(conflicts.map((c) => [c.kind, c.key, c.choice]), [["node", "t", null]]);
  assert.equal(bodyIn(merged), "mine", "the user's value stays in the working blueprint while the clash is open");
  const clash = conflicts[0];
  assert.equal(clash.base.body, bodyIn(base), "the true base");
  assert.equal(clash.theirs.body, "theirs");
  assert.deepEqual([clash.baseRevision, clash.theirsRevision], [REVS.from, REVS.to]);
  assert.equal("mine" in clash || "mineAbsent" in clash, false, "a clash holds no user value");
  assert.deepEqual(re(base, withBody(base, "t", "x"), withBody(base, "t", "x")).conflicts, []);
});

test("a clash left untouched survives a second reapply with the user's value still in the working blueprint", () => {
  const base = small();
  const first = re(base, withBody(base, "t", "mine"), withBody(base, "t", "theirs"));
  const moved = withField(withBody(base, "t", "theirs"), "maxVisits", 9);
  const second = reapply(withBody(base, "t", "theirs"), first.merged, moved, { carried: first.conflicts, from: { id: 2, name: "r2" }, to: { id: 3, name: "r3" } });
  assert.equal(second.conflicts.length, 1);
  assert.equal(bodyIn(second.merged), "mine");
  assert.equal(second.merged.maxVisits, 9);
  assert.equal(second.conflicts[0].base.body, bodyIn(base), "the true base is kept through the second reapply");
  assert.deepEqual(second.conflicts[0].baseRevision, REVS.from);
  assert.deepEqual(second.conflicts[0].theirsRevision, { id: 3, name: "r3" });
  assert.equal(second.conflicts[0].choice, null);
});

test("a value typed into a clashed key after the clash opened is not dropped by the next reapply", () => {
  const base = small();
  const first = re(base, withBody(base, "t", "mine"), withBody(base, "t", "theirs"));
  const typed = withBody(first.merged, "t", "Third, typed after the clash.");
  const moved = withField(withBody(base, "t", "theirs"), "maxVisits", 9);
  const second = re(withBody(base, "t", "theirs"), typed, moved, first.conflicts);
  assert.equal(bodyIn(second.merged), "Third, typed after the clash.");
  assert.equal(second.conflicts.length, 1);
  assert.equal(second.conflicts[0].theirs.body, "theirs");
  assert.equal(second.conflicts[0].base.body, bodyIn(base));
});

test("a carried clash stays open when the new revision went back to the original base or changed again", () => {
  const base = small();
  const first = re(base, withBody(base, "t", "mine"), withBody(base, "t", "theirs"));
  const reverted = re(withBody(base, "t", "theirs"), first.merged, base, first.conflicts);
  assert.equal(reverted.conflicts.length, 1, "a revision that went back is not the user's choice");
  assert.equal(bodyIn(reverted.merged), "mine");
  const again = re(withBody(base, "t", "theirs"), first.merged, withBody(base, "t", "theirs again"), first.conflicts);
  assert.equal(again.conflicts[0].theirs.body, "theirs again");
  assert.equal(bodyIn(again.merged), "mine");
});

test("a carried clash whose key the user now holds exactly as the new revision does is dropped with the value kept", () => {
  const base = small();
  const first = re(base, withBody(base, "t", "mine"), withBody(base, "t", "theirs"));
  const agreed = re(withBody(base, "t", "theirs"), withBody(first.merged, "t", "same"), withBody(base, "t", "same"), first.conflicts);
  assert.deepEqual(agreed.conflicts, []);
  assert.equal(bodyIn(agreed.merged), "same");
});

test("only open clashes are carried: a clash kept as mine is not raised again when the loop moves on", () => {
  const base = small();
  const first = re(base, withBody(base, "t", "mine"), withBody(base, "t", "theirs"));
  const closed = first.conflicts.map((c) => ({ ...c, choice: "mine" }));
  const moved = withField(withBody(base, "t", "theirs"), "maxVisits", 9);
  const open = first.conflicts;
  const carriedOpen = re(withBody(base, "t", "theirs"), first.merged, moved, open);
  assert.equal(carriedOpen.conflicts.length, 1, "scenario: an open clash is raised again");
  const filtered = re(withBody(base, "t", "theirs"), first.merged, moved, closed.filter((c) => !c.choice));
  assert.deepEqual(filtered.conflicts, [], "a clash the user closed is the user's value against the new base");
  assert.equal(bodyIn(filtered.merged), "mine");
});

test("keeping mine writes nothing and keeping theirs writes their value or removes the key", () => {
  const base = small();
  const first = re(base, withBody(base, "t", "mine"), withBody(base, "t", "theirs"));
  const edited = withBody(first.merged, "t", "later edit");
  assert.equal(settle(edited, first.conflicts[0], "mine"), edited, "Keep mine returns the blueprint untouched");
  assert.equal(bodyIn(settle(edited, first.conflicts[0], "mine")), "later edit");
  assert.equal(bodyIn(settle(edited, first.conflicts[0], "theirs")), "theirs");
  const gone = cloneBlueprint(base);
  gone.nodes = gone.nodes.filter((n) => n.symbol !== "t");
  gone.edges = gone.edges.filter((e) => e.from !== "t");
  const removed = re(base, withBody(base, "t", "mine"), gone);
  assert.equal(removed.conflicts[0].theirsAbsent, true);
  assert.equal(settle(removed.merged, removed.conflicts[0], "theirs").nodes.some((n) => n.symbol === "t"), false);
});

test("the user's current value of a clashed key is read from the working blueprint, absent when the key is gone", () => {
  const base = small();
  const first = re(base, withBody(base, "t", "mine"), withBody(base, "t", "theirs"));
  assert.equal(currentOf(withBody(first.merged, "t", "now"), first.conflicts[0]).value.body, "now");
  const gone = cloneBlueprint(first.merged);
  gone.nodes = gone.nodes.filter((n) => n.symbol !== "t");
  assert.equal(currentOf(gone, first.conflicts[0]).absent, true);
});

test("a carried clash over a node the user added or a field they removed keeps both shapes", () => {
  const base = small();
  const added = cloneBlueprint(base);
  added.nodes.push({ symbol: "u", type: "process-prompt-template", name: "u", body: "added by me" });
  const theirs = cloneBlueprint(base);
  theirs.nodes.push({ symbol: "u", type: "process-prompt-template", name: "u", body: "added by them" });
  const first = re(base, added, theirs);
  const second = re(theirs, first.merged, withField(theirs, "maxVisits", 9), first.conflicts);
  assert.deepEqual(second.conflicts.map((c) => [c.kind, c.key, c.baseAbsent, c.theirsAbsent]), [["node", "u", true, false]]);
  assert.equal(second.merged.nodes.find((n) => n.symbol === "u").body, "added by me");
  const removed = withField(base, "maxVisits", undefined);
  const firstField = re(withField(base, "maxVisits", 5), removed, withField(base, "maxVisits", 6));
  assert.equal(firstField.merged.maxVisits, undefined, "the user's removal stays while the clash is open");
  const secondField = re(withField(base, "maxVisits", 6), firstField.merged, withField(base, "maxVisits", 8), firstField.conflicts);
  assert.deepEqual(secondField.conflicts.map((c) => [c.key, c.theirs]), [["maxVisits", 8]]);
  assert.equal(secondField.merged.maxVisits, undefined);
});

test("a node removed on one side and edited on the other clashes instead of vanishing", () => {
  const base = small();
  const theirs = cloneBlueprint(base);
  theirs.nodes = theirs.nodes.filter((n) => n.symbol !== "t");
  theirs.edges = theirs.edges.filter((e) => e.from !== "t");
  const { merged, conflicts } = re(base, withBody(base, "t", "mine"), theirs);
  const clash = conflicts.find((c) => c.key === "t");
  assert.ok(clash && clash.theirsAbsent);
  assert.equal(bodyIn(merged), "mine");
});

test("edges merge per endpoint pair: a retarget by me and an unrelated retarget by them both survive", () => {
  const base = small();
  const mine = withTransitions(base, "a", [{ to: "c", name: "", when: null, default: true }]);
  const theirs = withTransitions(base, "b", [{ to: "a", name: "", when: null, default: true }]);
  const { merged, conflicts } = re(base, mine, theirs);
  assert.deepEqual(conflicts, []);
  assert.deepEqual(merged.edges.filter((e) => !e.role).map((e) => `${e.from}>${e.to}`).sort(), ["a>c", "b>a"]);
});

test("a step whose symbol shifted between revisions shows as remove plus add and is never merged silently", () => {
  const base = small();
  const theirs = cloneBlueprint(base);
  theirs.nodes[3].symbol = "t2";
  theirs.edges[2].from = "t2";
  const { merged, conflicts } = re(base, withBody(base, "t", "mine"), theirs);
  assert.deepEqual(conflicts.map((c) => `${c.kind}:${c.key}`), ["node:t"]);
  assert.equal(merged.nodes.some((n) => n.symbol === "t2"), true);
});

test("a proposal combining both sides keeps every line either side added or changed, the user's first, and invents none", () => {
  const base = ["intro", "body", "end"];
  const appended = combinedText(threeWay(base, [...base, "mine paragraph"], [...base, "their paragraph"]));
  assert.equal(appended, "intro\nbody\nend\nmine paragraph\ntheir paragraph");
  const overlap = combinedText(threeWay(base, ["intro", "body mine", "end"], ["intro", "body theirs", "end"]));
  assert.equal(overlap, "intro\nbody mine\nbody theirs\nend");
  const lines = (text) => text.split("\n");
  for (const text of [appended, overlap]) for (const line of lines(text)) assert.equal(["intro", "body", "end", "mine paragraph", "their paragraph", "body mine", "body theirs"].includes(line), true);
});

test("lint and warnings sort per symbol, the rest becomes draft-level and the loader verdict is kept apart", () => {
  const bp = small();
  const mapped = mapFindings({ valid: false, lint: [{ symbol: "a", code: "self_edge", message: "an edge may not connect a node to itself" }, { symbol: "ghost", code: "unknown_symbol", message: "x" }, { symbol: "", code: "unknown_entry", message: "y" }], warnings: [{ symbol: "t", code: "w", message: "m" }], error: { code: "load", message: "boom" } }, bp);
  assert.deepEqual(countsOf(mapped, "a"), { lint: 1, warnings: 0 });
  assert.deepEqual(countsOf(mapped, "t"), { lint: 0, warnings: 1 });
  assert.deepEqual(mapped.unplaced.map((f) => f.symbol), ["ghost", ""]);
  assert.equal(mapped.all.length, 4);
  assert.deepEqual(mapped.error, { code: "load", message: "boom" });
  assert.equal(mapFindings(null, bp).all.length, 0);
  assert.equal(countText({ lint: 2, warnings: 1 }), "2 errors, 1 warning");
  assert.equal(countText({ lint: 0, warnings: 0 }), "");
});

test("an edge finding is shown on the transition row it concerns", () => {
  const bp = small();
  const rows = [{ to: "a", name: "", when: null, default: true }, { to: "b", name: "", when: null, default: false }];
  const self = mapFindings({ lint: [{ symbol: "a", code: "self_edge", message: "an edge may not connect a node to itself" }], warnings: [] }, bp);
  assert.deepEqual(rowFindings(self, "a", rows).map((r) => r.length), [1, 0]);
  const repeated = mapFindings({ lint: [{ symbol: "a", code: "repeated_edge_pair", message: "two edges connect a and b in either direction" }], warnings: [] }, bp);
  assert.deepEqual(rowFindings(repeated, "a", [{ to: "c" }, { to: "b" }]).map((r) => r.length), [0, 1]);
  assert.equal(mentions("two edges connect a and ab", "b"), false, "a symbol is matched as a whole word");
});

test("a draft is based on the current revision and counts its own changes", () => {
  const revision = gangolfRevision();
  const loop = { id: 3, name: "L", current: { id: 12, name: "r2" }, history: [{ revision: 11 }, { revision: 12 }] };
  const draft = newDraft(loop, revision);
  assert.equal(draft.base.id, 12);
  assert.deepEqual(draft.known, [11, 12]);
  assert.equal(hasWork(draft), false);
  assert.equal(changeCount(draft), 0);
  draft.working = withField(draft.working, "maxVisits", 99);
  assert.equal(hasWork(draft), true);
  assert.equal(changeCount(draft), 1);
  assert.deepEqual(draft.base.blueprint, revision.blueprint, "the base is untouched");
});

test("only a loadable version 2 revision may be edited", () => {
  assert.equal(editability({ integrity: { status: "loadable" }, blueprint: { version: 2 } }).allowed, true);
  assert.match(editability({ integrity: { status: "loadable" }, blueprint: { version: 1 } }).reason, /version 1/);
  assert.match(editability({ integrity: { status: "not_loadable" } }).reason, /does not load/);
  assert.match(editability({ integrity: { status: "loadable" } }).reason, /does not load/);
});

test("a lost publish is the revision built on the draft's base, new to the draft and created no earlier than the attempt", () => {
  const draft = { base: { id: 12 }, known: [11, 12], outcomeUnknown: { at: "2026-12-09T10:00:05.400Z" } };
  const entry = (revision, basedOn, createdAt) => ({ revision, basedOn, createdAt });
  const landed = (...entries) => landedRevision({ history: [entry(11), entry(12, 11), ...entries] }, draft);
  assert.equal(landed(entry(13, 12, "2026-12-09T10:00:07Z")).revision, 13);
  assert.equal(landed(entry(13, 12, "2026-12-09T10:00:05Z")).revision, 13, "a stamp is whole seconds, so the attempt second counts");
  assert.equal(landed(entry(13, 12, "2026-12-09T10:00:04Z")), null, "published before the attempt, by someone else");
  assert.equal(landed(entry(13, 99, "2026-12-09T10:00:07Z")), null, "built on another base");
  assert.equal(landed(entry(13, 12, "2026-12-09T10:00:07Z"), entry(14, 12, "2026-12-09T10:00:09Z")).revision, 13, "the first one after the attempt");
  assert.equal(landedRevision({ history: [entry(11), entry(12, 11), entry(13, 12, "2026-12-09T10:00:07Z")] }, { ...draft, known: [11, 12, 13] }), null, "already in the history the draft knew");
  assert.equal(landedRevision({ history: [entry(13, 12, "2026-12-09T10:00:07Z")] }, { ...draft, outcomeUnknown: null }), null, "no attempt, no outcome to find");
});

test("each publish failure says the draft is kept and names the node ids it leaves behind", () => {
  const incomplete = publishFailure(new ApiError("publication_failed", 502, "publication_incomplete", "stopped", { allocated: [5, 6] }));
  assert.match(incomplete.text, /loop is unchanged/);
  assert.deepEqual(incomplete.allocated, [5, 6]);
  assert.match(publishFailure(new ApiError("graph_unavailable", 502, "graph_unavailable", "")).text, /kept/);
  assert.match(publishFailure(new ApiError("rejected", 422, "invalid_request", "does not load now")).text, /does not load now/);
  assert.match(publishFailure(new ApiError("internal", 500, "", "boom")).text, /HTTP 500/);
  assert.deepEqual(publishFailure(new ApiError("other", 418, "", "x")).allocated, []);
});

test("a draft survives a reload through session storage and is gone after clear", () => {
  const storage = memoryStorage();
  const draft = newDraft({ id: 3, name: "L", current: { id: 12 }, history: [] }, gangolfRevision());
  draft.working = withField(draft.working, "maxVisits", 4);
  assert.equal(createDraftStore(storage).save(draft), true);
  const reloaded = createDraftStore(storage).load(3);
  assert.equal(reloaded.working.maxVisits, 4);
  assert.equal(reloaded.base.id, 12);
  assert.deepEqual(createDraftStore(storage).all().map((d) => d.loopId), [3]);
  const store = createDraftStore(storage);
  store.clear(3);
  assert.equal(createDraftStore(storage).load(3), null);
  assert.equal(storage.data.size, 0);
});

test("a load never returns a copy older than the newest one saved in this page, even when a later write was refused", () => {
  const data = new Map();
  let writes = 0;
  const storage = { length: 0, key: () => null, getItem: (k) => (data.has(k) ? data.get(k) : null), removeItem: (k) => data.delete(k), setItem: (k, v) => { writes += 1; if (writes > 1) throw new Error("quota"); data.set(k, v); } };
  const store = createDraftStore(storage);
  const draft = newDraft({ id: 3, name: "L", current: { id: 12 }, history: [] }, gangolfRevision());
  draft.note = "first";
  assert.equal(store.save(draft), true);
  draft.note = "second, and longer";
  assert.equal(store.save(draft), false);
  assert.equal(data.size, 1, "the stored copy is the older one");
  assert.equal(store.load(3).note, "second, and longer");
  assert.equal(store.all()[0].note, "second, and longer");
  assert.equal(createDraftStore(storage).load(3).note, "first", "only a reload falls back to what was stored");
});

test("a draft cleared while the storage refuses the removal is not served again from the stored copy", () => {
  const data = new Map();
  const storage = { length: 0, key: () => null, getItem: (k) => (data.has(k) ? data.get(k) : null), setItem: (k, v) => data.set(k, v), removeItem: () => { throw new Error("blocked"); } };
  const store = createDraftStore(storage);
  const draft = newDraft({ id: 3, name: "L", current: { id: 12 }, history: [] }, gangolfRevision());
  draft.note = "gone";
  store.save(draft);
  store.clear(3);
  assert.equal(store.load(3), null);
  draft.note = "again";
  store.save(draft);
  assert.equal(store.load(3).note, "again");
});

test("an open clash is counted once, through the change it shows against the base, and a draft whose only change clashes holds work", () => {
  const base = small();
  const first = re(base, withBody(base, "t", "mine"), withBody(base, "t", "theirs"));
  const draft = newDraft({ id: 3, name: "L", current: { id: 12 }, history: [] }, gangolfRevision());
  assert.equal(hasWork(draft), false);
  draft.base = { id: 2, name: "r2", hash: "h", blueprint: withBody(base, "t", "theirs") };
  draft.working = first.merged;
  draft.conflicts = first.conflicts;
  assert.equal(hasWork(draft), true, "the user's value differs from the new base");
  assert.equal(changeCount(draft), 1);
  const typedBack = { ...draft, working: draft.base.blueprint };
  assert.equal(typedBack.conflicts.filter((c) => !c.choice).length, 1, "the clash is still open");
  assert.equal(hasWork(typedBack), false, "an open clash typed back to exactly theirs holds nothing to lose");
  draft.conflicts = [];
  assert.equal(changeCount(draft), 1, "closing the clash does not change what a discard loses");
  draft.working = draft.base.blueprint;
  assert.equal(hasWork(draft), false);
  const store = createDraftStore(memoryStorage());
  draft.note = "n";
  store.save(draft);
  assert.equal(store.anyWork(), true);
});

test("reads and saves are clones: changing what was saved or what was loaded does not change the stored draft", () => {
  const store = createDraftStore(memoryStorage());
  const draft = newDraft({ id: 3, name: "L", current: { id: 12 }, history: [] }, gangolfRevision());
  draft.note = "kept";
  store.save(draft);
  draft.note = "changed after save";
  draft.working.entry = "elsewhere";
  const loaded = store.load(3);
  assert.equal(loaded.note, "kept");
  assert.notEqual(loaded.working.entry, "elsewhere");
  loaded.note = "changed after load";
  assert.equal(store.load(3).note, "kept");
});

test("a refused write reports it and the draft is still served from memory", () => {
  const storage = memoryStorage(true);
  const store = createDraftStore(storage);
  const draft = newDraft({ id: 3, name: "L", current: { id: 12 }, history: [] }, gangolfRevision());
  draft.note = "kept";
  assert.equal(store.save(draft), false);
  assert.equal(store.load(3).note, "kept");
  assert.equal(store.anyWork(), true);
  store.clear(3);
  assert.equal(store.load(3), null);
});

test("a broken stored value is ignored and the token key is never touched", () => {
  const storage = memoryStorage();
  storage.setItem("processor.draft.3", "{not json");
  storage.setItem("processor.draft.4", JSON.stringify({ v: 1, loopId: 4 }));
  storage.setItem("processor.token", "secret");
  const store = createDraftStore(storage);
  assert.equal(store.load(3), null);
  assert.equal(store.load(4), null);
  store.clear(3);
  assert.equal(storage.getItem("processor.token"), "secret");
});

test("the leave-page guard is armed exactly when a draft holds work", () => {
  const storage = memoryStorage();
  const store = createDraftStore(storage);
  let listener;
  armLeaveGuard({ addEventListener: (name, fn) => (listener = fn) }, store);
  const fire = () => {
    const event = { prevented: false, preventDefault() { this.prevented = true; } };
    listener(event);
    return event;
  };
  assert.equal(fire().prevented, false);
  const draft = newDraft({ id: 3, name: "L", current: { id: 12 }, history: [] }, gangolfRevision());
  store.save(draft);
  assert.equal(fire().prevented, false, "a draft equal to its base holds no work");
  store.save({ ...draft, working: withField(draft.working, "maxVisits", 3) });
  assert.equal(fire().prevented, true);
  store.clear(3);
  assert.equal(fire().prevented, false);
});

test("edited symbols name the nodes and the sources of transitions that differ from the base", () => {
  const base = small();
  const working = withTransitions(withBody(base, "t", "changed"), "a", [{ to: "c", name: "", when: null, default: true }]);
  const names = editedSymbols(changeSet(base, working));
  assert.equal(names.has("t"), true);
  assert.equal(names.has("a"), true);
  assert.equal(names.has("b"), false);
});
