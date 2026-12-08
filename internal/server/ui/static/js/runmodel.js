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
 * Turns a filter day into the start of that day in UTC as an RFC 3339 time, empty for no day.
 * @param day A date as year-month-day, or empty.
 */
export function fromBound(day) {
  return day ? `${day}T00:00:00Z` : "";
}

/**
 * Turns a filter day into the last second of that day in UTC as an RFC 3339 time, empty for no day.
 * @param day A date as year-month-day, or empty.
 */
export function toBound(day) {
  return day ? `${day}T23:59:59Z` : "";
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
