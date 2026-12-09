/**
 * Names a revision of a loop from its history, falling back to its id when the history does not list it.
 * @param loop The loop read.
 * @param id The revision id.
 */
export function revisionLabel(loop, id) {
  const found = (loop.history || []).find((entry) => entry.revision === id);
  return found && found.name ? found.name : `revision ${id}`;
}

/**
 * Orders the history of a loop for display, newest first by creation time; entries created at the same time keep the later one first.
 * @param loop The loop read.
 */
export function historyRows(loop) {
  return (loop.history || [])
    .map((entry, index) => ({ entry, index, time: Date.parse(entry.createdAt) }))
    .sort((a, b) => (Number.isNaN(b.time) ? 0 : b.time) - (Number.isNaN(a.time) ? 0 : a.time) || b.index - a.index)
    .map(({ entry }) => ({
      revision: entry.revision,
      name: entry.name || `revision ${entry.revision}`,
      basedOn: entry.basedOn ? revisionLabel(loop, entry.basedOn) : "",
      createdAt: entry.createdAt,
      note: entry.note || "",
      current: Boolean(entry.current),
    }));
}

/**
 * Words the answer to a refused make-current request after the loop was read again; it names the revision that read confirms as current.
 * @param loop The loop read again after the refusal.
 */
export function conflictText(loop) {
  return `The loop changed meanwhile. Current is now ${revisionLabel(loop, loop.current.id)}. Nothing was changed.`;
}

/** The answer to a refused make-current request when the loop could not be read again: it names no current revision, because none is confirmed. */
export const STALE_TEXT = "The loop changed meanwhile and this page could not be refreshed, so what it shows may be out of date. Nothing was changed.";

/**
 * Decides whether a revision may become a loop, and why not when it may not.
 * @param revision The revision read of a process.
 */
export function adoptionState(revision) {
  if (revision.operatorManaged) return { allowed: false, reason: "This revision belongs to the task operator and cannot become a loop." };
  if (!revision.integrity || revision.integrity.status !== "loadable") return { allowed: false, reason: "A revision that does not load cannot become a loop." };
  return { allowed: true, reason: "" };
}

/**
 * Words a refused adoption and says which form field it concerns.
 * @param error The failure of the create call.
 */
export function adoptionFailure(error) {
  switch (error.kind) {
    case "name_taken":
      return { field: "name", loop: 0, text: "Another loop already carries this name. Choose a different name." };
    case "revision_in_loop": {
      const loop = owningLoop(error);
      return { field: "", loop, text: loop ? `This revision is already part of loop ${loop}, so it cannot become another loop.` : "This revision is already part of another loop, so it cannot become a loop." };
    }
    case "operator_managed":
      return { field: "", text: "This revision belongs to the task operator and cannot become a loop." };
    case "rejected":
      return { field: "", text: error.message };
    case "not_found":
      return { field: "", text: "This revision no longer exists." };
    case "loops_unavailable":
      return { field: "", text: "Loops are not configured on this instance." };
    case "graph_unavailable":
      return { field: "", text: "The graph is unreachable. Try again in a moment." };
    case "network":
      return { field: "", text: "Cannot reach the service. The loop may or may not have been created; check the loops list before trying again." };
    default:
      return { field: "", text: error.message || `The request failed (HTTP ${error.status}).` };
  }
}

function owningLoop(error) {
  if (error.details && error.details.loop) return error.details.loop;
  const found = /loop (\d+)/.exec(error.message || "");
  return found ? Number(found[1]) : 0;
}

/**
 * Finds the listed loop whose current revision is a process.
 * @param loops The loop rows of the list read.
 * @param id The process id.
 */
export function ownerOf(loops, id) {
  return (loops || []).find((loop) => loop.current && loop.current.id === id) || null;
}

/**
 * Names the revisions that were created after the current one without being current, newest first.
 * @param loop The loop read.
 */
export function newerThanCurrent(loop) {
  const rows = historyRows(loop);
  const at = rows.findIndex((row) => row.current);
  return at <= 0 ? [] : rows.slice(0, at).map((row) => row.name);
}

/** The sentence that says publishing or making a revision current moves no caller. */
export const CALLERS_TEXT = "Changing the loop's current revision does not change what callers run; callers that pin a process id keep running it.";
