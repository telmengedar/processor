import { h, s } from "./dom.js";
import { ellipsize, transitionLabel } from "./format.js";
import { endText, visitText } from "./overlay.js";
import { MIN_NAME_PX, TITLE_PX, fitView, revealView, scaleOf, viewAtScale, zoomView } from "./viewbox.js";

const ZOOM_STEP = 1.25;
const DRAG_THRESHOLD = 4;
const REVEAL_PAD = 14;
const FLOOR = MIN_NAME_PX / TITLE_PX;

function plural(count, word) {
  return `${count} ${word}${count === 1 ? "" : "s"}`;
}

function memberCounts(step) {
  const parts = [];
  if (step.prompts.length > 0) parts.push(plural(step.prompts.length, "prompt"));
  if (step.tools.length > 0) parts.push(plural(step.tools.length, "tool"));
  if (step.codes.length > 0) parts.push(`${step.codes.length} code`);
  return parts.join(", ");
}

function memberNames(step) {
  const lines = [];
  if (step.prompts.length > 0) lines.push(`prompt: ${step.prompts.map((m) => m.symbol).join(", ")}`);
  if (step.tools.length > 0) lines.push(`tools: ${step.tools.map((m) => m.symbol).join(", ")}`);
  if (step.codes.length > 0) lines.push(`code: ${step.codes.map((m) => m.symbol).join(", ")}`);
  return lines;
}

function marker(id, cls) {
  return s("marker", { id, viewBox: "0 0 10 10", refX: "9", refY: "5", markerUnits: "userSpaceOnUse", markerWidth: "13", markerHeight: "13", orient: "auto-start-reverse" }, s("path", { d: "M0 0 L10 5 L0 10 z", class: cls }));
}

function curve([a, b]) {
  const dy = Math.abs(b[1] - a[1]) / 2;
  const sign = b[1] >= a[1] ? 1 : -1;
  return `M${a[0]} ${a[1]} C${a[0]} ${a[1] + sign * dy} ${b[0]} ${b[1] - sign * dy} ${b[0]} ${b[1]}`;
}

function polyline(points) {
  return `M${points.map((p) => `${p[0]} ${p[1]}`).join(" L")}`;
}

function labelSpot(edge) {
  const [a, b] = [edge.points[0], edge.points[edge.points.length - 1]];
  if (edge.side) return { x: edge.labelAt[0] + 8, y: edge.labelAt[1] - 24, anchor: "start" };
  if (edge.labelAt) return { x: edge.labelAt[0] + 6, y: edge.labelAt[1] + 4, anchor: "start" };
  if (edge.self) return { x: edge.points[1][0] + 8, y: (a[1] + b[1]) / 2 + 5, anchor: "start" };
  const [mx, my, dx, dy] = [(a[0] + b[0]) / 2, (a[1] + b[1]) / 2, b[0] - a[0], Math.max(1, Math.abs(b[1] - a[1]))];
  const reach = 8 + (14.4 * Math.abs(dx)) / dy;
  return dx >= 0 ? { x: mx + reach, y: my + 5, anchor: "start" } : { x: mx - reach, y: my + 5, anchor: "end" };
}

function edgeElement(edge, transition) {
  const text = transition.when || transition.name ? ellipsize(transitionLabel(transition), 28) : "";
  const classes = ["edge", transition.when ? "when" : "default", edge.back ? "back" : "", edge.cross ? "cross" : ""].filter(Boolean).join(" ");
  const markerId = edge.back ? "arrow-back" : transition.when ? "arrow-when" : "arrow";
  const d = edge.points.length > 2 ? polyline(edge.points) : curve(edge.points);
  const spot = labelSpot(edge);
  const path = s("path", { d, "marker-end": `url(#${markerId})` });
  const label = s("text", { class: "edge-label", x: spot.x, y: spot.y, "text-anchor": spot.anchor }, text);
  const loop = edge.back ? s("text", { class: "loop-tag", x: spot.x, y: spot.y + (text ? 19 : 16), "text-anchor": spot.anchor }) : null;
  return { path, markerId, text, label, loop, element: s("g", { class: classes, "aria-hidden": "true", "data-index": String(transition.index) }, path, label, loop) };
}

