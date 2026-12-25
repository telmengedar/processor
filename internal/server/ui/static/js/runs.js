import { ApiError } from "./api.js";
import { h } from "./dom.js";
import { bodyText, formatTime, shortHash } from "./format.js";
import { renderGraph } from "./graph.js";
import { layout } from "./layout.js";
import { buildModel } from "./model.js";
import { buildOverlay, landedText, nextVisit, overlayVerdict, visitText } from "./overlay.js";
import { overlayInfo, overlayNotice, takenDetails } from "./overlaypane.js";
import { createRunPager } from "./pager.js";
import { badge } from "./parts.js";
import { runHash, runsHash } from "./router.js";
import { elapsedText, incompleteNotice, mayBeIncomplete, memberNames, normaliseRun, rangeError, runQuery, statusTone, traceStory } from "./runmodel.js";
import { stepPanel, traceRow } from "./trace.js";

const PAGE = 20;

function statusBadge(status) {
  return badge(status || "unknown", statusTone(status));
}

function unavailableNotice() {
  return h("section", { class: "notice", role: "status" }, h("h2", {}, "Run recording is not configured"), h("p", {}, "Run recording is not configured on this instance, so there are no runs to show."), h("p", {}, h("a", { href: "#/processes" }, "Back to the processes")));
}

function filterForm(route) {
  const problem = h("p", { class: "field-error", id: "range-error", role: "alert", hidden: !rangeError(route.from, route.to) }, rangeError(route.from, route.to));
  const status = h("select", { id: "run-status", "aria-label": "Filter by status" }, ...[["", "Any status"], ["completed", "Completed"], ["failed", "Failed"], ["running", "Running"], ["interrupted", "Interrupted"], ["unknown", "Unknown"]].map(([value, text]) => h("option", { value, selected: value === route.status }, text)));
  const from = h("input", { type: "date", id: "run-from", value: route.from, "aria-label": "Recorded on or after (UTC)", "aria-describedby": "range-error" });
  const to = h("input", { type: "date", id: "run-to", value: route.to, "aria-label": "Recorded on or before (UTC)", "aria-describedby": "range-error" });
  return h(
    "form",
    {
      class: "filter",
      role: "search",
      onsubmit: (event) => {
        event.preventDefault();
        const message = rangeError(from.value, to.value);
        problem.textContent = message;
        problem.hidden = !message;
        if (message) return;
        window.location.hash = runsHash(route.id, { status: status.value, from: from.value, to: to.value });
      },
    },
    h("label", { for: "run-status" }, "Status"),
    status,
    h("label", { for: "run-from" }, "Recorded from (UTC)"),
    from,
    h("label", { for: "run-to" }, "Recorded to (UTC)"),
    to,
    h("button", { type: "submit" }, "Filter"),
    h("a", { href: runsHash(route.id) }, "Clear"),
    problem,
  );
}

function runRow(run, scoped) {
  return h(
    "tr",
    {},
    h("td", {}, h("a", { href: runHash(run.runId), title: run.runId }, formatTime(run.startedAt))),
    h("td", {}, statusBadge(run.status)),
    h("td", { class: "num" }, elapsedText(run)),
    h("td", {}, run.errorCode ? h("code", {}, run.errorCode) : null),
    h("td", {}, run.via),
    scoped ? null : h("td", {}, h("a", { href: `#/processes/${run.process.id}` }, run.process.name || `process ${run.process.id}`)),
  );
}

/**
 * The runs list, for all runs or one process, with status and day filters, cursor paging and the recording notice.
 * @param context The view dependencies.
 * @param context.client The API client.
 * @param context.fail Called with a failure that happens after the first page.
 * @param route The parsed runs route with the process id, status, from and to.
 */
export async function runsView({ client, fail }, route) {
  const scoped = Boolean(route.id);
  const body = h("tbody");
  const heads = ["Started", "Status", "Elapsed", "Error code", "Via", ...(scoped ? [] : ["Process"])];
  const table = h("table", {}, h("caption", { class: "sr-only" }, "Runs"), h("thead", {}, h("tr", {}, ...heads.map((t) => h("th", { scope: "col" }, t)))), body);
  const status = h("p", { class: "muted", "aria-live": "polite" });
  const loss = h("p", { class: "notice", role: "status", hidden: true });
  const more = h("button", { type: "button", hidden: true }, "Load more");
  const filtered = Boolean(route.status || route.from || route.to);
  const pager = createRunPager((query) => client.runs({ count: PAGE, ...query }));
  let rows = 0;

  function show(result, reset) {
    if (!result) return;
    if (reset) {
      body.replaceChildren();
      rows = 0;
    }
    for (const run of result.runs) body.append(runRow(run, scoped));
    rows += result.runs.length;
    more.hidden = !result.hasMore;
    more.disabled = false;
    table.hidden = rows === 0;
    loss.hidden = !mayBeIncomplete(result.recording);
    loss.textContent = loss.hidden ? "" : incompleteNotice(result.recording);
    status.textContent = rows === 0 ? (filtered ? "No recorded run matches these filters." : "No recorded runs yet; recording started at deployment.") : `${rows} shown${result.hasMore ? ", more available" : ""}.`;
  }

  more.addEventListener("click", async () => {
    more.disabled = true;
    try {
      show(await pager.more(), false);
    } catch (error) {
      more.disabled = false;
      fail(error);
    }
  });

  table.hidden = true;
  if (!rangeError(route.from, route.to)) {
    try {
      show(await pager.reset(runQuery(route)), true);
    } catch (error) {
      if (error instanceof ApiError && error.kind === "runs_unavailable") return unavailableNotice();
      throw error;
    }
  }
  const title = scoped ? `Runs of process ${route.id}` : "Runs";
  const lead = scoped ? h("p", { class: "muted" }, "Recorded runs of this process revision, newest first. ", h("a", { href: `#/processes/${route.id}` }, "Back to the process"), " · ", h("a", { href: runsHash("") }, "All runs")) : h("p", { class: "muted" }, "Recorded runs of every process, newest first.");
  return h("section", {}, h("h1", {}, title), lead, filterForm(route), loss, status, table, more);
}

