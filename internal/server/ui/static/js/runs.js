import { ApiError } from "./api.js";
import { h } from "./dom.js";
import { bodyText, edgeText, formatElapsed, formatTime, shortHash } from "./format.js";
import { createRunPager } from "./pager.js";
import { runHash, runsHash } from "./router.js";
import { incompleteNotice, mayBeIncomplete, runQuery, statusTone, stepLabel, usageText } from "./runmodel.js";

const PAGE = 20;

function badge(text, tone) {
  return h("span", { class: `badge ${tone || ""}`.trim() }, text);
}

function statusBadge(status) {
  return badge(status || "unknown", statusTone(status));
}

function definition(...pairs) {
  const dl = h("dl");
  for (const [term, value] of pairs.filter(Boolean)) {
    if (value === "" || value === null || value === undefined) continue;
    dl.append(h("dt", {}, term), h("dd", {}, value));
  }
  return dl;
}

function unavailableNotice() {
  return h("section", { class: "notice", role: "status" }, h("h2", {}, "Run recording is not configured"), h("p", {}, "Run recording is not configured on this instance, so there are no runs to show."), h("p", {}, h("a", { href: "#/processes" }, "Back to the processes")));
}

function filterForm(route) {
  const status = h("select", { id: "run-status", "aria-label": "Filter by status" }, ...[["", "Any status"], ["completed", "Completed"], ["failed", "Failed"], ["unknown", "Unknown"]].map(([value, text]) => h("option", { value, selected: value === route.status }, text)));
  const from = h("input", { type: "date", id: "run-from", value: route.from, "aria-label": "Started on or after (UTC)" });
  const to = h("input", { type: "date", id: "run-to", value: route.to, "aria-label": "Started on or before (UTC)" });
  return h(
    "form",
    {
      class: "filter",
      role: "search",
      onsubmit: (event) => {
        event.preventDefault();
        window.location.hash = runsHash(route.id, { status: status.value, from: from.value, to: to.value });
      },
    },
    h("label", { for: "run-status" }, "Status"),
    status,
    h("label", { for: "run-from" }, "From (UTC)"),
    from,
    h("label", { for: "run-to" }, "To (UTC)"),
    to,
    h("button", { type: "submit" }, "Filter"),
    h("a", { href: runsHash(route.id) }, "Clear"),
  );
}

function runRow(run, scoped) {
  return h(
    "tr",
    {},
    h("td", {}, h("a", { href: runHash(run.runId), title: run.runId }, formatTime(run.startedAt))),
    h("td", {}, statusBadge(run.status)),
    h("td", { class: "num" }, formatElapsed(run.elapsedMs)),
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

  try {
    show(await pager.reset(runQuery(route)), true);
  } catch (error) {
    if (error instanceof ApiError && error.kind === "runs_unavailable") return unavailableNotice();
    throw error;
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
      h("span", {}, "hash ", h("code", { title: identity.hash }, shortHash(identity.hash))),
      h("span", {}, "started ", h("b", { title: record.startedAt }, formatTime(record.startedAt))),
      h("span", {}, "elapsed ", h("b", {}, formatElapsed(record.elapsedMs))),
      h("span", {}, "via ", h("b", {}, record.via)),
      h("a", { href: runsHash(identity.id) }, "Runs of this process"),
    ),
    record.error ? h("div", { class: "error", role: "alert" }, h("h2", {}, "Run error"), h("p", {}, h("code", {}, record.error.code), " ", record.error.message)) : null,
  );
}

function simpleTable(heads, rows) {
  return h("table", {}, h("thead", {}, h("tr", {}, ...heads.map((t) => h("th", { scope: "col" }, t)))), h("tbody", {}, ...rows));
}

function admissions(row) {
  if (row.context.length === 0) return h("p", { class: "muted" }, "No context admissions were recorded for this step.");
  return simpleTable(
    ["Key", "Node", "Hash", "Admission"],
    row.context.map((a) => h("tr", {}, h("td", {}, a.key), h("td", { class: "num" }, a.node ? String(a.node) : ""), h("td", { class: "num", title: a.hash }, shortHash(a.hash)), h("td", {}, a.included ? badge("included", "ok") : badge("cut", "bad")))),
  );
}