function nodeElement(step, box, model, onSelect, marks) {
  const classes = ["node", step.symbol === model.entry ? "entry" : "", step.symbol === model.exception ? "exception" : ""].filter(Boolean).join(" ");
  const tag = step.symbol === model.entry ? "ENTRY" : step.symbol === model.exception ? "EXCEPTION" : "";
  const label = `${step.symbol}, ${step.kind || "step"}${tag ? `, ${tag.toLowerCase()}` : ""}`;
  const counts = memberCounts(step);
  const detail = [step.kind || "step", counts].filter(Boolean).join(" · ");
  const full = [label, ...memberNames(step)].join("\n");
  const g = s(
    "g",
    { class: classes, role: "button", tabindex: "0", "aria-pressed": "false", "aria-label": label, "data-label": label, "data-symbol": step.symbol, transform: `translate(${box.x} ${box.y})` },
    s("title", {}, full),
    s("rect", { width: box.w, height: box.h, rx: "8" }),
    s("text", { class: "title", x: 12, y: 23 }, ellipsize(step.symbol, tag === "EXCEPTION" ? 13 : 17)),
    tag ? s("text", { class: "tag", x: box.w - 10, y: 21, "text-anchor": "end" }, tag) : null,
    s("text", { class: "kind", x: 12, y: 45 }, ellipsize(detail, 27)),
    s("g", { class: "visits", transform: `translate(${box.w - 48} ${box.h - 27})` }, s("rect", { width: 42, height: 22, rx: "11" }), marks.counter),
    s("g", { class: "finds", transform: `translate(8 ${box.h - 27})` }, s("rect", { width: 92, height: 22, rx: "11" }), marks.finds),
    marks.edited,
    marks.end,
  );
  g.addEventListener("keydown", (event) => {
    if (event.key === "Enter" || event.key === " ") {
      event.preventDefault();
      onSelect(step.symbol);
    }
  });
  return g;
}

function viewport(svg, host, size, onScale) {
  let view = { x: 0, y: 0, w: size.width, h: size.height };
  let homed = false;
  let pending = null;
  const box = () => host.getBoundingClientRect();
  const apply = () => {
    svg.setAttribute("viewBox", `${view.x} ${view.y} ${view.w} ${view.h}`);
    onScale(scaleOf(view, box()));
  };
  const set = (next) => {
    view = next;
    apply();
  };
  const ready = () => box().width > 0;

  host.addEventListener(
    "wheel",
    (event) => {
      event.preventDefault();
      const rect = box();
      const k = scaleOf(view, rect);
      if (event.ctrlKey || event.metaKey) {
        const at = { x: view.x + (event.clientX - rect.left) / k, y: view.y + (event.clientY - rect.top) / k };
        set(zoomView(view, rect, event.deltaY < 0 ? ZOOM_STEP : 1 / ZOOM_STEP, at));
        return;
      }
      set({ ...view, x: view.x + (event.shiftKey ? event.deltaY : event.deltaX) / k, y: view.y + (event.shiftKey ? 0 : event.deltaY) / k });
    },
    { passive: false },
  );

  let drag = null;
  host.addEventListener("pointerdown", (event) => {
    if (event.button !== 0) return;
    drag = { cx: event.clientX, cy: event.clientY, view: { ...view }, moved: false, scale: scaleOf(view, box()) };
  });
  host.addEventListener("pointermove", (event) => {
    if (!drag) return;
    const dx = event.clientX - drag.cx;
    const dy = event.clientY - drag.cy;
    if (!drag.moved && Math.hypot(dx, dy) < DRAG_THRESHOLD) return;
    if (!drag.moved) {
      drag.moved = true;
      host.classList.add("panning");
      host.setPointerCapture(event.pointerId);
    }
    set({ ...drag.view, x: drag.view.x - dx / drag.scale, y: drag.view.y - dy / drag.scale });
  });
  const end = () => {
    if (drag && drag.moved) host.dataset.justPanned = "1";
    drag = null;
    host.classList.remove("panning");
  };
  host.addEventListener("pointerup", end);
  host.addEventListener("pointercancel", end);
  host.addEventListener(
    "click",
    (event) => {
      if (host.dataset.justPanned) {
        delete host.dataset.justPanned;
        event.stopPropagation();
      }
    },
    true,
  );

  const fit = () => {
    if (ready()) set(fitView(size, box(), FLOOR));
  };
  const actual = () => {
    if (ready()) set(viewAtScale(size, box(), 1));
  };
  const reveal = (target) => {
    if (!homed) {
      pending = target;
      return;
    }
    set(revealView(view, box(), target, REVEAL_PAD));
  };

  new ResizeObserver(() => {
    if (!ready()) return;
    if (!homed) {
      homed = true;
      fit();
      if (pending) reveal(pending);
      pending = null;
      return;
    }
    set({ ...view, w: box().width / scaleOf(view, box()), h: box().height / scaleOf(view, box()) });
  }).observe(host);

  return { fit, actual, reveal, zoomIn: () => ready() && set(zoomView(view, box(), ZOOM_STEP)), zoomOut: () => ready() && set(zoomView(view, box(), 1 / ZOOM_STEP)) };
}