function jsonBlock(label, value, truncated) {
  return h(
    "div",
    {},
    h("h2", {}, label, truncated ? badge("truncated", "warn") : null),
    truncated ? h("p", { class: "muted" }, "Only the first part of this value was recorded.") : null,
    value === undefined || value === null ? h("p", { class: "muted" }, "None recorded.") : h("pre", { tabindex: "0", "aria-label": label }, bodyText(value)),
  );
}

function runHead(record) {
  const { process: identity } = record;
  return h(
    "header",
    { class: "proc-head" },
    h("div", { class: "title-row" }, h("h1", {}, "Run"), statusBadge(record.status), h("code", { class: "run-id" }, record.runId)),
    h(
      "div",
      { class: "meta" },
      h("span", {}, "process ", h("a", { href: `#/processes/${identity.id}` }, identity.name || `process ${identity.id}`)),
      identity.hash ? h("span", {}, "hash ", h("code", { title: identity.hash }, shortHash(identity.hash))) : null,
      h("span", {}, "started ", h("b", { title: record.startedAt }, formatTime(record.startedAt))),
      elapsedText(record) ? h("span", {}, "elapsed ", h("b", {}, elapsedText(record))) : null,
      h("span", {}, "via ", h("b", {}, record.via)),
      h("a", { href: runsHash(identity.id) }, "Runs of this process"),
    ),
    record.error ? h("div", { class: "error", role: "alert" }, h("h2", {}, "Run error"), h("p", {}, h("code", {}, record.error.code), " ", record.error.message)) : null,
  );
}

/**
 * Reads the revision of the run's process once; a failed read is kept as the reason the graph cannot be shown.
 * @param client The API client.
 * @param record The run record with its normalised trace.
 */
async function loadRevision(client, record) {
  try {
    return { revision: await client.process(record.process.id), failure: null };
  } catch (error) {
    return { revision: null, failure: error instanceof ApiError ? error : new ApiError("network", 0, "", String(error && error.message ? error.message : error)) };
  }
}

/**
 * The run's graph pane: the reading aid, a status line for what a click on the graph landed on, and the graph with the run laid over it; a refused overlay is a notice instead.
 * @param revision The revision read, or null.
 * @param verdict The overlay verdict for the run and the revision.
 * @param record The run record with its normalised trace.
 * @param pick Called with a step symbol when the user selects a step on the graph.
 */
function graphPane(revision, verdict, record, pick) {
  const heading = h("h2", {}, "Run on its graph");
  if (!verdict.ok) return { element: h("section", { class: "run-graph" }, heading, overlayNotice(verdict)), graph: null, say() {}, overlay: null };
  const model = buildModel(revision);
  const overlay = buildOverlay(model, record);
  if (!overlay.ok) return { element: h("section", { class: "run-graph" }, heading, overlayNotice(overlay)), graph: null, say() {}, overlay: null };
  const placed = layout(model);
  const drawn = renderGraph(model, placed, { onSelect: pick, compact: true, aside: [takenDetails(model, placed, overlay)] });
  drawn.setOverlay(overlay);
  const status = h("p", { class: "muted pick-status", role: "status", "aria-live": "polite" });
  const element = h("section", { class: "run-graph" }, heading, overlayInfo(model, placed, overlay), status, h("div", { class: "run-graph-view" }, drawn.element));
  return { element, graph: drawn, say: (text) => (status.textContent = text), overlay, model };
}

function scrollTo(row, block, scroller) {
  if (!row) return;
  if (scroller && block === "center") scroller.scrollTop = row.offsetTop - (scroller.clientHeight - row.offsetHeight) / 2;
  else row.scrollIntoView({ block });
}

/**
 * The run detail: header, arguments and output, the trace with its next-step column and the step panel with context admissions.
 * @param context The view dependencies.
 * @param context.client The API client.
 * @param route The parsed run route with the run id and the selected trace ordinal.
 */
