import test from "node:test";
import assert from "node:assert/strict";
import { collapseRows, linesOf, threeWay } from "../static/js/textdiff.js";

const tags = (rows) => rows.map((r) => `${r.tag}:${r.text}`);

test("two different paragraphs appended to the same text are both marked, each as its side's", () => {
  const rows = threeWay(["a", "b"], ["a", "b", "mine"], ["a", "b", "theirs"]);
  assert.deepEqual(tags(rows), ["same:a", "same:b", "mine:mine", "theirs:theirs"]);
});

test("the same line added by both sides is marked as both, and a line one side removed is marked as removed by it", () => {
  assert.deepEqual(tags(threeWay(["a"], ["a", "x"], ["a", "x"])), ["same:a", "both:x"]);
  assert.deepEqual(tags(threeWay(["a", "b"], ["a"], ["a", "b"])), ["same:a", "mine-del:b"]);
  assert.deepEqual(tags(threeWay(["a", "b"], ["a", "b"], ["b"])), ["theirs-del:a", "same:b"]);
});

test("a line both sides rewrote differently shows as removed by both with each rewrite marked", () => {
  assert.deepEqual(tags(threeWay(["a", "end"], ["a", "mine"], ["a", "theirs"])), ["same:a", "both-del:end", "mine:mine", "theirs:theirs"]);
});

test("a text with no base lines shows every line as added", () => {
  assert.deepEqual(tags(threeWay([], ["x"], [])), ["mine:x"]);
});

test("unchanged stretches collapse to one context line and a count, so the first difference is at the top", () => {
  const rows = threeWay(Array.from({ length: 30 }, (_, i) => `l${i}`), [...Array.from({ length: 30 }, (_, i) => `l${i}`), "m"], Array.from({ length: 30 }, (_, i) => `l${i}`));
  const shown = collapseRows(rows, 1);
  assert.deepEqual(shown.map((r) => r.tag), ["gap", "same", "mine"]);
  assert.equal(shown[0].count, 29);
  assert.deepEqual(collapseRows([{ tag: "same", text: "a" }]).map((r) => r.tag), ["gap"]);
});

test("a text too large to compare is shown as wholly replaced instead of stalling", () => {
  const big = Array.from({ length: 2100 }, (_, i) => `l${i}`);
  const rows = threeWay(big, [...big, "x"], big);
  assert.equal(rows.filter((r) => r.tag === "mine-del" || r.tag === "both-del" || r.tag === "theirs-del").length >= 1, true);
});

test("lines of an absent text are none, of an empty text one empty line", () => {
  assert.deepEqual(linesOf(null), []);
  assert.deepEqual(linesOf(""), [""]);
  assert.deepEqual(linesOf("a\nb"), ["a", "b"]);
});
