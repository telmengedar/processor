import { describe } from "./api.js";
import { shortHash } from "./format.js";
import { ordinalWord } from "./runmodel.js";

function contextOf(edge) {
  try {
    const parsed = JSON.parse(edge.context);
    return parsed !== null && typeof parsed === "object" && !Array.isArray(parsed) ? parsed : null;
  } catch {
    return null;
  }
}

function sameContext(transition, context) {
  return (transition.name || "") === (context.name || "") && Boolean(transition.default) === Boolean(context.default) && JSON.stringify(transition.when || null) === JSON.stringify(context.when || null);
}

/**
 * Finds the transition a recorded edge took: the transitions between its two steps, narrowed by the name, predicate and default flag the edge recorded. A single transition between the steps is taken even when its context is unreadable; several that cannot be told apart resolve to none.
 * @param model The step graph model.
 * @param from The symbol of the source step.
 * @param to The symbol of the target step.
 * @param edge The recorded edge of the trace row.
 */
function transitionOf(model, from, to, edge) {
  const between = model.transitions.filter((t) => t.from === from && t.to === to);
  if (between.length <= 1) return between[0] || null;
  const context = contextOf(edge);
  const exact = context ? between.filter((t) => sameContext(t, context)) : [];
  return exact.length === 1 ? exact[0] : null;
}

/**
 * Decides whether a run may be laid over the graph of a revision, and says why not in words when it may not. The run is overlaid only on the exact revision it recorded, by hash.
 * @param input The facts to judge.
 * @param input.revision The revision read of the run's process, or null when it could not be read.
 * @param input.failure The failure of reading the revision, or null.
 * @param input.record The run record.
 */
export function overlayVerdict({ revision, failure, record }) {
  const recorded = record.process.hash || "";
  if (failure) {
    const detail = describe(failure, "process").message;
    return { ok: false, code: failure.kind === "not_found" ? "gone" : "unreadable", message: failure.kind === "not_found" ? "The process revision this run used no longer exists, so the run cannot be shown on a graph." : `The process revision could not be read (${detail}), so the run cannot be shown on a graph.` };
  }
  if (!revision) return { ok: false, code: "unreadable", message: "The process revision could not be read, so the run cannot be shown on a graph." };
  if (String(revision.process.id) !== String(record.process.id)) return { ok: false, code: "other-process", message: `This run belongs to process ${record.process.id}, not to process ${revision.process.id}, so it cannot be shown on this graph.` };
  if (revision.integrity.status !== "loadable" || !revision.blueprint) {
    const reason = [revision.integrity.code, revision.integrity.message].filter(Boolean).join(": ");
    return { ok: false, code: "not-loadable", message: `The process revision cannot be loaded${reason ? ` (${reason})` : ""}, so the run cannot be shown on a graph.` };
  }
  if (!recorded) return { ok: false, code: "no-hash", message: "The run recorded no process hash, so it cannot be matched to a revision and is not shown on a graph." };
  if (recorded !== revision.process.hash) {
    const [was, now] = shortHash(recorded) === shortHash(revision.process.hash) ? [recorded, revision.process.hash] : [shortHash(recorded), shortHash(revision.process.hash)];
    return { ok: false, code: "hash-mismatch", message: `The process has changed since this run: the run recorded revision hash ${was}, but this process now has ${now}. Laying the run over the current graph would mark steps and edges it never took, so it is shown without a graph.` };
  }
  return { ok: true, code: "", message: "" };
}

/**
 * Maps a run's trace onto the step graph of the revision it ran: step ids to symbols through the provenance, then per step its visits and per transition the times it was taken. Refuses, with a reason, when a trace row names a step the revision does not contain.
 * @param model The step graph model of the verified revision.
 * @param record The run record with its normalised trace.
 */
