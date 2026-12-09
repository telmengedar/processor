import test from "node:test";
import assert from "node:assert/strict";
import { loopHash, parseRoute, processHash } from "../static/js/router.js";
import { bodyText, ellipsize, formatTime, predicateText, shortHash, transitionDetail, transitionLabel } from "../static/js/format.js";

test("routes parse to their views", () => {
  assert.deepEqual(parseRoute(""), { name: "loops" });
  assert.deepEqual(parseRoute("#"), { name: "loops" });
  assert.deepEqual(parseRoute("#/loops"), { name: "loops" });
  assert.deepEqual(parseRoute("#/loops/12"), { name: "loop", id: "12" });
  assert.deepEqual(parseRoute("#/processes"), { name: "processes" });
  assert.deepEqual(parseRoute("#/processes/12"), { name: "process", id: "12", select: "", run: "" });
  assert.deepEqual(parseRoute("#/processes/12?select=read"), { name: "process", id: "12", select: "read", run: "" });
  assert.deepEqual(parseRoute("#/processes/12/runs"), { name: "runs", id: "12", status: "", from: "", to: "" });
  assert.deepEqual(parseRoute("#/runs"), { name: "runs", id: "", status: "", from: "", to: "" });
  assert.deepEqual(parseRoute("#/runs/abc"), { name: "run", runId: "abc", step: "" });
});

test("malformed routes are unknown", () => {
  for (const hash of ["#/nope", "#/loops/0", "#/loops/x", "#/loops/1/other", "#/loops/0/edit", "#/processes/0", "#/processes/x", "#/processes/1/2/3", "#/processes/1/other"]) {
    assert.deepEqual(parseRoute(hash), { name: "unknown" }, hash);
  }
});

test("loop hashes round-trip", () => {
  assert.deepEqual(parseRoute(loopHash(9)), { name: "loop", id: "9" });
});

test("process hashes round-trip", () => {
  assert.deepEqual(parseRoute(processHash(5, "a b")), { name: "process", id: "5", select: "a b", run: "" });
  assert.equal(processHash(5), "#/processes/5");
});

test("hash display shortens only long hashes and drops the algorithm prefix", () => {
  assert.equal(shortHash("sha256:0123456789abcdef"), "0123456789ab…");
  assert.equal(shortHash("abc"), "abc");
  assert.equal(shortHash(undefined), "");
});

test("times format in UTC and tolerate garbage", () => {
  assert.equal(formatTime("2026-12-08T10:30:59Z"), "2026-12-08 10:30 UTC");
  assert.equal(formatTime("not a time"), "not a time");
  assert.equal(formatTime(""), "");
});

test("predicates and transition labels", () => {
  const when = { path: "kind", equals: "tool" };
  assert.equal(predicateText(when), 'kind = "tool"');
  assert.equal(predicateText(null), "");
  assert.equal(transitionLabel({ name: "go", when }), "go");
  assert.equal(transitionLabel({ when }), 'kind = "tool"');
  assert.equal(transitionLabel({ default: true }), "default");
  assert.equal(transitionLabel({}), "");
});

test("bodies render strings verbatim and objects as indented JSON; ellipsize truncates", () => {
  assert.equal(bodyText("line\nline"), "line\nline");
  assert.equal(bodyText({ a: 1 }), '{\n  "a": 1\n}');
  assert.equal(ellipsize("abcdef", 4), "abc…");
  assert.equal(ellipsize("abc", 4), "abc");
});

test("transition detail shows the name, the whole predicate and the default flag", () => {
  const when = { path: "kind", equals: "tool" };
  assert.equal(transitionDetail({ name: "go", when }), 'go · kind = "tool"');
  assert.equal(transitionDetail({ when }), 'kind = "tool"');
  assert.equal(transitionDetail({ name: "exit", default: true }), "exit · default");
  assert.equal(transitionDetail({}), "unconditional");
});
