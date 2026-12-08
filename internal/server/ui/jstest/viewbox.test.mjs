import test from "node:test";
import assert from "node:assert/strict";
import { buildModel } from "../static/js/model.js";
import { layout, GEOMETRY } from "../static/js/layout.js";
import { MIN_NAME_PX, TITLE_PX, fitView, revealView, scaleOf, viewAtScale, zoomView } from "../static/js/viewbox.js";
import { gangolfRevision } from "./fixtures.mjs";

const FLOOR = MIN_NAME_PX / TITLE_PX;

function gangolf() {
  return layout(buildModel(gangolfRevision()));
}

function canvas(width, height) {
  return { width, height };
}

test("Fit shows the whole Gangolf graph with step names of 11 px or more at 1920x1080", () => {
  const placed = gangolf();
  const rect = canvas(1380, 800);
  const view = fitView(placed, rect, FLOOR);
  assert.ok(view.x <= 0 && view.y === 0);
  assert.ok(view.y + view.h >= placed.height, "the whole height is visible");
  assert.ok(view.x + view.w >= placed.width, "the whole width is visible");
  assert.ok(scaleOf(view, rect) * TITLE_PX >= 11);
});

test("Fit keeps step names at 10 px or more at 1440x900 and fits the loop region", () => {
  const placed = gangolf();
  const rect = canvas(920, 660);
  const view = fitView(placed, rect, FLOOR);
  assert.ok(scaleOf(view, rect) * TITLE_PX >= 10);
  for (const symbol of ["execute_tool", "refresh_context", "assess_again"]) {
    const n = placed.nodes[symbol];
    assert.ok(n.y >= view.y && n.y + n.h <= view.y + view.h && n.x >= view.x && n.x + n.w <= view.x + view.w, symbol);
  }
});

test("Fit never shrinks text below the floor even when the graph is taller", () => {
  const placed = gangolf();
  const rect = canvas(920, 200);
  const view = fitView(placed, rect, FLOOR);
  assert.ok(Math.abs(scaleOf(view, rect) - FLOOR) < 1e-9);
  assert.ok(view.w <= placed.width + 1 || view.x <= 0);
});

test("Fit never enlarges beyond 1:1 and centres a narrow drawing", () => {
  const view = fitView({ width: 300, height: 200 }, canvas(900, 600), FLOOR);
  assert.equal(scaleOf(view, canvas(900, 600)), 1);
  assert.equal(view.x, (300 - 900) / 2);
});

test("the scale readout follows zoom in, zoom out and Fit", () => {
  const placed = gangolf();
  const rect = canvas(920, 660);
  const fit = fitView(placed, rect, FLOOR);
  const zin = zoomView(fit, rect, 1.25);
  const zout = zoomView(fit, rect, 1 / 1.25);
  const base = scaleOf(fit, rect);
  assert.ok(Math.abs(scaleOf(zin, rect) - base * 1.25) < 1e-9);
  assert.ok(Math.abs(scaleOf(zout, rect) - base / 1.25) < 1e-9);
  assert.notEqual(Math.round(scaleOf(zin, rect) * 100), Math.round(base * 100));
});

test("zoom keeps the anchor point where it was and respects the limits", () => {
  const rect = canvas(800, 600);
  const view = { x: 0, y: 0, w: 800, h: 600 };
  const zoomed = zoomView(view, rect, 2, { x: 200, y: 100 });
  assert.equal((200 - zoomed.x) / zoomed.w, 0.25);
  assert.equal(scaleOf(zoomView(view, rect, 100), rect), 4);
  assert.ok(Math.abs(scaleOf(zoomView(view, rect, 0.001), rect) - 0.2) < 1e-9);
});

test("reveal pans the least needed so an off-screen step is wholly visible", () => {
  const rect = canvas(920, 400);
  const view = viewAtScale({ width: 400, height: 2000 }, rect, 1);
  const box = { x: 100, y: 1500, w: 264, h: 56 };
  const next = revealView(view, rect, box, 12);
  assert.equal(next.w, view.w);
  assert.ok(box.y >= next.y && box.y + box.h <= next.y + next.h);
  assert.equal(next.y, box.y + box.h + 12 - next.h);
  const above = revealView(next, rect, { x: 100, y: 10, w: 264, h: 56 }, 12);
  assert.equal(above.y, -2);
});

test("reveal leaves the view alone when the step is already visible", () => {
  const rect = canvas(920, 400);
  const view = { x: 0, y: 0, w: 920, h: 400 };
  assert.deepEqual(revealView(view, rect, { x: 100, y: 100, w: 264, h: 56 }, 12), view);
});

test("reveal zooms out only when the box cannot fit", () => {
  const rect = canvas(200, 100);
  const view = { x: 0, y: 0, w: 200, h: 100 };
  const next = revealView(view, rect, { x: 0, y: 0, w: 264, h: 56 }, 12);
  assert.ok(next.w >= 264 + 24);
  assert.ok(next.x <= -12);
});

test("every Gangolf step is wholly visible after revealing it from the top view", () => {
  const placed = gangolf();
  const rect = canvas(920, 300);
  const top = viewAtScale(placed, rect, 1);
  for (const node of Object.values(placed.nodes)) {
    const v = revealView(top, rect, node, 12);
    assert.ok(node.y >= v.y && node.y + node.h <= v.y + v.h && node.x >= v.x && node.x + node.w <= v.x + v.w, node.symbol);
  }
  assert.equal(GEOMETRY.nodeHeight, 56);
});