export function buildOverlay(model, record) {
  const symbolOf = new Map(model.steps.filter((step) => step.provenance).map((step) => [step.provenance.node, step.symbol]));
  const visits = new Map();
  const taken = new Map();
  const rowSymbol = new Map();
  const rowTransition = new Map();
  const failed = new Set();
  let unplaced = 0;
  for (const row of record.trace) {
    const symbol = symbolOf.get(row.stepId);
    if (!symbol) return { ok: false, message: `The trace names step ${row.stepId} (${row.key}), which this revision does not contain, so the run is not shown on a graph.` };
    rowSymbol.set(String(row.ordinal), symbol);
    const mine = visits.get(symbol) || [];
    mine.push(row.ordinal);
    visits.set(symbol, mine);
    if (row.error) failed.add(symbol);
    if (!row.edge) continue;
    const to = symbolOf.get(row.edge.targetId);
    const transition = to ? transitionOf(model, symbol, to, row.edge) : null;
    if (!transition) {
      unplaced += 1;
      continue;
    }
    rowTransition.set(String(row.ordinal), transition.index);
    const times = taken.get(transition.index) || [];
    times.push(row.ordinal);
    taken.set(transition.index, times);
  }
  const last = record.trace[record.trace.length - 1];
  const end = last ? { symbol: rowSymbol.get(String(last.ordinal)), ordinal: last.ordinal, status: record.status || "unknown" } : null;
  return { ok: true, message: "", visits, taken, rowSymbol, rowTransition, failed, end, unplaced, runId: record.runId };
}

/**
 * Words how many times a step was visited, with the ordinals.
 * @param ordinals The trace ordinals of the step's visits.
 */
export function visitText(ordinals) {
  if (ordinals.length === 0) return "not visited by this run";
  return `visited ${ordinals.length === 1 ? "once" : `${ordinals.length} times`}`;
}

/**
 * Words the end of a run for the graph: where it ended, failed or stopped with an unknown status.
 * @param end The end of the overlay, or null.
 */
export function endText(end) {
  if (!end) return "";
  if (end.status === "failed") return "failed here";
  if (end.status === "completed") return "ended here";
  return "ended here (status unknown)";
}

/**
 * Picks the visit a click on a step selects: the first visit when none of its visits is selected, otherwise the next one, wrapping around. A step the run never visited selects nothing.
 * @param ordinals The trace ordinals of the step's visits.
 * @param current The selected trace ordinal as text, empty for none.
 */
export function nextVisit(ordinals, current) {
  if (ordinals.length === 0) return null;
  const at = ordinals.findIndex((ordinal) => String(ordinal) === current);
  const index = at < 0 ? 0 : (at + 1) % ordinals.length;
  return { ordinal: ordinals[index], index: index + 1, of: ordinals.length };
}

/**
 * Words the visit a click landed on, in the words the trace uses.
 * @param symbol The step symbol.
 * @param landed The visit from nextVisit.
 */
export function landedText(symbol, landed) {
  return landed.of === 1 ? `${symbol}: trace step ${landed.ordinal}.` : `${symbol}: ${ordinalWord(landed.index)} of ${landed.of} visits, trace step ${landed.ordinal}.`;
}

/**
 * Totals what an overlay shows: steps visited, transitions taken and how many of those return to an earlier step, and the list of taken transitions.
 * @param model The step graph model.
 * @param placed The layout result, which knows the loop-backs.
 * @param overlay The built overlay.
 */
export function overlayFacts(model, placed, overlay) {
  const back = new Set(placed.edges.filter((edge) => edge.back).map((edge) => edge.index));
  const list = [...overlay.taken]
    .sort((a, b) => a[1][0] - b[1][0])
    .map(([index, ordinals]) => {
      const transition = model.transitions[index];
      return { index, from: transition.from, to: transition.to, count: ordinals.length, back: back.has(index), ordinals };
    });
  return { steps: model.steps.length, visited: overlay.visits.size, taken: list.reduce((sum, item) => sum + item.count, 0), loopBacks: list.filter((item) => item.back).reduce((sum, item) => sum + item.count, 0), list };
}

/**
 * Words the one-line summary of an overlay.
 * @param facts The totals from overlayFacts.
 * @param overlay The built overlay.
 */
export function summaryText(facts, overlay) {
  const parts = [`Visited ${facts.visited} of ${facts.steps} steps`, `${facts.taken} ${facts.taken === 1 ? "transition" : "transitions"}${facts.loopBacks > 0 ? ` (${facts.loopBacks} ${facts.loopBacks === 1 ? "loop-back" : "loop-backs"})` : ""}`];
  if (overlay.end) parts.push(`${endText(overlay.end).replace(" here", "")} at ${overlay.end.symbol}`);
  return `${parts.join("; ")}.`;
}

/**
 * Words whether a run took a transition and how often, for the panel of the step it leaves.
 * @param count How many times the run took the transition.
 * @param back Whether the transition is a loop-back in the drawing.
 */
export function takenText(count, back) {
  if (count === 0) return "not taken by this run";
  return `${count === 1 ? "taken once" : `taken ${count} times`}${back ? " (loop back)" : ""}`;
}
