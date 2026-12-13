import { ApiError, describe } from "./api.js";
import { h, mount } from "./dom.js";
import { formatTime, shortHash } from "./format.js";
import { CALLERS_TEXT, conflictText, historyRows, newerThanCurrent, revisionLabel, STALE_TEXT } from "./loopmodel.js";
import { createLoopPager } from "./pager.js";
import { badge, definition, loopsUnavailable, successNotice } from "./parts.js";
import { draftNote } from "./draftnote.js";
import { editState } from "./editmodel.js";
import { editHash, loopHash, processHash } from "./router.js";

const PAGE = 50;

function isKind(error, kind) {
  return error instanceof ApiError && error.kind === kind;
}

/**
 * The loops list: name, current revision, revision count and last change, with cursor paging.
 * It writes nothing to the location or history, also when its fetch resolves late.
 * @param context The view dependencies.
 * @param context.client The API client.
 * @param context.fail Called with a failure that happens after the first page.
 * @param context.store The draft store of the tab; absent means no draft notes.
 */
export async function loopsView({ client, fail, store }) {
  const body = h("tbody");
  const table = h("table", {}, h("caption", { class: "sr-only" }, "Loops"), h("thead", {}, h("tr", {}, ...["Name", "Current revision", "Revisions", "Last change"].map((t) => h("th", { scope: "col" }, t)))), body);
  const status = h("p", { class: "muted", "aria-live": "polite" });
  const empty = h("p", { class: "empty", hidden: true }, "No loops yet. ", h("a", { href: "#/processes/new" }, "Create new process"), " or adopt an existing revision. ", h("a", { href: "#/processes" }, "Open the processes"));
  const more = h("button", { type: "button", hidden: true }, "Load more");
  const pager = createLoopPager(({ cursor }) => client.loops({ count: PAGE, cursor }));
  let rows = 0;

  function show(result) {
    if (!result) return;
    for (const loop of result.loops) {
      body.append(
        h(
          "tr",
          {},
          h("td", {}, h("a", { href: loopHash(loop.id) }, loop.name || `loop ${loop.id}`), loop.description ? h("div", { class: "muted" }, loop.description) : null, store ? draftNote({ store, loopId: loop.id }) : null),
          h("td", {}, h("a", { href: processHash(loop.current.id) }, loop.current.name || `process ${loop.current.id}`)),
          h("td", { class: "num" }, String(loop.revisions)),
          h("td", {}, formatTime(loop.changedAt)),
        ),
      );
    }
    rows += result.loops.length;
    more.hidden = !result.hasMore;
    more.disabled = false;
    table.hidden = rows === 0;
    empty.hidden = rows !== 0;
    status.textContent = rows === 0 ? "" : `${rows} shown${result.hasMore ? ", more available" : ""}.`;
  }

  more.addEventListener("click", async () => {
    more.disabled = true;
    try {
      show(await pager.more());
    } catch (error) {
      more.disabled = false;
      fail(error);
    }
  });

  try {
    show(await pager.reset());
  } catch (error) {
    if (isKind(error, "loops_unavailable")) return loopsUnavailable();
    throw error;
  }
  return h("section", {}, h("h1", {}, "Loops"), h("a", { href: "#/processes/new", class: "button-link" }, "Create new process"), h("p", { class: "muted" }, "Each loop is a stable name for a process; its current revision is the one it points at."), status, empty, table, more);
}

function integrityBadge(integrity) {
  const loadable = integrity.status === "loadable";
  return badge(loadable ? "loadable" : "not loadable", loadable ? "ok" : "bad");
}

/**
 * The loop page: the current revision, the history newest first and make-current with a confirmation.
 * It writes nothing to the location or history; a write answered after the user left changes only this view's own detached tree.
 * @param context The view dependencies.
 * @param context.client The API client.
 * @param context.fail Called with a failure that ends the view, such as a rejected token.
 * @param context.title Sets the document title while this view is the one on screen; absent means none.
 * @param context.store The draft store of the tab; absent means no draft note.
 * @param context.flash Holds the message the editor leaves after a publish; absent means none.
 * @param route The parsed route with the loop id.
 */
