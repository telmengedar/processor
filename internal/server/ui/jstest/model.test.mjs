import test from "node:test";
import assert from "node:assert/strict";
import { buildModel } from "../static/js/model.js";
import { gangolfRevision } from "./fixtures.mjs";

test("the Gangolf v2 export splits into steps, members, transitions and references", () => {
  const model = buildModel(gangolfRevision());
  assert.equal(model.steps.length, 12);
  assert.equal(model.members.length, 8);
  assert.equal(model.transitions.length, 13);
  assert.equal(model.references.length, 14);
  assert.equal(model.entry, "recall_context");
});

test("references attach to the steps they serve, one member serving several steps", () => {
  const model = buildModel(gangolfRevision());
  const assess = model.bySymbol.get("assess_situation");
  assert.deepEqual(assess.prompts.map((m) => m.symbol), ["assessment_template"]);
  assert.deepEqual(assess.tools.map((m) => m.symbol), ["read", "recall"]);
  const serving = model.steps.filter((step) => step.tools.some((m) => m.symbol === "read"));
  assert.equal(serving.length, 3);
});

test("step kind and provenance come from the body and the provenance map", () => {
  const model = buildModel(gangolfRevision());
  const step = model.bySymbol.get("load_persona");
  assert.equal(step.kind, "action");
  assert.equal(step.provenance.type, "process-step");
  assert.ok(step.provenance.node >= 1000);
});

test("transitions keep when, default and blueprint order", () => {
  const model = buildModel(gangolfRevision());
  const out = model.outgoing.get("assess_situation");
  assert.equal(out.length, 2);
  assert.deepEqual(out[0].when, { path: "kind", equals: "tool" });
  assert.equal(out[0].default, false);
  assert.equal(model.outgoing.get("recall_context")[0].default, true);
});
