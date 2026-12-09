import { changeCount, hasWork } from "./draftstore.js";
import { h, mount } from "./dom.js";
import { revisionLabel } from "./loopmodel.js";
import { editHash } from "./router.js";

/**
 * The line that tells a loop has an unsaved draft, with Resume and a confirmed Discard; empty when the tab holds no draft with work in it.
 * @param options The inputs.
 * @param options.store The draft store of the tab.
 * @param options.loopId The loop id.
 * @param options.loop The loop read, used to name the revision the draft is based on; absent falls back to the name the draft kept.
 * @param options.onDiscarded Called after the draft was discarded.
 */
export function draftNote({ store, loopId, loop, onDiscarded }) {
  const draft = store.load(loopId);
  if (!hasWork(draft)) return null;
  const root = h("p", { class: "draft-note", role: "status" });
  const based = loop ? revisionLabel(loop, draft.base.id) : draft.base.name || `revision ${draft.base.id}`;
  const count = changeCount(draft);

  let asking = false;
  root.addEventListener("keydown", (event) => {
    if (event.key === "Escape" && asking) show(true);
  });

  function ask() {
    asking = true;
    const keep = h("button", { type: "button", onclick: () => show(true) }, "Keep the draft");
    mount(
      root,
      h("strong", {}, `Discard the draft based on ${based}? `),
      `You will lose ${count} ${count === 1 ? "change" : "changes"}. `,
      h("button", { type: "button", class: "primary", onclick: discard }, "Discard draft"),
      " ",
      keep,
    );
    keep.focus({ preventScroll: true });
  }

  function discard() {
    store.clear(loopId);
    mount(root, "The draft was discarded.");
    if (onDiscarded) onDiscarded();
  }

  function show(refocus) {
    asking = false;
    const discardButton = h("button", { type: "button", onclick: ask }, "Discard");
    mount(root, h("strong", {}, `Unsaved draft based on ${based}. `), `${count} ${count === 1 ? "change" : "changes"}. `, h("a", { href: editHash(loopId) }, "Resume"), " ", discardButton);
    if (refocus === true) discardButton.focus({ preventScroll: true });
  }

  show();
  return root;
}
