import test from "node:test";
import assert from "node:assert/strict";
import { buildModel } from "../static/js/model.js";
import { layout } from "../static/js/layout.js";
import { gangolfRevision, smallRevision } from "./fixtures.mjs";

function run(revision) {
  const model = buildModel(revision);
  return { model, result: layout(model) };
}

test("layout is deterministic", () => {
  const first = run(gangolfRevision()).result;
  const second = run(gangolfRevision()).result;
  assert.deepEqual(first, second);
  assert.ok(Object.keys(first.nodes).length === 12);
});

test("the Gangolf cycle produces exactly one back edge, assess_again to execute_tool", () => {
  const { model, result } = run(gangolfRevision());
  const back = result.edges.filter((edge) => edge.back);
  assert.equal(back.length, 1);
  assert.equal(back[0].from, "assess_again");
  assert.equal(back[0].to, "execute_tool");
  assert.equal(result.edges.length, model.transitions.length);
});

test("every other transition runs forward in rank", () => {
  const { result } = run(gangolfRevision());
  const forward = result.edges.filter((edge) => !edge.back);
  assert.equal(forward.length, 12);
  for (const edge of forward) assert.ok(result.nodes[edge.to].rank > result.nodes[edge.from].rank, `${edge.from} -> ${edge.to}`);
});

test("the entry is on rank 0 at the top", () => {
  const { result } = run(gangolfRevision());
  assert.equal(result.nodes.recall_context.rank, 0);
  const tops = Object.values(result.nodes).map((n) => n.y);
  assert.equal(result.nodes.recall_context.y, Math.min(...tops));
});

test("steps in one rank do not overlap", () => {
  const { result } = run(gangolfRevision());
  const nodes = Object.values(result.nodes);
  for (const a of nodes) {
    for (const b of nodes) {
      if (a === b) continue;
      const apart = a.x + a.w <= b.x || b.x + b.w <= a.x || a.y + a.h <= b.y || b.y + b.h <= a.y;
      assert.ok(apart, `${a.symbol} overlaps ${b.symbol}`);
    }
  }
});

test("the exception handler and unreachable steps go into their own lanes", () => {
  const revision = smallRevision(["a", "b", "boom", "after", "orphan"], [["a", "b"], ["boom", "after"]], "a", "boom");
  const { result } = run(revision);
  assert.equal(result.nodes.a.lane, "main");
  assert.equal(result.nodes.b.lane, "main");
  assert.equal(result.nodes.boom.lane, "exception");
  assert.equal(result.nodes.after.lane, "exception");
  assert.equal(result.nodes.orphan.lane, "unreachable");
  assert.deepEqual(result.lanes.map((lane) => lane.id), ["main", "exception", "unreachable"]);
  assert.ok(result.nodes.boom.y > result.nodes.b.y);
  assert.ok(result.nodes.orphan.y > result.nodes.after.y);
});

test("a step reachable from the entry stays in the main lane even if the handler also reaches it", () => {
  const revision = smallRevision(["a", "b", "boom"], [["a", "b"], ["boom", "b"]], "a", "boom");
  const { result } = run(revision);
  assert.equal(result.nodes.b.lane, "main");
  assert.equal(result.nodes.boom.lane, "exception");
  assert.equal(result.edges.find((edge) => edge.from === "boom").cross, true);
});

test("a self transition and a loop back to the entry are returns", () => {
  const revision = smallRevision(["a", "b"], [["a", "b"], ["b", "a"], ["b", "b"]], "a");
  const { result } = run(revision);
  const back = result.edges.filter((edge) => edge.back).map((edge) => `${edge.from}>${edge.to}`).sort();
  assert.deepEqual(back, ["b>a", "b>b"]);
  assert.equal(result.nodes.a.rank, 0);
  assert.equal(result.nodes.b.rank, 1);
});

