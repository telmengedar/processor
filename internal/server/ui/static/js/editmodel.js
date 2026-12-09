import { ApiError } from "./api.js";
import { cloneBlueprint } from "./draftmodel.js";

/**
 * Decides whether a revision read may be edited, and why not when it may not.
 * @param revision The revision read of a process.
 */
export function editability(revision) {
  if (!revision.integrity || revision.integrity.status !== "loadable" || !revision.blueprint) return { allowed: false, reason: "The current revision does not load, so it cannot be edited." };
  if (revision.blueprint.version !== 2) return { allowed: false, reason: "This revision is written as version 1. It can be viewed, and made current again, but not edited." };
  return { allowed: true, reason: "" };
}

/**
 * Finds out whether a loop's current revision may be edited. A read that fails for any reason but a rejected token leaves the answer open, so the editor judges.
 * @param client The API client.
 * @param loop The loop read.
 */
export async function editState(client, loop) {
  if (!loop.integrity || loop.integrity.status !== "loadable") return { allowed: false, reason: "The current revision does not load, so it cannot be edited." };
  try {
    return editability(await client.process(loop.current.id));
  } catch (error) {
    if (error instanceof ApiError && error.kind === "unauthorized") throw error;
    return { allowed: true, reason: "" };
  }
}

/**
 * Lists the revision ids of a loop's history.
 * @param loop The loop read.
 */
export function revisionIds(loop) {
  return (loop.history || []).map((entry) => entry.revision);
}

/**
 * Starts a draft from the current revision of a loop.
 * @param loop The loop read.
 * @param revision The revision read of the loop's current revision.
 */
export function newDraft(loop, revision) {
  return {
    loopId: loop.id,
    loopName: loop.name || "",
    base: { id: loop.current.id, name: revision.process.name || loop.current.name || "", hash: revision.process.hash || loop.current.hash || "", blueprint: cloneBlueprint(revision.blueprint) },
    working: cloneBlueprint(revision.blueprint),
    note: "",
    invalid: {},
    conflicts: [],
    known: revisionIds(loop),
    outcomeUnknown: null,
  };
}

/**
 * Finds the revision a lost publish probably created: one built on the draft's base, new since the draft was read and created no earlier than the attempt.
 * @param loop The loop read again after the attempt.
 * @param draft The draft that was published, with the time of the attempt in outcomeUnknown.
 */
export function landedRevision(loop, draft) {
  const attempt = Date.parse(draft.outcomeUnknown && draft.outcomeUnknown.at);
  if (Number.isNaN(attempt)) return null;
  const since = Math.floor(attempt / 1000) * 1000;
  return (loop.history || []).find((entry) => entry.basedOn === draft.base.id && !draft.known.includes(entry.revision) && Date.parse(entry.createdAt) >= since) || null;
}

/**
 * Makes server text read as its own sentence: it starts with a capital and ends with a full stop.
 * @param text The server's text.
 */
export function sentence(text) {
  const trimmed = (text || "").trim();
  if (trimmed === "") return "";
  const capital = `${trimmed[0].toUpperCase()}${trimmed.slice(1)}`;
  return /[.!?]$/.test(capital) ? capital : `${capital}.`;
}

/**
 * Words the answer to a failed publish, and says which allocated node ids it leaves behind.
 * @param error The failure of the publish call.
 */
export function publishFailure(error) {
  const allocated = Array.isArray(error.details && error.details.allocated) ? error.details.allocated : [];
  switch (error.kind) {
    case "publication_failed":
      return { text: `The publication did not complete and the loop is unchanged. Your draft is kept; you can try again. ${sentence(error.message)}`.trim(), allocated };
    case "rejected":
      return { text: `The server did not accept the draft: ${error.message}`, allocated };
    case "loops_unavailable":
      return { text: "Loops are not configured on this instance.", allocated };
    case "graph_unavailable":
      return { text: "The graph is unreachable. Your draft is kept; try again in a moment.", allocated };
    case "not_found":
      return { text: "This loop no longer exists. Your draft is kept; download it if you want to keep the work.", allocated };
    default:
      return { text: `The publish failed${error.status ? ` (HTTP ${error.status})` : ""}. Your draft is kept. ${sentence(error.message)}`.trim(), allocated };
  }
}
