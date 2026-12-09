import { ApiError, describe } from "./api.js";
import { h } from "./dom.js";
import { formatElapsed, formatTime, shortHash } from "./format.js";
import { buildOverlay, overlayVerdict } from "./overlay.js";
import { overlayInfo, overlayNotice, takenDetails } from "./overlaypane.js";
import { runHash, runsHash } from "./router.js";
import { normaliseRun } from "./runmodel.js";

const LISTED = 20;

function optionText(run, revisionHash) {
  const changed = run.process.hash !== revisionHash ? " · revision changed" : "";
  return `${formatTime(run.startedAt)} · ${run.status || "unknown"} · ${formatElapsed(run.elapsedMs)}${changed}`;
}

function failureText(error) {
  return error instanceof ApiError ? describe(error, "run").message : "The run could not be read.";
}

/**
 * The control that lays a recorded run of this process over its graph: lists the latest runs, reads the chosen one, checks its hash against the revision and reports the overlay or the reason for none. Answers that arrive after a newer choice or after the view is gone are discarded.
 * @param input The picker inputs.
 * @param input.client The API client.
 * @param input.revision The revision read of the process.
 * @param input.model The step graph model.
 * @param input.placed The layout result.
 * @param input.alive Returns whether the view that owns the picker is still the one on screen.
 * @param input.initial The run id named by the address, empty for none.
 * @param input.onChange Called with the chosen run and its overlay, or null for none, and whether the choice came from the user.
 */
export async function runPicker({ client, revision, model, placed, alive, initial, onChange }) {
  let ticket = 0;
  let listed = [];
  let unavailable = "";
  try {
    listed = (await client.runs({ process: revision.process.id, count: LISTED })).runs;
  } catch (error) {
    unavailable = error instanceof ApiError && error.kind === "runs_unavailable" ? "Run recording is not configured on this instance, so no run can be shown on the graph." : "The runs of this process could not be listed.";
  }
  const select = h("select", { id: "overlay-run", "aria-label": "Run to show on the graph" }, h("option", { value: "" }, "No run"));
  const report = h("div", { class: "overlay-report", "aria-live": "polite" });
  const known = new Set();
  const addOption = (value, text) => {
    known.add(value);
    select.append(h("option", { value }, text));
  };
  for (const run of listed) addOption(run.runId, optionText(run, revision.process.hash));

  async function show(runId, byUser) {
    ticket += 1;
    const mine = ticket;
    report.replaceChildren();
    if (!runId) {
      onChange(null, null, byUser);
      return;
    }
    report.append(h("p", { class: "muted" }, "Reading the run…"));
    let record;
    try {
      record = normaliseRun(await client.run(runId));
    } catch (error) {
      if (!alive() || mine !== ticket) return;
      select.value = "";
      report.replaceChildren(h("div", { class: "notice", role: "status" }, h("h3", {}, "The run cannot be shown"), h("p", {}, failureText(error))));
      onChange(null, null, byUser);
      return;
    }
    if (!alive() || mine !== ticket) return;
    if (!known.has(runId)) addOption(runId, `${formatTime(record.startedAt)} · ${record.status || "unknown"} · ${formatElapsed(record.elapsedMs)}${record.process.hash !== revision.process.hash ? " · revision changed" : ""}`);
    select.value = runId;
    const verdict = overlayVerdict({ revision, failure: null, record });
    const overlay = verdict.ok ? buildOverlay(model, record) : verdict;
    const link = h("p", {}, "Run ", h("code", {}, shortHash(record.runId, 8)), ", ", record.status || "unknown", " · ", h("a", { href: runHash(record.runId) }, "Open its trace"));
    report.replaceChildren(link, ...(overlay.ok ? [overlayInfo(model, placed, overlay), takenDetails(model, placed, overlay)] : [overlayNotice(overlay)]));
    onChange(record, overlay.ok ? overlay : null, byUser);
  }

  select.addEventListener("change", () => show(select.value, true));
  if (initial) await show(initial, false);
  const pickable = !unavailable || Boolean(initial);
  const label = h("label", { class: "run-pick" }, "Show a run on this graph ", select);
  return { element: h("div", { class: "overlay-box" }, unavailable ? h("p", { class: "muted" }, unavailable) : null, pickable ? label : null, pickable ? h("span", { class: "muted" }, ` Latest ${LISTED} runs. `, h("a", { href: runsHash(revision.process.id) }, "All runs of this process")) : null, report) };
}
