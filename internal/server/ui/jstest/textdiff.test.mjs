import test from "node:test";
import assert from "node:assert/strict";
import { collapseRows, combinedText, linesOf, threeWay } from "../static/js/textdiff.js";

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

test("when their changed range ends before the user's, the user's lines still come first in the proposal", () => {
  assert.equal(combinedText(threeWay(["A", "B", "C"], ["Z"], ["A", "B2", "C"])), "Z\nB2");
  assert.deepEqual(tags(threeWay(["A", "B", "C"], ["Z"], ["A", "B2", "C"])).filter((row) => /^(mine|theirs):/.test(row)), ["mine:Z", "theirs:B2"]);
  assert.equal(combinedText(threeWay(["a", "b", "c", "d"], ["a", "X", "Y", "d"], ["a", "b", "T", "d"])), "a\nX\nY\nT\nd");
});

test("a line only one side removed is dropped from the proposal, whichever side it is", () => {
  assert.equal(combinedText(threeWay(["A", "B", "C", "D"], ["A", "B2", "C", "D"], ["A", "B", "C"])), "A\nB2\nC");
  assert.equal(combinedText(threeWay(["A", "B", "C", "D"], ["A", "B", "C"], ["A", "B2", "C", "D"])), "A\nB2\nC");
});

test("in every changed stretch of any pair of edits, no line of theirs comes before a line of the user's", () => {
  let seed = 7;
  const next = (n) => {
    seed = (seed * 1103515245 + 12345) % 2147483648;
    return Math.floor(seed / 65536) % n;
  };
  const edit = (lines) => {
    const out = [...lines];
    for (let k = next(3) + 1; k > 0; k -= 1) {
      const at = next(out.length + 1);
      const roll = next(3);
      if (roll === 0) out.splice(at, 1);
      else if (roll === 1) out.splice(at, 0, `n${next(50)}`);
      else out.splice(at, 1, `r${next(50)}`);
    }
    return out;
  };
  let stretches = 0;
  for (let round = 0; round < 400; round += 1) {
    const base = Array.from({ length: 2 + next(7) }, (_, i) => `b${i}`);
    const rows = threeWay(base, edit(base), edit(base));
    let sawTheirs = false;
    for (const row of rows) {
      if (row.tag === "same") sawTheirs = false;
      else if (row.tag === "theirs") sawTheirs = true;
      else if (row.tag === "mine" || row.tag === "both") {
        assert.equal(sawTheirs, false, `a user line follows a line of theirs in ${JSON.stringify(rows)}`);
        stretches += 1;
      }
    }
  }
  assert.equal(stretches > 100, true, "the sweep produced stretches with user lines");
});

test("combining a proposal with the same newer text again changes nothing", () => {
  const base = ["intro", "body", "end"];
  const first = combinedText(threeWay(base, [...base, "mine paragraph"], [...base, "their paragraph"]));
  assert.equal(first, "intro\nbody\nend\nmine paragraph\ntheir paragraph");
  assert.equal(combinedText(threeWay(base, linesOf(first), [...base, "their paragraph"])), first);
  const overlap = combinedText(threeWay(base, ["intro", "body mine", "end"], ["intro", "body theirs", "end"]));
  assert.equal(combinedText(threeWay(base, linesOf(overlap), ["intro", "body theirs", "end"])), overlap);
});

test("a line both sides added in one changed stretch is marked as both and written once", () => {
  assert.deepEqual(tags(threeWay(["a"], ["a", "x", "y"], ["a", "y"])), ["same:a", "mine:x", "both:y"]);
});

test("combining again is stable for any pair of edits", () => {
  let seed = 11;
  const next = (n) => {
    seed = (seed * 1103515245 + 12345) % 2147483648;
    return Math.floor(seed / 65536) % n;
  };
  const edit = (lines) => {
    const out = [...lines];
    for (let k = next(3) + 1; k > 0; k -= 1) {
      const at = next(out.length + 1);
      const roll = next(3);
      if (roll === 0) out.splice(at, 1);
      else if (roll === 1) out.splice(at, 0, `n${next(50)}`);
      else out.splice(at, 1, `r${next(50)}`);
    }
    return out;
  };
  for (let round = 0; round < 400; round += 1) {
    const base = Array.from({ length: 2 + next(7) }, (_, i) => `b${i}`);
    const mine = edit(base);
    const theirs = edit(base);
    const once = combinedText(threeWay(base, mine, theirs));
    assert.equal(combinedText(threeWay(base, linesOf(once), theirs)), once, JSON.stringify({ base, mine, theirs }));
  }
});
