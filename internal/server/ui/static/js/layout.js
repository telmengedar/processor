/** Default geometry of the automatic layout, in SVG user units. */
export const GEOMETRY = {
  nodeWidth: 264,
  nodeHeight: 56,
  gapX: 48,
  gapY: 30,
  laneGap: 44,
  channel: 28,
  margin: 16,
  labelRoom: 120,
};

const LANES = [
  { id: "main", label: "", root: (entry) => entry },
  { id: "exception", label: "Exception handler", root: (entry, exception) => exception },
  { id: "unreachable", label: "Not reachable from the entry", root: () => "" },
];

function discover(symbols, roots, outgoing, laneOf) {
  const state = new Map();
  const discovery = [];
  const post = [];
  const back = new Set();
  const visit = (symbol) => {
    state.set(symbol, 1);
    discovery.push(symbol);
    for (const transition of outgoing.get(symbol) || []) {
      if (laneOf.get(transition.to) !== laneOf.get(symbol)) continue;
      const seen = state.get(transition.to);
      if (seen === 1) back.add(transition.index);
      else if (seen === undefined) visit(transition.to);
    }
    state.set(symbol, 2);
    post.push(symbol);
  };
  for (const root of roots) if (!state.has(root) && symbols.has(root)) visit(root);
  return { discovery, post, back };
}

function assignLanes(steps, transitions, entry, exception) {
  const symbols = steps.map((step) => step.symbol);
  const outgoing = new Map(symbols.map((symbol) => [symbol, []]));
  for (const transition of transitions) {
    if (outgoing.has(transition.from) && outgoing.has(transition.to)) outgoing.get(transition.from).push(transition);
  }
  const laneOf = new Map();
  const walk = (root, lane) => {
    const stack = [root];
    while (stack.length > 0) {
      const symbol = stack.pop();
      if (laneOf.has(symbol) || !outgoing.has(symbol)) continue;
      laneOf.set(symbol, lane);
      for (const transition of [...outgoing.get(symbol)].reverse()) stack.push(transition.to);
    }
  };
  walk(entry, "main");
  walk(exception, "exception");
  for (const symbol of symbols) walk(symbol, "unreachable");
  return { symbols, outgoing, laneOf };
}

function layoutLane(members, first, outgoing, laneOf, backAll) {
  const set = new Set(members);
  const hasIncoming = new Set();
  for (const symbol of members) {
    for (const transition of outgoing.get(symbol)) {
      if (laneOf.get(transition.to) === laneOf.get(symbol)) hasIncoming.add(transition.to);
    }
  }
  const roots = members.filter((symbol) => !hasIncoming.has(symbol));
  const { discovery, post, back } = discover(set, [first, ...roots, ...members], outgoing, laneOf);
  for (const index of back) backAll.add(index);

  const forward = new Map(members.map((symbol) => [symbol, []]));
  const incoming = new Map(members.map((symbol) => [symbol, []]));
  for (const symbol of members) {
    for (const transition of outgoing.get(symbol)) {
      if (laneOf.get(transition.to) !== laneOf.get(symbol) || back.has(transition.index) || transition.from === transition.to) continue;
      forward.get(symbol).push(transition.to);
      incoming.get(transition.to).push(symbol);
    }
  }

  const rank = new Map(members.map((symbol) => [symbol, 0]));
  for (const symbol of [...post].reverse()) {
    for (const next of forward.get(symbol)) rank.set(next, Math.max(rank.get(next), rank.get(symbol) + 1));
  }

  const depth = Math.max(0, ...rank.values());
  const rows = Array.from({ length: depth + 1 }, () => []);
  for (const symbol of discovery) rows[rank.get(symbol)].push(symbol);

  const order = new Map();
  const place = () => rows.forEach((row) => row.forEach((symbol, i) => order.set(symbol, i)));
  const sweep = (row, neighbours) => {
    const centre = (symbol) => {
      const adjacent = neighbours.get(symbol).filter((other) => order.has(other));
      if (adjacent.length === 0) return order.get(symbol);
      return adjacent.reduce((sum, other) => sum + order.get(other), 0) / adjacent.length;
    };
    const keyed = row.map((symbol, i) => ({ symbol, centre: centre(symbol), i }));
    keyed.sort((a, b) => a.centre - b.centre || a.i - b.i);
    keyed.forEach((item, i) => {
      row[i] = item.symbol;
    });
    row.forEach((symbol, i) => order.set(symbol, i));
  };
  place();
  for (let pass = 0; pass < 2; pass += 1) {
    for (let r = 1; r < rows.length; r += 1) sweep(rows[r], incoming);
    for (let r = rows.length - 2; r >= 0; r -= 1) sweep(rows[r], forward);
  }
  return { rows, rank };
}

