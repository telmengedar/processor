import { h, s } from "./dom.js";
import { ellipsize, transitionLabel } from "./format.js";

const ZOOM_STEP = 1.25;
const MIN_ZOOM = 0.2;
const MAX_ZOOM = 4;
const DRAG_THRESHOLD = 4;

function chipsText(step) {
  const parts = [];
  if (step.prompts.length > 0) parts.push(`prompt: ${step.prompts.map((m) => m.symbol).join(", ")}`);
  if (step.tools.length > 0) parts.push(`tools: ${step.tools.map((m) => m.symbol).join(", ")}`);
  if (step.codes.length > 0) parts.push(`code: ${step.codes.map((m) => m.symbol).join(", ")}`);
  return ellipsize(parts.join("  ·  "), 38);
}

function marker(id, cls) {
  return s("marker", { id, viewBox: "0 0 10 10", refX: "9", refY: "5", markerWidth: "8", markerHeight: "8", orient: "auto-start-reverse" }, s("path", { d: "M0 0 L10 5 L0 10 z", class: cls }));
}

function curve([a, b]) {
  const dy = Math.max(24, Math.abs(b[1] - a[1]) / 2);
  const sign = b[1] >= a[1] ? 1 : -1;
  return `M${a[0]} ${a[1]} C${a[0]} ${a[1] + sign * dy} ${b[0]} ${b[1] - sign * dy} ${b[0]} ${b[1]}`;
}

function polyline(points) {
  return `M${points.map((p) => `${p[0]} ${p[1]}`).join(" L")}`;
}

function edgeElement(edge, transition) {
  const label = transition.when || transition.name ? transitionLabel(transition) : "";
  const classes = ["edge", transition.when ? "when" : "default", edge.back ? "back" : "", edge.cross ? "cross" : ""].filter(Boolean).join(" ");
  const markerId = edge.back ? "arrow-back" : transition.when ? "arrow-when" : "arrow";
  const d = edge.points.length > 2 ? polyline(edge.points) : curve(edge.points);
  const parts = [s("path", { d, "marker-end": `url(#${markerId})` })];
  if (label) {
    const [a, b] = [edge.points[0], edge.points[edge.points.length - 1]];
    const at = edge.labelAt || [(a[0] + b[0]) / 2, (a[1] + b[1]) / 2];
    parts.push(s("text", { x: at[0] + 6, y: at[1] - 6 }, ellipsize(label, 28)));
  }
  return s("g", { class: classes, "aria-hidden": "true" }, ...parts);
}

function nodeElement(step, box, model, onSelect) {
  const classes = ["node", step.symbol === model.entry ? "entry" : "", step.symbol === model.exception ? "exception" : ""].filter(Boolean).join(" ");
  const tag = step.symbol === model.entry ? "ENTRY" : step.symbol === model.exception ? "EXCEPTION" : "";
  const label = `${step.symbol}, ${step.kind || "step"}${tag ? `, ${tag.toLowerCase()}` : ""}`;
  const chips = chipsText(step);
  const g = s(
    "g",
    { class: classes, role: "button", tabindex: "0", "aria-pressed": "false", "aria-label": label, "data-symbol": step.symbol, transform: `translate(${box.x} ${box.y})` },
    s("title", {}, label),
    s("rect", { width: box.w, height: box.h, rx: "8" }),
    s("text", { class: "title", x: 12, y: 24 }, ellipsize(step.symbol, 24)),
    tag ? s("text", { class: "tag", x: box.w - 10, y: 22, "text-anchor": "end" }, tag) : null,
    s("text", { class: "kind", x: 12, y: 44 }, step.kind || "step"),
    chips ? s("text", { class: "chips", x: 12, y: 64 }, chips) : null,
  );
  g.addEventListener("keydown", (event) => {
    if (event.key === "Enter" || event.key === " ") {
      event.preventDefault();
      onSelect(step.symbol);
    }
  });
  return g;
}

