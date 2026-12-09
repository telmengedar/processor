import test from "node:test";
import assert from "node:assert/strict";
import { createPager } from "../static/js/pager.js";

function deferred() {
  let resolve;
  let reject;
  const promise = new Promise((res, rej) => {
    resolve = res;
    reject = rej;
  });
  return { promise, resolve, reject };
}

function setup() {
  const pending = [];
  const calls = [];
  const pager = createPager((query) => {
    calls.push(query);
    const d = deferred();
    pending.push(d);
    return d.promise;
  });
  return { pager, pending, calls };
}

const page = (names, next) => ({ processes: names.map((name, id) => ({ id, name })), continue: next });

test("a first page reports its rows and whether more follow", async () => {
  const { pager, pending } = setup();
  const result = pager.reset("");
  pending[0].resolve(page(["a", "b"], 2));
  const got = await result;
  assert.equal(got.processes.length, 2);
  assert.equal(got.hasMore, true);
  assert.equal(got.prefix, "");
});

test("more continues from the cursor of the current filter", async () => {
  const { pager, pending, calls } = setup();
  const first = pager.reset("gang");
  pending[0].resolve(page(["a"], 7));
  await first;
  const next = pager.more();
  pending[1].resolve(page(["b"], undefined));
  const got = await next;
  assert.deepEqual(calls[1], { prefix: "gang", cursor: 7 });
  assert.equal(got.hasMore, false);
});

test("a Load more that finishes after a filter submit is discarded and leaves the cursor alone", async () => {
  const { pager, pending, calls } = setup();
  const first = pager.reset("");
  pending[0].resolve(page(["a"], 50));
  await first;
  const stale = pager.more();
  const filtered = pager.reset("Gangolf");
  pending[2].resolve(page(["Gangolf Chat v2"], undefined));
  const fresh = await filtered;
  pending[1].resolve(page(["unrelated 1", "unrelated 2"], 99));
  assert.equal(await stale, null);
  assert.equal(fresh.processes.length, 1);
  assert.equal(fresh.hasMore, false);
  const again = pager.more();
  pending[3].resolve(page([], undefined));
  await again;
  assert.deepEqual(calls[3], { prefix: "Gangolf", cursor: null });
});

test("a Load more that finishes before the filter response is also discarded", async () => {
  const { pager, pending } = setup();
  const first = pager.reset("");
  pending[0].resolve(page(["a"], 50));
  await first;
  const stale = pager.more();
  const filtered = pager.reset("x");
  pending[1].resolve(page(["late"], 99));
  assert.equal(await stale, null);
  pending[2].resolve(page(["x1"], undefined));
  assert.equal((await filtered).processes[0].name, "x1");
});

test("of two overlapping filters only the later one is delivered", async () => {
  const { pager, pending } = setup();
  const one = pager.reset("a");
  const two = pager.reset("b");
  pending[1].resolve(page(["b1"], undefined));
  pending[0].resolve(page(["a1"], undefined));
  assert.equal(await one, null);
  assert.equal((await two).prefix, "b");
});

test("a failure of the current request is raised and a stale failure is swallowed", async () => {
  const { pager, pending } = setup();
  const stale = pager.reset("a");
  const current = pager.reset("b");
  pending[0].reject(new Error("old"));
  assert.equal(await stale, null);
  pending[1].reject(new Error("now"));
  await assert.rejects(current, /now/);
});