/**
 * Lays out the steps deterministically: ranks by longest path, back edges as returns, separate lanes for the exception handler and unreachable steps.
 * @param graph The steps and transitions to place.
 * @param graph.steps The step entries of the model.
 * @param graph.transitions The transitions between steps.
 * @param graph.entry The symbol of the entry step.
 * @param graph.exception The symbol of the exception handler, empty when none.
 * @param geometry The box sizes and gaps to lay out with.
 */
export function layout({ steps, transitions, entry, exception }, geometry = GEOMETRY) {
  const { symbols, outgoing, laneOf } = assignLanes(steps, transitions, entry, exception);
  const g = geometry;
  const backAll = new Set();
  const nodes = {};
  const lanes = [];
  let top = g.margin;
  let widest = 0;

  for (const lane of LANES) {
    const members = symbols.filter((symbol) => laneOf.get(symbol) === lane.id);
    if (members.length === 0) continue;
    const { rows, rank } = layoutLane(members, lane.root(entry, exception), outgoing, laneOf, backAll);
    const labelHeight = lane.label ? 26 : 0;
    const laneTop = top + labelHeight;
    const rowWidth = Math.max(...rows.map((row) => row.length));
    for (const symbol of members) {
      const row = rows[rank.get(symbol)];
      const slot = row.indexOf(symbol);
      const offset = ((rowWidth - row.length) * (g.nodeWidth + g.gapX)) / 2;
      nodes[symbol] = {
        symbol,
        lane: lane.id,
        rank: rank.get(symbol),
        x: g.margin + offset + slot * (g.nodeWidth + g.gapX),
        y: laneTop + rank.get(symbol) * (g.nodeHeight + g.gapY),
        w: g.nodeWidth,
        h: g.nodeHeight,
      };
    }
    const laneHeight = rows.length * g.nodeHeight + (rows.length - 1) * g.gapY;
    lanes.push({ id: lane.id, label: lane.label, y: top, height: labelHeight + laneHeight });
    top = laneTop + laneHeight + g.laneGap;
    widest = Math.max(widest, g.margin + rowWidth * (g.nodeWidth + g.gapX) - g.gapX);
  }

  const longEdges = transitions.filter((t) => isLong(t, nodes, backAll));
  const sides = new Map();
  for (const t of transitions) if (backAll.has(t.index) && t.from !== t.to && nodes[t.from] && nodes[t.to]) sides.set(t.index, backSide(t, nodes));
  const lefts = [...sides.values()].filter((side) => side === "left").length;
  const pad = (longEdges.length + lefts) * g.channel + (lefts > 0 ? g.labelRoom : 0);
  for (const node of Object.values(nodes)) node.x += pad;
  const edges = routeEdges(transitions, nodes, { back: backAll, sides }, g, widest + pad, pad);
  const rights = edges.filter((edge) => edge.back && !edge.self && edge.side !== "left");
  const channels = rights.length;
  const labelled = rights.some((edge) => edge.side === "right");
  const width = widest + pad + g.margin + (channels > 0 ? (channels + 1) * g.channel : g.channel) + (labelled ? g.labelRoom : 0);
  const height = Math.max(g.margin * 2, top - g.laneGap + g.margin);
  return { nodes, edges, lanes, width, height };
}

function isLong(t, nodes, back) {
  const a = nodes[t.from];
  const b = nodes[t.to];
  return Boolean(a && b) && !back.has(t.index) && t.from !== t.to && a.lane === b.lane && b.rank - a.rank > 1;
}