function viewport(svg, host, size) {
  let view = { x: 0, y: 0, w: size.width, h: size.height };
  const apply = () => svg.setAttribute("viewBox", `${view.x} ${view.y} ${view.w} ${view.h}`);
  const box = () => host.getBoundingClientRect();
  const scale = () => box().width / view.w;
  const home = () => {
    const rect = box();
    if (rect.width === 0) return;
    view = { x: Math.min(0, (size.width - rect.width) / 2), y: 0, w: rect.width, h: rect.height };
    apply();
  };
  const fit = () => {
    const rect = box();
    if (rect.width === 0) return;
    const k = Math.min(rect.width / size.width, rect.height / size.height);
    const w = rect.width / k;
    view = { x: (size.width - w) / 2, y: 0, w, h: rect.height / k };
    apply();
  };
  const zoom = (factor, anchor) => {
    const rect = box();
    const next = Math.min(MAX_ZOOM, Math.max(MIN_ZOOM, scale() * factor));
    const w = rect.width / next;
    const h2 = rect.height / next;
    const at = anchor || { x: view.x + view.w / 2, y: view.y + view.h / 2 };
    const fx = (at.x - view.x) / view.w;
    const fy = (at.y - view.y) / view.h;
    view = { x: at.x - fx * w, y: at.y - fy * h2, w, h: h2 };
    apply();
  };
  const toUser = (event) => {
    const rect = box();
    const k = scale();
    return { x: view.x + (event.clientX - rect.left) / k, y: view.y + (event.clientY - rect.top) / k };
  };

  host.addEventListener(
    "wheel",
    (event) => {
      event.preventDefault();
      if (event.ctrlKey || event.metaKey) {
        zoom(event.deltaY < 0 ? ZOOM_STEP : 1 / ZOOM_STEP, toUser(event));
        return;
      }
      const k = scale();
      view = { ...view, x: view.x + (event.shiftKey ? event.deltaY : event.deltaX) / k, y: view.y + (event.shiftKey ? 0 : event.deltaY) / k };
      apply();
    },
    { passive: false },
  );

  let drag = null;
  host.addEventListener("pointerdown", (event) => {
    if (event.button !== 0) return;
    drag = { cx: event.clientX, cy: event.clientY, view: { ...view }, moved: false, scale: scale() };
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
    view = { ...drag.view, x: drag.view.x - dx / drag.scale, y: drag.view.y - dy / drag.scale };
    apply();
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

  new ResizeObserver(() => {
    if (!host.dataset.homed && box().width > 0) {
      host.dataset.homed = "1";
      home();
    }
  }).observe(host);
  return { fit, home, zoomIn: () => zoom(ZOOM_STEP), zoomOut: () => zoom(1 / ZOOM_STEP) };
}

/** Draws the laid-out step graph as SVG with zoom, pan and selection; returns the element and a setSelected function. */
export function renderGraph(model, placed, { onSelect }) {
  const svg = s("svg", { role: "group", "aria-label": "Process graph", preserveAspectRatio: "xMidYMin meet" });
  svg.append(
    s("defs", {}, marker("arrow", "marker-fill"), marker("arrow-when", "marker-fill when"), marker("arrow-back", "marker-fill back")),
  );
  for (const lane of placed.lanes) {
    if (!lane.label) continue;
    svg.append(
      s("rect", { class: "lane-band", x: 8, y: lane.y, width: placed.width - 16, height: lane.height + 24, rx: "8" }),
      s("text", { class: "lane-label", x: 20, y: lane.y + 18 }, lane.label),
    );
  }
  const transitions = new Map(model.transitions.map((t) => [t.index, t]));
  const edgeLayer = s("g", {});
  for (const edge of placed.edges) edgeLayer.append(edgeElement(edge, transitions.get(edge.index)));
  svg.append(edgeLayer);

  const nodes = new Map();
  for (const step of model.steps) {
    const element = nodeElement(step, placed.nodes[step.symbol], model, onSelect);
    element.addEventListener("click", () => onSelect(step.symbol));
    nodes.set(step.symbol, element);
    svg.append(element);
  }

  const host = h("div", { class: "graph-view" }, svg);
  const view = viewport(svg, host, { width: placed.width, height: placed.height });
  const tools = h(
    "div",
    { class: "graph-tools" },
    h("button", { type: "button", onclick: view.zoomIn, "aria-label": "Zoom in" }, "+"),
    h("button", { type: "button", onclick: view.zoomOut, "aria-label": "Zoom out" }, "−"),
    h("button", { type: "button", onclick: view.home }, "100%"),
    h("button", { type: "button", onclick: view.fit }, "Fit"),
    h("span", { class: "muted" }, "Wheel scrolls, Ctrl+wheel zooms, drag pans; Tab and Enter select a step"),
  );
  const element = h("div", { class: "graph-wrap" }, tools, host);

  return {
    element,
    setSelected(symbol) {
      for (const [key, node] of nodes) {
        node.classList.toggle("selected", key === symbol);
        node.setAttribute("aria-pressed", key === symbol ? "true" : "false");
      }
    },
  };
}
