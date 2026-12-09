import { ApiError } from "./api.js";
import { h } from "./dom.js";
import { revisionLabel } from "./loopmodel.js";
import { loopHash, processHash } from "./router.js";

async function readLoop(client, id) {
  try {
    return await client.loop(id);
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

/**
 * Builds the loop context of a revision: the loop it belongs to, the revision it was based on and the revisions that followed it, named from one read of the loop.
 * Returns null for a revision outside any loop. A loop that cannot be read leaves the links labelled by id; a rejected token is rethrown.
 * @param client The API client.
 * @param revision The revision read of the process.
 */
export async function loopContext(client, revision) {
  if (!revision.loop) return null;
  const loop = await readLoop(client, revision.loop);
  const successors = revision.successors || [];
  return h(
    "p",
    { class: "lineage", "data-lineage": "" },
    h("span", {}, "Revision of loop ", h("a", { href: loopHash(revision.loop) }, (loop && loop.name) || `loop ${revision.loop}`)),
    revision.predecessor ? h("span", { "data-lineage-part": "predecessor" }, "based on ", revisionLink(loop, revision.predecessor)) : null,
    successors.length ? h("span", { "data-lineage-part": "successors" }, "followed by ", ...linkList(loop, successors)) : null,
  );
}