export async function runView({ client }, route) {
  let fetched;
  try {
    fetched = await client.run(route.runId);
  } catch (error) {
    if (error instanceof ApiError && error.kind === "runs_unavailable") return unavailableNotice();
    throw error;
  }
  const record = normaliseRun(fetched);
  const { revision, failure } = await loadRevision(client, record);
  const verdict = overlayVerdict({ revision, failure, record });
  const names = revision ? memberNames(revision) : new Map();
  const stories = traceStory(record.trace);
  const panel = h("div");
  const body = h("tbody");
  const byOrdinal = new Map(record.trace.map((row) => [String(row.ordinal), row]));
  const rowElements = new Map();
  let current = "";

  const pane = graphPane(revision, verdict, record, (symbol) => pick(symbol));

  function pick(symbol) {
    const landed = nextVisit(pane.overlay.visits.get(symbol) || [], current);
    if (!landed) {
      pane.say(`${symbol} ${visitText([])}.`);
      return;
    }
    pane.say(landedText(symbol, landed));
    choose(landed.ordinal, { scroll: false });
  }

  function choose(ordinal, { focus = "", remember = true, scroll = true } = {}) {
    const key = String(ordinal);
    const row = byOrdinal.get(key);
    current = row ? key : "";
    if (pane.graph) {
      pane.graph.setSelected(row ? pane.overlay.rowSymbol.get(key) : "");
      const taken = row ? pane.overlay.rowTransition.get(key) : undefined;
      pane.graph.setCurrentEdge(taken === undefined ? -1 : taken);
      if (row) pane.graph.reveal(pane.overlay.rowSymbol.get(key));
    }
    panel.replaceChildren(stepPanel({ record, row, stories, names, go: (next, action) => choose(next, { focus: action }) }));
    for (const [candidate, element] of rowElements) {
      const mine = candidate === current;
      element.querySelector("button").setAttribute("aria-pressed", mine ? "true" : "false");
      element.classList.toggle("selected", mine);
    }
    if (remember) history.replaceState(null, "", runHash(record.runId, current));
    if (focus === "row") {
      const element = rowElements.get(current);
      if (element) element.querySelector("button").focus({ preventScroll: true });
    } else if (focus) {
      const control = panel.querySelector(`[data-action="${focus}"]`);
      (control && !control.disabled ? control : panel.querySelector("h2")).focus({ preventScroll: true });
    }
    if (remember && scroll) scrollTo(rowElements.get(current), "nearest", scroller);
  }

  record.trace.forEach((row, index) => {
    const element = traceRow(row, stories[index], (ordinal, focus) => choose(ordinal, { focus }));
    rowElements.set(String(row.ordinal), element);
    body.append(element);
  });
  const heads = ["Step", "Key", "Kind", "Outcome", "Elapsed", "Next", "Model"];
  const trace =
    record.trace.length === 0
      ? h("p", { class: "empty" }, "This run recorded no steps.")
      : h("table", { class: pane.graph ? "trace compact" : "trace" }, h("caption", { class: "sr-only" }, "Trace"), h("thead", {}, h("tr", {}, ...heads.map((t) => h("th", { scope: "col" }, t)))), body);
  const scroller = pane.graph && record.trace.length > 0 ? h("div", { class: "trace-scroll" }, trace) : null;
  const title = h("h2", {}, `Trace (${record.trace.length} ${record.trace.length === 1 ? "step" : "steps"})`);
  const layout = pane.graph ? h("div", { class: "run-workspace" }, pane.element, h("div", { class: "trace-pane" }, title, scroller || trace), h("div", { class: "run-panel" }, panel)) : h("div", { class: "process-layout run-layout" }, trace, panel);
  layout.addEventListener("keydown", (event) => {
    if (event.altKey || event.ctrlKey || event.metaKey) return;
    if (event.key === "Escape") {
      if (!current) return;
      const inPanel = panel.contains(document.activeElement);
      if (pane.graph) pane.say("");
      choose("", { focus: inPanel ? "heading" : "" });
      return;
    }
    const offset = { ArrowDown: 1, j: 1, ArrowUp: -1, k: -1 }[event.key];
    if (!offset) return;
    event.preventDefault();
    const index = current ? record.trace.indexOf(byOrdinal.get(current)) : -1;
    const target = record.trace[index + offset];
    if (target && !(index < 0 && offset < 0)) choose(target.ordinal, { focus: "row" });
  });
  choose(route.step, { remember: false });
  if (byOrdinal.has(route.step)) setTimeout(() => scrollTo(rowElements.get(route.step), "center", scroller), 0);
  const io = h("div", { class: "io" }, jsonBlock("Arguments", record.arguments, record.argumentsTruncated), jsonBlock("Output", record.output, record.outputTruncated));
  if (pane.graph) return h("section", {}, runHead(record), layout, io);
  return h("section", {}, runHead(record), io, pane.element, title, layout);
}