function backSide(t, nodes) {
  const a = nodes[t.from];
  const b = nodes[t.to];
  const row = (node) => Object.values(nodes).filter((other) => other !== node && other.lane === node.lane && other.rank === node.rank);
  const blocked = (sign) => [a, b].some((node) => row(node).some((other) => sign * (other.x - node.x) > 0));
  if (!blocked(1)) return "right";
  if (!blocked(-1)) return "left";
  return "";
}

function sideRoute(a, b, side, channelX) {
  const am = a.y + a.h / 2;
  const bm = b.y + b.h / 2;
  const [ax, bx] = side === "right" ? [a.x + a.w, b.x + b.w] : [a.x, b.x];
  return { points: [[ax, am], [channelX, am], [channelX, bm], [bx, bm]], labelAt: [channelX, am], side };
}

function routeEdges(transitions, nodes, { back, sides }, g, widest, pad) {
  const valid = transitions.filter((t) => nodes[t.from] && nodes[t.to]);
  const plain = valid.filter((t) => !back.has(t.index) && t.from !== t.to && !isLong(t, nodes, back));
  const outPorts = portIndex(plain, "from", nodes);
  const inPorts = portIndex(plain, "to", nodes);
  let channel = 0;
  let detour = 0;
  let left = 0;
  return valid.map((t) => {
    const a = nodes[t.from];
    const b = nodes[t.to];
    const self = t.from === t.to;
    const isBack = back.has(t.index) || self;
    const base = { index: t.index, from: t.from, to: t.to, back: isBack, self, cross: a.lane !== b.lane, long: isLong(t, nodes, back) };
    if (self) {
      const right = a.x + a.w;
      const mid = a.y + a.h / 2;
      return { ...base, points: [[right, mid - 10], [right + 24, mid - 10], [right + 24, mid + 10], [right, mid + 10]] };
    }
    if (isBack && sides.get(t.index) === "left") {
      left += 1;
      return { ...base, ...sideRoute(a, b, "left", g.margin + (left - 1) * g.channel + g.channel / 2) };
    }
    if (isBack && sides.get(t.index) === "right") {
      channel += 1;
      return { ...base, ...sideRoute(a, b, "right", Math.max(widest + channel * g.channel, a.x + a.w + g.channel, b.x + b.w + g.channel)) };
    }
    if (isBack) {
      channel += 1;
      const lane = widest + channel * g.channel;
      const channelX = Math.max(lane, a.x + a.w + g.channel, b.x + b.w + g.channel);
      return { ...base, ...detourRoute(a, b, channelX, 0.85, g) };
    }
    if (base.long) {
      detour += 1;
      const channelX = g.margin + pad - detour * g.channel + g.channel / 2;
      return { ...base, ...detourRoute(a, b, channelX, 0.15, g) };
    }
    const fromX = a.x + portX(a.w, outPorts.get(t.index));
    const toX = b.x + portX(b.w, inPorts.get(t.index));
    return { ...base, points: [[fromX, a.y + a.h], [toX, b.y]] };
  });
}

function detourRoute(a, b, channelX, fraction, g) {
  const ax = a.x + a.w * fraction;
  const bx = b.x + b.w * fraction;
  const below = a.y + a.h + g.gapY / 2;
  const above = b.y - g.gapY / 2;
  return {
    points: [[ax, a.y + a.h], [ax, below], [channelX, below], [channelX, above], [bx, above], [bx, b.y]],
    labelAt: [channelX, (below + above) / 2],
  };
}

function portIndex(list, side, nodes) {
  const groups = new Map();
  const other = side === "from" ? "to" : "from";
  for (const t of list) {
    if (!groups.has(t[side])) groups.set(t[side], []);
    groups.get(t[side]).push(t);
  }
  const ports = new Map();
  for (const group of groups.values()) {
    group.sort((x, y) => nodes[x[other]].x - nodes[y[other]].x || x.index - y.index);
    group.forEach((t, i) => ports.set(t.index, { i, n: group.length }));
  }
  return ports;
}

function portX(width, port) {
  return (width * (port.i + 1)) / (port.n + 1);
}