test("a diamond ranks the join below both branches and leaves a single row of branches", () => {
  const revision = smallRevision(["a", "l", "r", "j"], [["a", "l"], ["a", "r"], ["l", "j"], ["r", "j"]], "a");
  const { result } = run(revision);
  assert.equal(result.nodes.l.rank, 1);
  assert.equal(result.nodes.r.rank, 1);
  assert.equal(result.nodes.j.rank, 2);
  assert.notEqual(result.nodes.l.x, result.nodes.r.x);
});

test("a graph without steps lays out empty", () => {
  const { result } = run(smallRevision([], [], ""));
  assert.deepEqual(result.nodes, {});
  assert.deepEqual(result.edges, []);
});

test("a transition that skips ranks detours through a left channel clear of every box", () => {
  const revision = smallRevision(["a", "b", "c", "d"], [["a", "b"], ["b", "c"], ["c", "d"], ["a", "d"]], "a");
  const { result } = run(revision);
  const skip = result.edges.find((edge) => edge.from === "a" && edge.to === "d");
  assert.equal(skip.long, true);
  assert.equal(skip.points.length, 6);
  const left = Math.min(...Object.values(result.nodes).map((n) => n.x));
  assert.ok(skip.points[2][0] < left, "the channel lies left of all boxes");
  assert.ok(skip.points[2][0] >= 0);
  assert.equal(result.edges.filter((edge) => edge.long).length, 1);
});

test("the Gangolf long transitions all detour and stay inside the drawing", () => {
  const { result } = run(gangolfRevision());
  const long = result.edges.filter((edge) => edge.long);
  assert.ok(long.length >= 1);
  for (const edge of result.edges) for (const [x, y] of edge.points) {
    assert.ok(x >= 0 && x <= result.width && y >= 0 && y <= result.height, `${edge.from}->${edge.to}`);
  }
});

test("detours run only through the gaps between rows and the side channels, never through a box", () => {
  const revision = smallRevision(["a", "b", "c", "d"], [["a", "b"], ["a", "c"], ["b", "d"], ["c", "d"], ["c", "b"], ["d", "a"]], "a");
  const { result } = run(revision);
  const boxes = Object.values(result.nodes);
  for (const edge of result.edges.filter((e) => e.points.length > 2 && !e.self)) {
    for (let i = 1; i < edge.points.length - 2; i += 1) {
      const [x1, y1] = edge.points[i];
      const [x2, y2] = edge.points[i + 1];
      for (const box of boxes) {
        const hit = Math.max(x1, x2) > box.x && Math.min(x1, x2) < box.x + box.w && Math.max(y1, y2) > box.y && Math.min(y1, y2) < box.y + box.h;
        assert.ok(!hit, `${edge.from}->${edge.to} crosses ${box.symbol}`);
      }
    }
  }
});

test("the longest path decides the rank of a join", () => {
  const revision = smallRevision(["a", "w", "x", "y", "n"], [["a", "w"], ["a", "x"], ["x", "y"], ["y", "n"], ["w", "n"]], "a");
  const { result } = run(revision);
  assert.equal(result.nodes.n.rank, 3);
  for (const edge of result.edges.filter((e) => !e.back)) assert.ok(result.nodes[edge.to].rank > result.nodes[edge.from].rank, `${edge.from} -> ${edge.to}`);
});

test("several long transitions each get their own channel inside the drawing", () => {
  const revision = smallRevision(["a", "b", "c", "d", "e"], [["a", "b"], ["b", "c"], ["c", "d"], ["d", "e"], ["a", "d"], ["b", "e"]], "a");
  const { result } = run(revision);
  const long = result.edges.filter((edge) => edge.long);
  assert.equal(long.length, 2);
  const left = Math.min(...Object.values(result.nodes).map((n) => n.x));
  const channels = long.map((edge) => edge.points[2][0]);
  assert.equal(new Set(channels).size, 2);
  for (const x of channels) assert.ok(x >= 0 && x < left, `channel ${x}`);
  for (const edge of result.edges) for (const [x] of edge.points) assert.ok(x >= 0, `${edge.from}->${edge.to}`);
});