/**
 * Draws the laid-out step graph as SVG with zoom, pan, selection and keyboard focus; returns the element and the controls the view drives.
 * @param model The step graph model.
 * @param placed The layout result for the model.
 * @param handlers The callbacks the graph raises.
 * @param handlers.onSelect Called with a step symbol when the user selects a step.
 * @param handlers.aside Elements to place in the tool row after the zoom controls.
 * @param handlers.compact Fits the canvas to the drawing and leaves out the usage hint, for a graph that shares the window with other panes.
 */
export function renderGraph(model, placed, { onSelect, compact = false, aside = [] }) {
  const svg = s("svg", { role: "group", "aria-label": "Process graph", preserveAspectRatio: "xMidYMin meet" });
  svg.append(s("defs", {}, marker("arrow", "marker-fill"), marker("arrow-when", "marker-fill when"), marker("arrow-back", "marker-fill back"), marker("arrow-run", "marker-fill run")));
  for (const lane of placed.lanes) {
    if (!lane.label) continue;
    svg.append(
      s("rect", { class: "lane-band", x: 8, y: lane.y, width: placed.width - 16, height: lane.height + 20, rx: "8" }),
      s("text", { class: "lane-label", x: 20, y: lane.y + 17 }, lane.label),
    );
  }
  const transitions = new Map(model.transitions.map((t) => [t.index, t]));
  const edgeLayer = s("g", {});
  const edges = new Map();
  for (const edge of placed.edges) {
    const drawn = edgeElement(edge, transitions.get(edge.index));
    edges.set(edge.index, drawn);
    edgeLayer.append(drawn.element);
  }
  svg.append(edgeLayer);

  const nodes = new Map();
  const host = h("div", { class: "graph-view" }, svg);
  const readout = h("span", { class: "zoom-readout", "aria-live": "off" }, "100%");
  const view = viewport(svg, host, { width: placed.width, height: placed.height }, (k) => {
    readout.textContent = `${Math.round(k * 100)}%`;
  });
  const reveal = (symbol) => {
    if (placed.nodes[symbol]) view.reveal(placed.nodes[symbol]);
  };

  const counters = new Map();
  const spoken = new Map();
  const found = new Map();
  const touched = new Set();
  const spokenOf = (symbol, node) => [node.dataset.label, ...(spoken.get(symbol) || []), touched.has(symbol) ? "edited" : "", found.get(symbol)].filter(Boolean).join(", ");
  for (const step of model.steps) {
    const marks = { edited: s("text", { class: "edited-tag", x: placed.nodes[step.symbol].w - 10, y: 45, "text-anchor": "end" }), finds: s("text", { class: "find-count", x: 46, y: 16, "text-anchor": "middle" }), counter: s("text", { class: "visit-count", x: 21, y: 16, "text-anchor": "middle" }), end: s("text", { class: "end-tag", x: placed.nodes[step.symbol].w - 10, y: step.symbol === model.entry || step.symbol === model.exception ? 42 : 21, "text-anchor": "end" }) };
    counters.set(step.symbol, marks);
    const element = nodeElement(step, placed.nodes[step.symbol], model, onSelect, marks);
    element.addEventListener("click", () => onSelect(step.symbol));
    element.addEventListener("focus", () => reveal(step.symbol));
    nodes.set(step.symbol, element);
    svg.append(element);
  }

  const tools = h(
    "div",
    { class: "graph-tools" },
    h("button", { type: "button", onclick: view.zoomIn, "aria-label": "Zoom in" }, "+"),
    h("button", { type: "button", onclick: view.zoomOut, "aria-label": "Zoom out" }, "−"),
    h("button", { type: "button", onclick: view.actual, title: "Show at 100%" }, "100%"),
    h("button", { type: "button", onclick: view.fit }, "Fit"),
    h("span", { class: "muted" }, "Scale ", readout),
    ...aside,
    compact ? null : h("span", { class: "muted hint" }, "Wheel scrolls, Ctrl+wheel zooms, drag pans; Tab, Enter and Esc select and clear"),
  );
  if (compact && host.style) host.style.setProperty("--drawing-height", `${placed.height}px`);
  const element = h("div", { class: compact ? "graph-wrap compact" : "graph-wrap" }, tools, host);

  return {
    element,
    setSelected(symbol, users = []) {
      const using = new Set(users);
      for (const [key, node] of nodes) {
        node.classList.toggle("selected", key === symbol);
        node.classList.toggle("uses", using.has(key));
        node.setAttribute("aria-pressed", key === symbol ? "true" : "false");
      }
    },
    setOverlay(overlay) {
      svg.classList.toggle("overlaid", Boolean(overlay));
      for (const [symbol, node] of nodes) {
        const ordinals = overlay ? overlay.visits.get(symbol) || [] : [];
        const ended = Boolean(overlay && overlay.end && overlay.end.symbol === symbol);
        const failed = Boolean(overlay && overlay.failed.has(symbol));
        node.classList.toggle("visited", ordinals.length > 0);
        node.classList.toggle("ended", ended);
        node.classList.toggle("failed", failed);
        const marks = counters.get(symbol);
        marks.counter.textContent = ordinals.length > 0 ? `×${ordinals.length}` : "";
        marks.end.textContent = failed ? "FAILED" : ended ? (overlay.end.status === "completed" ? "ENDED" : "ENDED ?") : "";
        const extras = overlay ? [visitText(ordinals), ended ? endText(overlay.end) : "", failed ? "failing step" : ""].filter(Boolean) : [];
        spoken.set(symbol, extras);
        node.setAttribute("aria-label", spokenOf(symbol, node));
        node.setAttribute("data-visits", String(ordinals.length));
      }
      for (const [index, drawn] of edges) {
        const times = overlay ? overlay.taken.get(index) || [] : [];
        drawn.element.classList.toggle("taken", times.length > 0);
        drawn.element.classList.toggle("current", false);
        drawn.path.setAttribute("marker-end", `url(#${times.length > 0 ? "arrow-run" : drawn.markerId})`);
        drawn.label.textContent = drawn.loop ? drawn.text : [drawn.text, times.length > 1 ? `×${times.length}` : ""].filter(Boolean).join(" ");
        if (drawn.loop) drawn.loop.textContent = times.length > 0 ? `↩ loop ×${times.length}` : "";
      }
    },
    setFindings(counts) {
      for (const [symbol, node] of nodes) {
        const count = counts.get(symbol) || { lint: 0, warnings: 0, text: "" };
        const marks = counters.get(symbol);
        node.classList.toggle("flagged", count.lint + count.warnings > 0);
        node.classList.toggle("flag-lint", count.lint > 0);
        marks.finds.textContent = [count.lint > 0 ? `✕ ${count.lint}` : "", count.warnings > 0 ? `▲ ${count.warnings}` : ""].filter(Boolean).join("  ");
        found.set(symbol, count.text);
        node.setAttribute("aria-label", spokenOf(symbol, node));
      }
    },
    setEdited(symbols) {
      for (const [symbol, node] of nodes) {
        const on = symbols.has(symbol);
        if (on) touched.add(symbol);
        else touched.delete(symbol);
        node.classList.toggle("edited", on);
        counters.get(symbol).edited.textContent = on ? "✎ edited" : "";
        node.setAttribute("aria-label", spokenOf(symbol, node));
      }
    },
    setCurrentEdge(index) {
      for (const [key, drawn] of edges) drawn.element.classList.toggle("current", key === index);
    },
    reveal,
    focusStep(symbol) {
      const node = nodes.get(symbol);
      if (!node) return false;
      node.focus({ preventScroll: true });
      reveal(symbol);
      return true;
    },
  };
}