function stepPanel(record, row) {
  if (!row) return h("div", { class: "panel" }, h("h2", { tabindex: "-1" }, "Step"), h("p", { class: "muted" }, "Select a trace row to see its context admissions, offered tools and the edge taken."));
  const parts = [
    h("h2", { tabindex: "-1" }, `${row.ordinal}. ${row.key}`),
    definition(
      ["Kind", row.kind],
      ["Outcome", row.outcome],
      ["Step id", String(row.stepId)],
      row.exception ? ["Role", "exception handler"] : null,
      ["Elapsed", formatElapsed(row.elapsedMs)],
      ["Model", row.model],
      ["Model source", row.modelSource],
      ["Provider", row.provider ? `${row.provider.adapter} · ${row.provider.endpoint}` : ""],
      ["Tokens", usageText(row)],
      ["Hash", row.hash],
      ["Input hash", row.inputHash],
      ["Template hash", row.templateHash],
      ["Transport hash", row.transportHash],
    ),
  ];
  if (row.error) parts.push(h("h3", {}, "Error"), h("p", { class: "mismatch" }, h("code", {}, row.error.code), " ", row.error.message));
  parts.push(h("h3", {}, "Context admissions"), admissions(row));
  parts.push(h("h3", {}, "Offered tools"), row.offered.length === 0 ? h("p", { class: "muted" }, "None offered.") : h("p", {}, row.offered.join(", ")));
  parts.push(h("h3", {}, "Edge taken"), row.edge ? h("p", {}, edgeText(row.edge), " → ", stepLabel(record.trace, row.edge.targetId)) : h("p", { class: "muted" }, "No edge was taken from this step."));
  if (row.script && row.script.length > 0) {
    parts.push(h("h3", {}, "Script phases"), simpleTable(["Phase", "Outcome", "Elapsed", "Hash"], row.script.map((p) => h("tr", {}, h("td", {}, p.phase), h("td", {}, p.outcome), h("td", { class: "num" }, formatElapsed(p.elapsedMs)), h("td", { class: "num", title: p.hash }, shortHash(p.hash))))));
  }
  if (row.receipts && row.receipts.length > 0) {
    parts.push(h("h3", {}, "Memory receipts"), simpleTable(["Operation", "Node", "Visit", "Content hash"], row.receipts.map((r) => h("tr", {}, h("td", {}, r.operation), h("td", { class: "num" }, String(r.nodeId)), h("td", { class: "num" }, String(r.visit)), h("td", { class: "num", title: r.contentHash }, shortHash(r.contentHash))))));
  }
  if (row.repair) parts.push(h("h3", {}, "Memory repair"), definition(["State", row.repair.state], ["Node", row.repair.nodeId ? String(row.repair.nodeId) : ""], ["Content hash", row.repair.contentHash], ["Confirmed", row.repair.confirmed ? "yes" : "no"]));
  return h("div", { class: "panel", "aria-live": "polite" }, ...parts);
}

function traceRow(row, select) {
  return h(
    "tr",
    { "data-ordinal": String(row.ordinal) },
    h("td", { class: "num" }, h("button", { type: "button", "aria-pressed": "false", "aria-label": `Step ${row.ordinal}, ${row.key}`, onclick: () => select(row.ordinal) }, String(row.ordinal))),
    h("td", {}, row.key, row.exception ? badge("exception", "bad lead") : null),
    h("td", {}, row.kind),
    h("td", {}, h("span", { class: row.error ? "mismatch" : "" }, row.outcome)),
    h("td", { class: "num" }, formatElapsed(row.elapsedMs)),
    h("td", {}, row.model || ""),
    h("td", { class: "num" }, usageText(row)),
    h("td", {}, row.error ? h("code", {}, row.error.code) : null),
  );
}

/**
 * The run detail: header, arguments and output, the trace and the step panel with context admissions.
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
  const record = { ...fetched, trace: (fetched.trace || []).map((row) => ({ ...row, context: row.context || [], offered: row.offered || [] })) };
  const panel = h("div");
  const body = h("tbody");
  const byOrdinal = new Map(record.trace.map((row) => [String(row.ordinal), row]));

  function choose(ordinal, focus) {
    const key = String(ordinal);
    const row = byOrdinal.get(key);
    panel.replaceChildren(stepPanel(record, row));
    for (const button of body.querySelectorAll("button")) {
      const mine = button.closest("tr").dataset.ordinal === (row ? key : "");
      button.setAttribute("aria-pressed", mine ? "true" : "false");
      button.closest("tr").classList.toggle("selected", mine);
    }
    history.replaceState(null, "", runHash(record.runId, row ? key : ""));
    if (focus) panel.querySelector("h2").focus({ preventScroll: true });
  }

  body.append(...record.trace.map((row) => traceRow(row, (ordinal) => choose(ordinal, true))));
  const heads = ["Step", "Key", "Kind", "Outcome", "Elapsed", "Model", "Tokens", "Error"];
  const trace =
    record.trace.length === 0
      ? h("p", { class: "empty" }, "This run recorded no steps.")
      : h("table", {}, h("caption", { class: "sr-only" }, "Trace"), h("thead", {}, h("tr", {}, ...heads.map((t) => h("th", { scope: "col" }, t)))), body);
  choose(route.step, false);
  return h(
    "section",
    {},
    runHead(record),
    h("div", { class: "io" }, jsonBlock("Arguments", record.arguments, record.argumentsTruncated), jsonBlock("Output", record.output, record.outputTruncated)),
    h("h2", {}, `Trace (${record.trace.length} ${record.trace.length === 1 ? "step" : "steps"})`),
    h("div", { class: "process-layout run-layout" }, trace, panel),
  );
}
