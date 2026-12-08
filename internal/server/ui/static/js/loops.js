import { ApiError, describe } from "./api.js";
import { h, mount } from "./dom.js";
import { formatTime, shortHash } from "./format.js";
import { conflictText, historyRows, revisionLabel } from "./loopmodel.js";
import { createLoopPager } from "./pager.js";
import { badge, definition } from "./parts.js";
import { loopHash, processHash } from "./router.js";

const PAGE = 50;
const CALLERS = "Changing the loop's current revision does not change what callers run; callers that pin a process id keep running it.";

function unavailableNotice() {
  return h(
    "section",
    { class: "notice", role: "status" },
    h("h2", {}, "Loops are not configured"),
    h("p", {}, "Loops need a configured workflow root, and this instance has none, so there are no loops to show."),
    h("p", {}, h("a", { href: "#/processes" }, "Open the processes")),
  );
}

function isKind(error, kind) {
  return error instanceof ApiError && error.kind === kind;
}

/**
 * The loops list: name, current revision, revision count and last change, with cursor paging.
 * It writes nothing to the location or history, also when its fetch resolves late.
 * @param context The view dependencies.
 * @param context.client The API client.
 * @param context.fail Called with a failure that happens after the first page.
 */
export async function loopsView({ client, fail }) {
  const body = h("tbody");
  const table = h("table", {}, h("caption", { class: "sr-only" }, "Loops"), h("thead", {}, h("tr", {}, ...["Name", "Current revision", "Revisions", "Last change"].map((t) => h("th", { scope: "col" }, t)))), body);
  const status = h("p", { class: "muted", "aria-live": "polite" });
  const empty = h("p", { class: "empty", hidden: true }, "No loops yet. Open a process and choose Create loop from this revision. ", h("a", { href: "#/processes" }, "Open the processes"));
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
          h("td", {}, h("a", { href: loopHash(loop.id) }, loop.name || `loop ${loop.id}`), loop.description ? h("div", { class: "muted" }, loop.description) : null),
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
    if (isKind(error, "loops_unavailable")) return unavailableNotice();
    throw error;
  }
  return h("section", {}, h("h1", {}, "Loops"), h("p", { class: "muted" }, "Each loop is a stable name for a process; its current revision is the one it points at."), status, empty, table, more);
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
 * @param route The parsed route with the loop id.
 */
export async function loopView({ client, fail }, route) {
  let first;
  try {
    first = await client.loop(route.id);
  } catch (error) {
    if (isKind(error, "loops_unavailable")) return unavailableNotice();
    throw error;
  }
  const root = h("section");
  const state = { loop: first, pending: null, busy: false, error: "", notice: "" };

  function currentBlock(loop) {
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
      h("p", {}, h("a", { href: processHash(loop.current.id) }, "View the current revision as a graph")),
    );
  }

  function confirmRow(loop, pending) {
    const to = revisionLabel(loop, pending.to);
    const from = revisionLabel(loop, pending.from);
    const question = h("p", { tabindex: "-1", class: "confirm-text", "data-confirm": String(pending.to) }, `Make ${to} current instead of ${from}? ${CALLERS}`);
    return {
      question,
      row: h(
        "tr",
        { class: "confirm" },
        h(
          "td",
          { colspan: "7" },
          h("div", { role: "group", "aria-label": `Confirm making ${to} current` }, question, state.error ? h("p", { class: "field-error", role: "alert" }, state.error) : null),
          h(
            "div",
            { class: "actions" },
            h("button", { type: "button", class: "primary", disabled: state.busy, onclick: () => commit(pending) }, `Make ${to} current`),
            h("button", { type: "button", disabled: state.busy, onclick: () => cancel(pending.to) }, "Cancel"),
          ),
        ),
      ),
    };
  }

  function historyTable(loop) {
    let question = null;
    const rows = [];
    for (const row of historyRows(loop)) {
      rows.push(
        h(
          "tr",
          { class: row.current ? "selected" : "" },
          h("td", {}, h("a", { href: processHash(row.revision) }, row.name), row.current ? badge("current", "ok") : null),
          h("td", { class: "num" }, String(row.revision)),
          h("td", {}, row.basedOn),
          h("td", {}, formatTime(row.createdAt)),
          h("td", {}, row.note),
          h("td", {}, h("a", { href: processHash(row.revision), "aria-label": `View ${row.name} as a graph` }, "View graph")),
          h(
            "td",
            {},
            row.current ? null : h("button", { type: "button", "data-revision": String(row.revision), "aria-label": `Make ${row.name} current`, disabled: state.busy || state.pending !== null, onclick: () => open(row.revision) }, "Make current"),
          ),
        ),
      );
      if (state.pending && state.pending.to === row.revision) {
        const built = confirmRow(loop, state.pending);
        question = built.question;
        rows.push(built.row);
      }
    }
    const table = h("table", {}, h("caption", { class: "sr-only" }, "History, newest first"), h("thead", {}, h("tr", {}, ...["Revision", "Id", "Based on", "Created", "Note", "Graph", ""].map((t) => h("th", { scope: "col" }, t)))), h("tbody", {}, ...rows));
    return { table, question };
  }

  function draw(focus) {
    const loop = state.loop;
    const built = historyTable(loop);
    const notice = h("p", { class: "notice", role: "status", tabindex: "-1", hidden: !state.notice }, state.notice);
    mount(
      root,
      h("h1", {}, loop.name || `Loop ${loop.id}`),
      loop.description ? h("p", { class: "muted" }, loop.description) : null,
      currentBlock(loop),
      h("p", { class: "muted" }, CALLERS),
      notice,
      h("h2", {}, "History"),
      built.table,
    );
    if (focus === "question" && built.question) built.question.focus({ preventScroll: true });
    if (focus === "notice") notice.focus({ preventScroll: true });
    if (typeof focus === "number") {
      const button = built.table.querySelectorAll(`[data-revision="${focus}"]`)[0];
      if (button) button.focus({ preventScroll: true });
    }
  }

  function open(revision) {
    if (state.busy) return;
    state.pending = { to: revision, from: state.loop.current.id };
    state.error = "";
    draw("question");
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
    draw("question");
    try {
      state.loop = await client.setCurrent(route.id, { revisionId: pending.to, baseRevision: pending.from });
      state.notice = `${revisionLabel(state.loop, pending.to)} is now current.`;
      state.pending = null;
      state.busy = false;
      draw("notice");
    } catch (error) {
      state.busy = false;
      if (isKind(error, "unauthorized")) {
        fail(error);
        return;
      }
      if (isKind(error, "conflict")) await reread(error);
      else {
        state.error = error instanceof ApiError ? describe(error, "loop").message : "Unexpected failure.";
        draw("question");
      }
    }
  }

  async function reread(conflict) {
    try {
      state.loop = await client.loop(route.id);
    } catch (error) {
      if (isKind(error, "unauthorized")) {
        fail(error);
        return;
      }
    }
    state.notice = conflictText(state.loop, conflict);
    state.pending = null;
    draw("notice");
  }

  draw("");
  return root;
}
