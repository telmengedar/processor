import { ApiError } from "./api.js";
import { h } from "./dom.js";
import { revisionLabel } from "./loopmodel.js";
import { loopHash, processHash } from "./router.js";

async function unlessRejected(read) {
  try {
    return await read();
  } catch (error) {
    if (error instanceof ApiError && error.kind === "unauthorized") throw error;
    return null;
  }
}

function revisionLink(loop, id) {
  return h("a", { href: processHash(id) }, loop ? revisionLabel(loop, id) : `revision ${id}`);
}

function linkList(loop, ids) {
  const items = [];
  ids.forEach((id, i) => items.push(i ? ", " : "", revisionLink(loop, id)));
  return items;
}

function standing(loop, revision) {
  if (!loop || !loop.current) return null;
  if (loop.current.id === revision.process.id) return [h("b", {}, "current")];
  return [h("b", {}, "not current"), "; the loop runs ", revisionLink(loop, loop.current.id)];
}

/**
 * Builds the loop context of a revision, named from one read of its loop: the loop, whether this revision is the loop's current one, the revision it was based on and those that followed.
 * Returns null for a revision outside any loop. A loop that cannot be read leaves the links labelled by id and the standing unsaid; a rejected token is rethrown.
 * @param client The API client.
 * @param revision The revision read of the process.
 */
export async function loopContext(client, revision) {
  if (!revision.loop) return null;
  const loop = await unlessRejected(() => client.loop(revision.loop));
  const successors = revision.successors || [];
  const parts = [
    ["Revision of loop ", h("a", { href: loopHash(revision.loop) }, (loop && loop.name) || `loop ${revision.loop}`)],
    standing(loop, revision),
    revision.predecessor ? ["based on ", revisionLink(loop, revision.predecessor)] : null,
    successors.length ? ["followed by ", ...linkList(loop, successors)] : null,
  ].filter(Boolean);
  const line = [];
  parts.forEach((part, i) => line.push(...(i ? [" \u00b7 "] : []), ...part));
  return h("p", { class: "meta", "data-lineage": "" }, h("span", {}, ...line));
}

/**
 * Reads the loop list once and indexes it by loop id, for naming loops and finding their current revision on a list of processes.
 * Returns an empty index when the list cannot be read (loops not configured, a failed request); a rejected token is rethrown.
 * @param client The API client.
 */
export async function loopIndex(client) {
  const page = await unlessRejected(() => client.loops({ count: 200 }));
  return new Map(((page && page.loops) || []).map((loop) => [loop.id, loop]));
}