export async function loopView({ client, fail, title, store, flash }, route) {
  let first;
  try {
    first = await client.loop(route.id);
  } catch (error) {
    if (isKind(error, "loops_unavailable")) return loopsUnavailable();
    throw error;
  }
  const root = h("section");
  let published = flash ? flash.take(route.id) : "";
  const state = { loop: first, edit: await editState(client, first), pending: null, busy: false, error: "", notice: null, stale: false };
  const setTitle = title || (() => {});

  function currentBlock(loop) {
    const newer = newerThanCurrent(loop);
    return h(
      "div",
      { class: "panel loop-current" },
      h("h2", {}, "Current revision"),
      definition(
        ["Name", h("a", { href: processHash(loop.current.id) }, loop.current.name || `process ${loop.current.id}`)],
        ["Id", String(loop.current.id)],
        ["Hash", h("code", { title: loop.current.hash }, shortHash(loop.current.hash))],
        ["Integrity", h("span", {}, integrityBadge(loop.integrity), loop.integrity.message ? ` ${loop.integrity.message}` : "")],
        ["Last change", formatTime(loop.changedAt)],
      ),
      state.stale ? h("p", { class: "newer" }, "Out of date: the loop changed and this page could not be refreshed.") : null,
      newer.length > 0 && !state.stale ? h("p", { class: "newer" }, `${newer.join(", ")} ${newer.length === 1 ? "is" : "are"} newer than the current revision and ${newer.length === 1 ? "is" : "are"} not current.`) : null,
      h("p", {}, h("a", { href: processHash(loop.current.id) }, "View the current revision as a graph")),
      state.edit.allowed ? h("p", {}, h("a", { href: editHash(loop.id), class: "button-link" }, "Edit this loop")) : h("p", { class: "muted", "data-edit": "refused" }, state.edit.reason),
    );
  }

  function confirmRow(loop, pending) {
    const to = revisionLabel(loop, pending.to);
    const from = revisionLabel(loop, pending.from);
    const confirm = h("button", { type: "button", class: "primary", disabled: state.busy, onclick: () => commit(pending) }, `Make ${to} current`);
    const cancelButton = h("button", { type: "button", disabled: state.busy, onclick: () => cancel(pending.to) }, "Cancel");
    return {
      cancelButton,
      row: h(
        "tr",
        { class: "confirm" },
        h(
          "td",
          { colspan: "7" },
          h(
            "div",
            { class: "confirm-box", role: "group", "aria-label": `Confirm making ${to} current` },
            h("div", { class: "confirm-line" }, h("p", { class: "confirm-question" }, `Make ${to} current instead of ${from}?`), confirm, cancelButton),
            h("p", { class: "confirm-note muted" }, CALLERS_TEXT),
            state.error ? h("p", { class: "field-error", role: "alert" }, state.error) : null,
          ),
        ),
      ),
    };
  }

  function historyTable(loop) {
    let focusTarget = null;
    const rows = [];
    for (const row of historyRows(loop)) {
      rows.push(
        h(
          "tr",
          { class: row.current ? "selected" : "" },
          h("td", {}, h("a", { href: processHash(row.revision) }, row.name), row.current ? " " : null, row.current ? h("span", { class: "badge ok lead" }, "current") : null),
          h("td", { class: "num" }, String(row.revision)),
          h("td", {}, row.basedOn),
          h("td", {}, formatTime(row.createdAt)),
          h("td", {}, row.note),
          h("td", {}, h("a", { href: processHash(row.revision), "aria-label": `View ${row.name} as a graph` }, "View graph")),
          h(
            "td",
            {},
            row.current ? null : h("button", { type: "button", "data-revision": String(row.revision), "aria-label": `Make ${row.name} current`, disabled: state.busy || state.stale || state.pending !== null, onclick: () => open(row.revision) }, "Make current"),
          ),
        ),
      );
      if (state.pending && state.pending.to === row.revision) {
        const built = confirmRow(loop, state.pending);
        focusTarget = built.cancelButton;
        rows.push(built.row);
      }
    }
    const table = h("table", {}, h("caption", { class: "sr-only" }, "History, newest first"), h("thead", {}, h("tr", {}, ...["Revision", "Id", "Based on", "Created", "Note", "Graph", ""].map((t) => h("th", { scope: "col" }, t)))), h("tbody", {}, ...rows));
    return { table, focusTarget };
  }

  function draw(focus) {
    const loop = state.loop;
    const built = historyTable(loop);
    const message = state.notice;
    const notice = h("p", { class: `notice ${message ? message.tone : ""}`.trim(), role: "status", tabindex: "-1", hidden: !message }, message ? [h("strong", {}, message.tone === "success" ? "Success. " : "Caution. "), message.text, state.stale ? " " : null, state.stale ? h("button", { type: "button", onclick: () => refresh() }, "Refresh") : null] : null);
    setTitle(`${loop.name || `Loop ${loop.id}`} · Processor`);
    mount(
      root,
      h("h1", {}, loop.name || `Loop ${loop.id}`),
      loop.description ? h("p", { class: "muted" }, loop.description) : null,
      store ? draftNote({ store, loopId: loop.id, loop, onDiscarded: () => draw("") }) : null,
      currentBlock(loop),
      h("p", { class: "muted" }, CALLERS_TEXT),
      published ? successNotice(published) : null,
      notice,
      h("h2", {}, "History"),
      built.table,
    );
    if (focus === "confirm" && built.focusTarget) built.focusTarget.focus({ preventScroll: true });
    if (focus === "notice") notice.focus({ preventScroll: true });
    if (typeof focus === "number") {
      const button = built.table.querySelectorAll(`[data-revision="${focus}"]`)[0];
      if (button) button.focus({ preventScroll: true });
    }
  }

  function open(revision) {
    if (state.busy) return;
    published = "";
    state.pending = { to: revision, from: state.loop.current.id };
    state.error = "";
    draw("confirm");
  }

  function cancel(revision) {
    if (state.busy) return;
    state.pending = null;
    state.error = "";
    draw(revision);
  }

  async function commit(pending) {
    if (state.busy) return;
    state.busy = true;
    state.error = "";
    for (const button of root.querySelectorAll("button")) button.disabled = true;
    try {
      const answer = await client.setCurrent(route.id, { revisionId: pending.to, baseRevision: pending.from });
      await adopt(await fresh(answer));
      state.notice = { tone: "success", text: `${revisionLabel(state.loop, pending.to)} is now current.` };
      state.pending = null;
      state.busy = false;
      draw("notice");
    } catch (error) {
      state.busy = false;
      if (isKind(error, "unauthorized")) {
        fail(error);
        return;
      }
      if (isKind(error, "conflict")) await reread();
      else {
        state.error = error instanceof ApiError ? describe(error, "loop").message : "Unexpected failure.";
        draw("confirm");
      }
    }
  }

  async function adopt(loop) {
    state.edit = await editState(client, loop);
    state.loop = loop;
  }

  async function fresh(answer) {
    try {
      return await client.loop(route.id);
    } catch (error) {
      if (isKind(error, "unauthorized")) throw error;
      return answer;
    }
  }

  async function reread() {
    try {
      await adopt(await client.loop(route.id));
      state.stale = false;
      state.notice = { tone: "caution", text: conflictText(state.loop) };
    } catch (error) {
      if (isKind(error, "unauthorized")) {
        fail(error);
        return;
      }
      state.stale = true;
      state.notice = { tone: "caution", text: STALE_TEXT };
    }
    state.pending = null;
    draw("notice");
  }

  async function refresh() {
    try {
      await adopt(await client.loop(route.id));
      state.stale = false;
      state.notice = { tone: "success", text: "The page is up to date." };
    } catch (error) {
      if (isKind(error, "unauthorized")) {
        fail(error);
        return;
      }
    }
    draw("notice");
  }

  root.addEventListener("keydown", (event) => {
    if (event.key === "Escape" && state.pending && !state.busy) cancel(state.pending.to);
  });
  draw("");
  return root;
}
