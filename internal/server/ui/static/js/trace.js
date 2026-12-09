import { h } from "./dom.js";
import { edgeText, formatElapsed, shortHash } from "./format.js";
import { badge, definition } from "./parts.js";
import { admissionSummary, cutFirst, ordinalWord, toolLabel, usageText } from "./runmodel.js";

function simpleTable(heads, rows) {
  return h("table", {}, h("thead", {}, h("tr", {}, ...heads.map((t) => h("th", { scope: "col" }, t)))), h("tbody", {}, ...rows));
}

function nextText(next) {
  if (!next) return "end of run";
  return next.loopBack ? `↩ loop back to ${next.key}` : `→ ${next.key}`;
}

/**
 * One row of the trace table; the whole row selects, and its last columns say where the run went next.
 * @param row The trace row.
 * @param story The derived visit and next step of this row.
 * @param select Called with the row's ordinal and the focus action when the row is chosen.
 */
export function traceRow(row, story, select) {
  return h(
    "tr",
    { "data-ordinal": String(row.ordinal), class: story.next && story.next.loopBack ? "loopback" : "", onclick: () => select(row.ordinal, "row") },
    h("td", { class: "num" }, h("button", { type: "button", "aria-pressed": "false", "aria-label": `Step ${row.ordinal}, ${row.key}` }, String(row.ordinal))),
    h("td", {}, row.key, story.visits > 1 ? h("span", { class: "visit" }, `${ordinalWord(story.visit)} visit`) : null, row.exception ? badge("exception", "bad lead") : null, row.error ? badge("failed", "bad lead row-failed") : null),
    h("td", {}, row.kind),
    h("td", {}, h("span", { class: row.error ? "mismatch" : "" }, row.outcome), row.error ? h("code", { class: "lead" }, row.error.code) : null),
    h("td", { class: "num" }, formatElapsed(row.elapsedMs)),
    h("td", {}, nextText(story.next)),
    h("td", {}, [row.model, usageText(row)].filter(Boolean).join(" · ")),
  );
}

function admissions(row) {
  if (row.context.length === 0) return h("p", { class: "muted" }, "No context admissions were recorded for this step.");
  const summary = admissionSummary(row.context);
  return h(
    "div",
    {},
    h("p", { class: "summary" }, h("b", {}, summary.text)),
    simpleTable(
      ["Key", "Node", "Admission"],
      cutFirst(row.context).map((a) => h("tr", {}, h("td", {}, a.key), h("td", { class: "num" }, a.node ? String(a.node) : ""), h("td", {}, a.included ? badge("included", "ok") : badge("cut", "bad")))),
    ),
  );
}

function hashes(row) {
  return h(
    "details",
    {},
    h("summary", {}, "Hashes"),
    definition(["Hash", row.hash], ["Input hash", row.inputHash], ["Template hash", row.templateHash], ["Transport hash", row.transportHash], ...row.context.map((a) => [`Context ${a.key}`, a.hash])),
  );
}

function navigation(index, count, trace, go) {
  const move = (offset, action) => () => go(trace[index + offset].ordinal, action);
  return h(
    "div",
    { class: "step-nav" },
    h("button", { type: "button", "data-action": "prev", disabled: index <= 0, onclick: move(-1, "prev") }, "Previous"),
    h("span", { class: "muted" }, `${index + 1} of ${count}`),
    h("button", { type: "button", "data-action": "next", disabled: index >= count - 1, onclick: move(1, "next") }, "Next"),
  );
}

function edgeBlock(row, story, go) {
  if (!row.edge) return h("p", { class: "muted" }, "No edge was taken from this step.");
  const name = story.next.known ? story.next.label : story.next.key;
  const label = story.next.loopBack ? `↩ loop back to ${name}` : `→ ${name}`;
  const target = story.next.ordinal === null ? h("span", {}, label) : h("button", { type: "button", class: "link", "data-action": "edge", onclick: () => go(story.next.ordinal, "edge") }, label);
  return h("p", {}, edgeText(row.edge), " ", target);
}

/**
 * The step panel: outcome, edge taken, offered tools and the context summary first, hashes last behind a disclosure.
 * @param context The panel inputs.
 * @param context.record The run record with its normalised trace.
 * @param context.row The selected trace row, or undefined for none.
 * @param context.stories The derived stories of all trace rows.
 * @param context.names The tool id to name map of the run's process.
 * @param context.go Called with an ordinal and a focus action to select another row.
 */
export function stepPanel({ record, row, stories, names, go }) {
  if (!row) return h("div", { class: "panel" }, h("h2", { tabindex: "-1" }, "Step"), h("p", { class: "muted" }, "Select a trace row, or press the Down arrow in the trace, to see its outcome, the edge taken, the offered tools and the context admissions."));
  const index = record.trace.indexOf(row);
  const story = stories[index];
  const parts = [
    h("div", { class: "step-head" }, h("h2", { tabindex: "-1" }, `${row.ordinal}. ${row.key}`), story.visits > 1 ? h("span", { class: "visit" }, `${ordinalWord(story.visit)} visit`) : null, navigation(index, record.trace.length, record.trace, go)),
    definition(["Outcome", row.error ? `${row.outcome} · ${row.error.code}` : row.outcome], ["Kind", row.kind], ["Elapsed", formatElapsed(row.elapsedMs)], row.exception ? ["Role", "exception handler"] : null),
  ];
  if (row.error) parts.push(h("p", { class: "mismatch" }, h("code", {}, row.error.code), " ", row.error.message));
  parts.push(h("h3", {}, "Edge taken"), edgeBlock(row, story, go));
  parts.push(h("h3", {}, "Offered tools"), row.offered.length === 0 ? h("p", { class: "muted" }, "None offered.") : h("p", {}, row.offered.map((id) => toolLabel(names, id)).join(", ")));
  parts.push(h("h3", {}, "Context admissions"), admissions(row));
  parts.push(definition(["Model", row.model], ["Model source", row.modelSource], ["Provider", row.provider ? `${row.provider.adapter} · ${row.provider.endpoint}` : ""], ["Tokens", usageText(row)]));
  if (row.script && row.script.length > 0) {
    parts.push(h("h3", {}, "Script phases"), simpleTable(["Phase", "Outcome", "Elapsed", "Hash"], row.script.map((p) => h("tr", {}, h("td", {}, p.phase), h("td", {}, p.outcome), h("td", { class: "num" }, formatElapsed(p.elapsedMs)), h("td", { class: "num", title: p.hash }, shortHash(p.hash))))));
  }
  if (row.receipts && row.receipts.length > 0) {
    parts.push(h("h3", {}, "Memory receipts"), simpleTable(["Operation", "Node", "Visit", "Content hash"], row.receipts.map((r) => h("tr", {}, h("td", {}, r.operation), h("td", { class: "num" }, String(r.nodeId)), h("td", { class: "num" }, String(r.visit)), h("td", { class: "num", title: r.contentHash }, shortHash(r.contentHash))))));
  }
  if (row.repair) parts.push(h("h3", {}, "Memory repair"), definition(["State", row.repair.state], ["Node", row.repair.nodeId ? String(row.repair.nodeId) : ""], ["Content hash", row.repair.contentHash], ["Confirmed", row.repair.confirmed ? "yes" : "no"]));
  parts.push(hashes(row));
  return h("div", { class: "panel", "aria-live": "polite" }, ...parts);
}