const RETRY = [["initialize", "attempt"], ["attempt", "check"], ["check", "retry"], ["retry", "attempt"], ["check", "finish"]];

function touches(points, box) {
  for (let i = 0; i < points.length - 1; i += 1) {
    const [x1, y1] = points[i];
    const [x2, y2] = points[i + 1];
    const [left, right, top, bottom] = [Math.min(x1, x2), Math.max(x1, x2), Math.min(y1, y2), Math.max(y1, y2)];
    if (right >= box.x && left <= box.x + box.w && bottom >= box.y && top <= box.y + box.h) return true;
  }
  return false;
}

test("a loop-back leaves and enters by the side of its two steps and touches no other box, on the retry and Gangolf shapes", () => {
  const retry = run(smallRevision(["initialize", "attempt", "check", "retry", "finish"], RETRY, "initialize")).result;
  const loop = retry.edges.find((edge) => edge.from === "retry" && edge.to === "attempt");
  assert.equal(loop.back, true);
  assert.equal(loop.side, "left", "finish shares the row of retry on the right, so the return goes left");
  assert.equal(loop.points.length, 4);
  const gangolf = run(gangolfRevision()).result;
  const tool = gangolf.edges.find((edge) => edge.from === "assess_again" && edge.to === "execute_tool");
  assert.equal(tool.side, "right");
  for (const [result, edge] of [[retry, loop], [gangolf, tool]]) {
    const [from, to] = [result.nodes[edge.from], result.nodes[edge.to]];
    const others = Object.values(result.nodes).filter((node) => node !== from && node !== to);
    for (const box of others) assert.equal(touches(edge.points, box), false, `${edge.from}->${edge.to} touches ${box.symbol}`);
    const [start, end] = [edge.points[0], edge.points[edge.points.length - 1]];
    const edgeX = edge.side === "right" ? (box) => box.x + box.w : (box) => box.x;
    assert.deepEqual([start[0], start[1]], [edgeX(from), from.y + from.h / 2]);
    assert.deepEqual([end[0], end[1]], [edgeX(to), to.y + to.h / 2]);
    const channel = edge.points[1][0];
    const all = Object.values(result.nodes);
    if (edge.side === "right") assert.ok(channel > Math.max(...all.map((box) => box.x + box.w)));
    else assert.ok(channel < Math.min(...all.map((box) => box.x)));
    assert.ok(channel >= 0 && channel <= result.width);
  }
});

test("the label room of a side loop lies inside the drawing", () => {
  const retry = run(smallRevision(["initialize", "attempt", "check", "retry", "finish"], RETRY, "initialize")).result;
  const loop = retry.edges.find((edge) => edge.back);
  assert.ok(loop.labelAt[0] + 120 <= Math.min(...Object.values(retry.nodes).map((box) => box.x)) + 1);
  const gangolf = run(gangolfRevision()).result;
  const tool = gangolf.edges.find((edge) => edge.back);
  assert.ok(tool.labelAt[0] + 120 <= gangolf.width);
});

test("a loop-back whose steps have neighbours on both sides falls back to the gap route, still clear of every box", () => {
  const revision = smallRevision(["a", "b", "c", "d", "e", "f", "h"], [["a", "b"], ["a", "c"], ["a", "d"], ["b", "e"], ["c", "f"], ["d", "h"], ["f", "a"]], "a");
  const { result } = run(revision);
  const back = result.edges.find((edge) => edge.from === "f" && edge.to === "a");
  assert.equal(back.back, true);
  assert.equal(back.side, undefined);
  assert.equal(back.points.length, 6);
  for (const box of Object.values(result.nodes).filter((node) => node.symbol !== "f" && node.symbol !== "a")) {
    assert.equal(touches(back.points.slice(1, -1), box), false, `touches ${box.symbol}`);
  }
});
