import { formatElapsed } from "./format.js";

/**
 * Totals what the recorder lost since it started: failed writes and drops.
 * @param recording The recording counters of a run list, or undefined.
 */
export function recordingLoss(recording) {
  const counters = recording || {};
  return { failed: counters.failed || 0, droppedQueueFull: counters.droppedQueueFull || 0, droppedShutdown: counters.droppedShutdown || 0 };
}

/**
 * Tells whether a run list may be incomplete: any failure or drop counter is above zero.
 * @param recording The recording counters of a run list, or undefined.
 */
export function mayBeIncomplete(recording) {
  const loss = recordingLoss(recording);
  return loss.failed > 0 || loss.droppedQueueFull > 0 || loss.droppedShutdown > 0;
}

/**
 * Words the incomplete-list notice from the counters that are above zero.
 * @param recording The recording counters of a run list.
 */
export function incompleteNotice(recording) {
  const loss = recordingLoss(recording);
  const parts = [];
  if (loss.failed > 0) parts.push(`${loss.failed} failed to write`);
  if (loss.droppedQueueFull > 0) parts.push(`${loss.droppedQueueFull} dropped because the queue was full`);
  if (loss.droppedShutdown > 0) parts.push(`${loss.droppedShutdown} dropped at shutdown`);
  return `This list may be incomplete: since the service started, ${parts.join(", ")}.`;
}

/**
 * Maps a run status to a badge tone; an unknown or unrecognised status never reads as completed.
 * @param status The run status as recorded.
 */
export function statusTone(status) {
  if (status === "completed") return "ok";
  if (status === "failed") return "bad";
  return "warn";
}

/**
 * Words how long a run took; empty for a run that has no end record.
 * @param run A run summary or record.
 */
export function elapsedText(run) {
  return run.status === "running" || run.status === "interrupted" ? "" : formatElapsed(run.elapsedMs);
}

/**
 * Turns a filter day into the start of that day in UTC as an RFC 3339 time, empty for no day.
 * @param day A date as year-month-day, or empty.
 */
export function fromBound(day) {
  return day ? `${day}T00:00:00Z` : "";
}

/**
 * Turns a filter day into the start of the next day in UTC as an RFC 3339 time, which the API treats as an exclusive end, so adjacent days partition cleanly; empty for no day.
 * @param day A date as year-month-day, or empty.
 */
export function toBound(day) {
  if (!day) return "";
  const start = new Date(`${day}T00:00:00Z`);
  if (Number.isNaN(start.getTime()) || start.toISOString().slice(0, 10) !== day) return "";
  return `${new Date(start.getTime() + 86400000).toISOString().slice(0, 10)}T00:00:00Z`;
}

/**
 * Builds the query of the runs endpoint from a route's process and filter.
 * @param route The runs route with the process id, status and from and to days.
 */
export function runQuery(route) {
  return { process: route.id, status: route.status, from: fromBound(route.from), to: toBound(route.to) };
}

/**
 * Finds the step key a step id belongs to among the rows of a trace; the id itself when no row carries it.
 * @param trace The trace rows of a run.
 * @param stepId The step id to name.
 */
export function stepLabel(trace, stepId) {
  const row = trace.find((candidate) => candidate.stepId === stepId);
  return row ? `${row.key} (${stepId})` : String(stepId);
}

/**
 * Formats the token usage of a trace row; empty when the row recorded none.
 * @param row A trace row.
 */
export function usageText(row) {
  return row.usage ? `${row.usage.inTokens} in / ${row.usage.outTokens} out` : "";
}

/**
 * Words a visit number such as 1st, 2nd, 3rd or 12th.
 * @param n The visit number, from 1.
 */
export function ordinalWord(n) {
  const tail = n % 100;
  if (tail >= 11 && tail <= 13) return `${n}th`;
  return `${n}${{ 1: "st", 2: "nd", 3: "rd" }[n % 10] || "th"}`;
}

/**
 * Derives, for every trace row, which visit of its step it is and where the run went next. Steps are ranked by their first visit, so a next step ranked at or before the row's own step is a loop back; the mark belongs to the edge and is the same on every visit.
 * @param trace The trace rows of a run, in order.
 */
export function traceStory(trace) {
  const rank = new Map();
  trace.forEach((row, index) => {
    if (!rank.has(row.stepId)) rank.set(row.stepId, index);
  });
  return trace.map((row, index) => {
    const visit = trace.slice(0, index + 1).filter((candidate) => candidate.stepId === row.stepId).length;
    const visits = trace.filter((candidate) => candidate.stepId === row.stepId).length;
    const following = trace[index + 1] || null;
    let next = null;
    if (row.edge) {
      const target = trace.find((candidate) => candidate.stepId === row.edge.targetId);
      next = { stepId: row.edge.targetId, known: Boolean(target), key: target ? target.key : `step ${row.edge.targetId}`, label: stepLabel(trace, row.edge.targetId), loopBack: rank.has(row.edge.targetId) && rank.get(row.edge.targetId) <= rank.get(row.stepId), ordinal: following && following.stepId === row.edge.targetId ? following.ordinal : null };
    } else if (following) {
      next = { stepId: following.stepId, known: true, key: following.key, label: following.key, loopBack: false, ordinal: following.ordinal };
    }
    return { visit, visits, next };
  });
}

/**
 * Maps member node ids to display names from a process revision read: the provenance ids with the blueprint names, or the member list of a revision that cannot be loaded.
 * @param revision The revision read of the run's process.
 */
export function memberNames(revision) {
  const names = new Map();
  const blueprintNames = new Map(((revision.blueprint && revision.blueprint.nodes) || []).map((node) => [node.symbol, node.name || node.symbol]));
  for (const [symbol, entry] of Object.entries(revision.provenance || {})) names.set(entry.node, blueprintNames.get(symbol) || symbol);
  for (const member of revision.members || []) if (member.name) names.set(member.id, member.name);
  return names;
}

/**
 * Names an offered tool id, with the id after the name; the bare id when the name is unknown.
 * @param names The id to name map.
 * @param id The offered tool id.
 */
export function toolLabel(names, id) {
  return names.has(id) ? `${names.get(id)} (${id})` : String(id);
}

/**
 * Counts included and cut context admissions of a step and words the summary.
 * @param context The context admissions of a trace row.
 */
export function admissionSummary(context) {
  const included = context.filter((a) => a.included).length;
  const cut = context.length - included;
  return { included, cut, text: `${included} included, ${cut} cut` };
}

/**
 * Orders context admissions with the cut ones first, keeping the recorded order within each group.
 * @param context The context admissions of a trace row.
 */
export function cutFirst(context) {
  return [...context.filter((a) => !a.included), ...context.filter((a) => a.included)];
}

/**
 * Words the problem of a day range whose end lies before its start; empty when the range is fine or open.
 * @param from The first day as year-month-day, or empty.
 * @param to The last day as year-month-day, or empty.
 */
export function rangeError(from, to) {
  return from && to && to < from ? "The To date is before the From date; pick a To date on or after the From date." : "";
}

/**
 * Fills the lists a trace row may omit so the views can read every row the same way.
 * @param fetched The run record as the API returned it.
 */
export function normaliseRun(fetched) {
  return { ...fetched, trace: (fetched.trace || []).map((row) => ({ ...row, context: row.context || [], offered: row.offered || [] })) };
}
