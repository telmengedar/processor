import { ApiError } from "./api.js";
import { conflictPanel } from "./conflictpanel.js";
import { changeSet, parseBody, parseMaxVisits, parseWhen, patchRow, shiftInvalid, stepSymbols, transitionRows, withBody, withField, withTransitions } from "./draftmodel.js";
import { changeCount, hasWork } from "./draftstore.js";
import { saveText } from "./download.js";
import { h, mount } from "./dom.js";
import { discardConfirm, findingsBlock, publishConfirm } from "./editparts.js";
import { editPanel, processFields } from "./editpanel.js";
import { editability, landedRevision, newDraft, publishFailure, revisionIds } from "./editmodel.js";
import { countText, countsOf, mapFindings } from "./findings.js";
import { renderGraph } from "./graph.js";
import { layout } from "./layout.js";
import { revisionLabel } from "./loopmodel.js";
import { reapply, settle } from "./merge.js";
import { buildModel } from "./model.js";
import { loopsUnavailable } from "./parts.js";
import { editHash, loopHash, processHash } from "./router.js";

const DEBOUNCE_MS = 800;
const STEP_TYPE = "process-step";

function defaultSchedule(run, ms) {
  const timer = setTimeout(run, ms);
  return () => clearTimeout(timer);
}

function refusal(loop, reason) {
  return h("section", { class: "notice", role: "status" }, h("h1", {}, loop.name || `Loop ${loop.id}`), h("h2", {}, "This loop cannot be edited"), h("p", {}, reason), h("p", {}, h("a", { href: loopHash(loop.id) }, "Back to the loop")));
}

function isKind(error, kind) {
  return error instanceof ApiError && error.kind === kind;
}

/**
 * The editor of a loop: its current revision as a draft with the graph, an editable detail panel, validation findings, publish and the three-way reapply after a conflict.
 * The view writes nothing to the location or history while it is built, also when its fetches resolve late; only the user's own actions do, and a publish answered after the user left clears the draft without navigating.
 * @param context The view dependencies.
 * @param context.client The API client.
 * @param context.fail Called with a failure that ends the view, such as a rejected token.
 * @param context.live Returns whether the view is still the one on screen; absent means always.
 * @param context.store The draft store of the tab.
 * @param context.title Sets the document title while this view is on screen.
 * @param context.schedule Runs a function after a delay and returns a function that cancels it; absent means a timer.
 * @param context.download Hands the user a file from a name and a text; absent means an object URL.
 * @param route The parsed route with the loop id and the symbol to select.
 */
export async function editorView(context, route) {
  const { client, fail, store } = context;
  const alive = context.live || (() => true);
  const schedule = context.schedule || defaultSchedule;
  const download = context.download || saveText;
  const setTitle = context.title || (() => {});

  let loop;
  try {
    loop = await client.loop(route.id);
  } catch (error) {
    if (isKind(error, "loops_unavailable")) return loopsUnavailable();
    throw error;
  }
  const loopId = loop.id;
  let draft = store.load(loopId);
  if (draft && !hasWork(draft)) draft = null;
  if (!draft) {
    const revision = await client.process(loop.current.id);
    const ability = editability(revision);
    if (!ability.allowed) return refusal(loop, ability.reason);
    draft = newDraft(loop, revision);
  }

  const state = { loop, generation: 0, validation: null, inFlight: 0, validateError: "", selected: route.select || "", busy: "", confirming: false, discarding: false, stale: draft.base.id !== loop.current.id, storageFailed: false, notice: null, failure: null, landed: null, json: "" };
  let cancelTimer = () => {};
  let drawn = null;
  let panel = null;

  const slots = { banners: h("div", { class: "banners" }), findings: h("div"), conflicts: h("div"), summary: h("div"), graph: h("div", { class: "graph-slot" }), fields: h("div"), panel: h("div"), list: h("div") };
  const noteInput = h("input", { type: "text", id: "draft-note", autocomplete: "off", oninput: () => { draft.note = noteInput.value; persist(); } });
  noteInput.value = draft.note;
  const root = h("section", { class: "editor" });

  const working = () => draft.working;
  const modelNow = () => buildModel({ blueprint: draft.working, provenance: {} });
  const mappedNow = () => mapFindings(state.validation ? state.validation.result : null, draft.working);
  const outdated = () => Boolean(state.validation) && state.validation.generation !== state.generation;
  const unresolved = () => draft.conflicts.filter((c) => !c.choice).length;
  const changesNow = () => changeSet(draft.base.blueprint, draft.working);
  const baseName = () => revisionLabel(state.loop, draft.base.id);
  const setHeld = () => state.busy !== "";

  function persist() {
    const ok = store.save(draft);
    if (state.storageFailed === !ok) return;
    state.storageFailed = !ok;
    drawBanners();
  }

  function countsMap() {
    const mapped = mappedNow();
    const result = new Map();
    for (const step of modelNow().steps) {
      const counts = countsOf(mapped, step.symbol);
      result.set(step.symbol, { ...counts, text: countText(counts) });
    }
    return result;
  }

  function publishBlock() {
    if (state.busy) return "A request is in flight.";
    if (state.stale) return "The loop moved on. Reapply your changes onto its current revision first.";
    if (state.landed) return "Your earlier publish probably landed. Discard this draft or check the loop first.";
    if (Object.keys(draft.invalid).length > 0) return "Fix the fields marked invalid first.";
    if (unresolved() > 0) return "Settle every clash first.";
    if (changesNow().length === 0) return "There is nothing to publish yet.";
    if (!state.validation || outdated()) return "Validate the current draft first.";
    if (!state.validation.result.valid) return "The draft is not valid.";
    return "";
  }

  function statusText() {
    if (state.busy === "publish") return "Publishing… waiting for the server. Your draft stays in this tab until it answers.";
    if (state.busy === "reapply") return "Reading the loop's new revision to reapply your changes…";
    if (state.busy === "reconcile") return "Checking whether your publish went through…";
    if (state.inFlight > 0) return "Validating…";
    if (Object.keys(draft.invalid).length > 0) return "Some fields hold text that is not valid yet, so the draft cannot be validated.";
    if (state.validateError) return state.validateError;
    if (!state.validation) return "Not validated yet.";
    if (outdated()) return "Out of date: validated again after your last change.";
    const { valid, lint, warnings } = state.validation.result;
    const extras = `${lint.length} ${lint.length === 1 ? "finding" : "findings"}, ${warnings.length} ${warnings.length === 1 ? "warning" : "warnings"}`;
    return valid ? `Valid. ${extras}.` : `Not valid: the loader rejects this draft. ${extras}.`;
  }

  async function runValidate() {
    cancelTimer();
    if (!alive() || Object.keys(draft.invalid).length > 0) return;
    const mine = state.generation;
    state.inFlight += 1;
    state.validateError = "";
    drawSummary();
    try {
      const result = await client.validate(draft.working);
      if (mine === state.generation) state.validation = { generation: mine, result };
    } catch (error) {
      if (isKind(error, "unauthorized")) {
        fail(error);
        return;
      }
      if (mine === state.generation) state.validateError = "The draft could not be validated. Check the connection and validate again.";
    } finally {
      state.inFlight -= 1;
    }
    drawFindings();
    drawSummary();
  }

  function queueValidate() {
    cancelTimer();
    cancelTimer = schedule(runValidate, DEBOUNCE_MS);
  }

  function bump() {
    state.generation += 1;
    state.failure = null;
    state.validateError = "";
    persist();
  }

  function change(next, redraw = {}) {
    draft.working = next;
    bump();
    queueValidate();
    if (redraw.graph) drawGraph();
    if (redraw.panel) drawPanel(redraw.focus);
    if (redraw.fields) drawFields();
    drawSummary();
    drawFindings(true);
  }

  function pendingChange() {
    bump();
    cancelTimer();
    drawSummary();
  }

  function kindOf(body) {
    return body && typeof body === "object" ? String(body.kind || "") : "";
  }

  const handlers = {
    select: (symbol) => choose(symbol, true),
    onBody(symbol, text) {
      const node = working().nodes.find((n) => n.symbol === symbol);
      const parsed = parseBody(node.body, text, node.type);
      const key = `body:${symbol}`;
      if (!parsed.ok) {
        draft.invalid[key] = text;
        pendingChange();
        return parsed.error;
      }
      delete draft.invalid[key];
      change(withBody(working(), symbol, parsed.body), { graph: node.type === STEP_TYPE && kindOf(parsed.body) !== kindOf(node.body) });
      return "";
    },
    onWhen(symbol, index, text) {
      const parsed = parseWhen(text);
      const key = `when:${symbol}:${index}`;
      if (!parsed.ok) {
        draft.invalid[key] = text;
        pendingChange();
        return parsed.error;
      }
      delete draft.invalid[key];
      const rows = transitionRows(working(), symbol);
      const clearsDefault = Boolean(parsed.when) && rows[index].default;
      change(withTransitions(working(), symbol, patchRow(rows, index, { when: parsed.when })), { graph: true, panel: clearsDefault, focus: `row-${index}-when` });
      return "";
    },
    onRow(symbol, index, patch, quiet) {
      const rows = transitionRows(working(), symbol);
      if (patch.default === true) delete draft.invalid[`when:${symbol}:${index}`];
      const focus = patch.to !== undefined ? `row-${index}-to` : `row-${index}-default`;
      change(withTransitions(working(), symbol, patchRow(rows, index, patch)), { graph: true, panel: !quiet, focus });
    },
    onAdd(symbol) {
      const rows = transitionRows(working(), symbol);
      const steps = stepSymbols(working());
      const to = steps.find((s) => s !== symbol) || steps[0];
      change(withTransitions(working(), symbol, [...rows, { to, name: "", when: null, default: false }]), { graph: true, panel: true, focus: `row-${rows.length}-to` });
    },
    onRemove(symbol, index) {
      const rows = transitionRows(working(), symbol);
      draft.invalid = shiftInvalid(draft.invalid, symbol, index);
      change(withTransitions(working(), symbol, rows.filter((_, i) => i !== index)), { graph: true, panel: true, focus: "add-row" });
    },
  };

  function onField(name, value) {
    if (name === "maxVisits") {
      const parsed = parseMaxVisits(value);
      if (!parsed.ok) {
        draft.invalid["field:maxVisits"] = value;
        pendingChange();
        return parsed.error;
      }
      delete draft.invalid["field:maxVisits"];
      change(withField(working(), "maxVisits", parsed.value));
      return "";
    }
    change(withField(working(), name, name === "exception" && value === "" ? undefined : value), { graph: true, panel: true });
    return "";
  }

  function usersOf(model, symbol) {
    const entry = model.bySymbol.get(symbol);
    if (!entry || entry.isStep) return [];
    return model.steps.filter((step) => [...step.prompts, ...step.tools, ...step.codes].includes(entry)).map((step) => step.symbol);
  }

  function drawGraph() {
    const model = modelNow();
    if (model.steps.length === 0) {
      drawn = null;
      mount(slots.graph, h("p", { class: "empty" }, "This process has no steps."));
      return;
    }
    drawn = renderGraph(model, layout(model), { onSelect: (symbol) => choose(symbol, true) });
    mount(slots.graph, drawn.element);
    drawn.setSelected(state.selected, usersOf(model, state.selected));
    drawn.setFindings(countsMap());
  }

  function drawPanel(focus) {
    const model = modelNow();
    const entry = model.bySymbol.get(state.selected);
    if (!entry) {
      panel = null;
      mount(slots.panel, h("div", { class: "panel" }, h("h2", { tabindex: "-1" }, "Details"), h("p", { class: "muted" }, "Select a step or member to edit its body, prompt template or transitions.")));
      return;
    }
    panel = editPanel({ entry, model, steps: stepSymbols(working()), rows: entry.isStep ? transitionRows(working(), entry.symbol) : [], mapped: mappedNow(), invalid: draft.invalid, disabled: setHeld(), handlers });
    mount(slots.panel, panel.element);
    if (focus) {
      const target = slots.panel.querySelectorAll(`[data-focus="${focus}"]`)[0];
      if (target) target.focus({ preventScroll: true });
    }
  }

  function drawFields() {
    mount(slots.fields, processFields({ blueprint: working(), steps: stepSymbols(working()), invalid: draft.invalid, disabled: setHeld(), onField }));
  }

  function drawList() {
    const model = modelNow();
    const mapped = mappedNow();
    const item = (entry) => {
      const marks = countText(countsOf(mapped, entry.symbol));
      return h("li", {}, h("button", { type: "button", "aria-pressed": entry.symbol === state.selected ? "true" : "false", "data-symbol": entry.symbol, onclick: () => choose(entry.symbol, true) }, `${entry.symbol}${entry.isStep ? ` (${entry.kind || "step"})` : ` (${entry.type.replace(/^process-/, "")})`}`, marks ? ` — ${marks}` : ""));
    };
    mount(slots.list, h("details", { class: "panel" }, h("summary", {}, `Step and member list (${model.steps.length} steps, ${model.members.length} members)`), h("h3", {}, "Steps"), h("ul", { class: "picker" }, ...model.steps.map(item)), h("h3", {}, "Members"), model.members.length === 0 ? h("p", { class: "muted" }, "None.") : h("ul", { class: "picker" }, ...model.members.map(item))));
  }

  function drawFindings(quiet) {
    const mapped = mappedNow();
    mount(slots.findings, findingsBlock({ mapped, outdated: outdated(), onSelect: (symbol) => choose(symbol, true, true) }));
    if (panel) panel.refreshFindings(mapped);
    if (drawn) drawn.setFindings(countsMap());
    if (!quiet) drawList();
  }

  function choose(symbol, user, focus) {
    const model = modelNow();
    state.selected = model.bySymbol.has(symbol) ? symbol : "";
    drawPanel();
    for (const button of slots.list.querySelectorAll("button")) if (button.dataset && button.dataset.symbol !== undefined) button.setAttribute("aria-pressed", button.dataset.symbol === state.selected ? "true" : "false");
    if (user) history.replaceState(null, "", editHash(loopId, state.selected));
    if (!drawn) return;
    drawn.setSelected(state.selected, usersOf(model, state.selected));
    const entry = model.bySymbol.get(state.selected);
    if (entry && entry.isStep) drawn.reveal(state.selected);
    if (focus && entry && entry.isStep) drawn.focusStep(state.selected);
    else if (focus && panel) panel.element.querySelector("h2").focus({ preventScroll: true });
  }

  function notice(text, tone, name) {
    return h("p", { class: `notice ${tone}`, role: tone === "bad" ? "alert" : "status", tabindex: "-1", "data-banner": name }, h("strong", {}, tone === "success" ? "Done. " : tone === "bad" ? "Problem. " : "Caution. "), text);
  }

  function drawBanners(focus) {
    const items = [];
    if (state.storageFailed) items.push(h("div", { class: "notice bad", role: "alert", "data-banner": "storage", tabindex: "-1" }, h("strong", {}, "Not saved. "), "This draft is kept only in this page; do not reload. ", h("button", { type: "button", onclick: () => saveDraft() }, "Download draft")));
    if (state.stale) {
      const text = state.stale === "unread" ? "The loop changed, but its new revision could not be read, so your changes were not reapplied. Your draft is kept." : `The loop moved on: your draft is based on ${baseName()}, which is no longer its current revision. Your draft is kept.`;
      items.push(h("div", { class: "notice caution", role: "status", "data-banner": "stale", tabindex: "-1" }, h("strong", {}, "Caution. "), text, " ", h("button", { type: "button", disabled: setHeld(), onclick: () => reapplyOnto() }, "Reapply my changes onto the current revision")));
    }
    if (state.landed) items.push(h("div", { class: "notice caution", role: "status", "data-banner": "landed", tabindex: "-1" }, h("strong", {}, "Caution. "), `Your publish probably landed as ${state.landed.name || `revision ${state.landed.revision}`}. `, h("a", { href: processHash(state.landed.revision) }, "View it as a graph"), ". Your draft is kept until you discard it."));
    else if (draft.outcomeUnknown) items.push(h("div", { class: "notice bad", role: "alert", "data-banner": "unknown", tabindex: "-1" }, h("strong", {}, "Outcome unknown. "), "The answer to your publish was lost and the loop shows no new revision yet. Your draft is kept. ", h("button", { type: "button", disabled: setHeld(), onclick: () => reconcile() }, "Check again")));
    if (state.failure) items.push(h("div", { class: "notice bad", role: "alert", "data-banner": "failure", tabindex: "-1" }, h("strong", {}, "Problem. "), state.failure.text, state.failure.allocated.length > 0 ? ` Node ids left behind for the owner to clean up: ${state.failure.allocated.join(", ")}.` : ""));
    if (state.notice) items.push(notice(state.notice.text, state.notice.tone, "notice"));
    mount(slots.banners, ...items);
    if (focus) {
      const target = slots.banners.querySelectorAll(`[data-banner="${focus}"]`)[0];
      if (target) target.focus({ preventScroll: true });
    }
  }

  function drawConflicts() {
    mount(slots.conflicts, draft.conflicts.length > 0 ? conflictPanel({ conflicts: draft.conflicts, disabled: setHeld(), onChoose: onChoose }) : null);
  }

  function drawSummary(focus) {
    const changes = changesNow();
    const block = publishBlock();
    const pending = Object.keys(draft.invalid).length;
    const confirm = state.confirming ? publishConfirm({ changes, warnings: state.validation ? state.validation.result.warnings : [], baseName: baseName(), busy: setHeld(), onConfirm: () => doPublish(), onCancel: () => closeConfirm() }) : null;
    const discard = state.discarding ? discardConfirm({ count: changeCount(draft), onConfirm: () => doDiscard(), onCancel: () => closeDiscard() }) : null;
    const publish = h("button", { type: "button", class: "primary", id: "publish", disabled: block !== "", "aria-describedby": "publish-reason", onclick: () => openConfirm() }, "Publish…");
    mount(
      slots.summary,
      h("p", { class: "validation-status", role: "status", "aria-live": "polite" }, statusText()),
      h("details", { class: "change-details" }, h("summary", {}, `Your changes (${changes.length + pending})`), changes.length + pending === 0 ? h("p", { class: "muted" }, "No changes yet.") : h("ul", { class: "change-list" }, ...changes.map((c) => h("li", {}, `${c.label} ${c.change}`)), pending > 0 ? h("li", {}, `${pending} ${pending === 1 ? "field holds" : "fields hold"} text that is not valid yet`) : null)),
      confirm ? confirm.element : discard ? discard.element : h("div", { class: "actions" }, h("button", { type: "button", id: "validate", disabled: setHeld() || pending > 0, onclick: () => runValidate() }, "Validate"), publish, h("button", { type: "button", disabled: setHeld(), onclick: () => { state.discarding = true; drawSummary("discard"); } }, "Discard draft"), h("button", { type: "button", onclick: () => saveDraft() }, "Download draft")),
      h("p", { class: "muted", id: "publish-reason" }, block && !state.confirming ? `Publish is held: ${block}` : ""),
      state.json ? h("div", {}, h("p", { class: "muted" }, "Your browser did not offer the file. Copy this JSON instead."), h("textarea", { class: "body-edit", readonly: true, rows: "10", "aria-label": "Draft JSON", "data-json": "1" })) : null,
    );
    if (state.json) slots.summary.querySelectorAll('[data-json="1"]')[0].value = state.json;
    if (focus === "confirm" && confirm) confirm.cancel.focus({ preventScroll: true });
    if (focus === "discard" && discard) discard.keep.focus({ preventScroll: true });
    if (focus === "publish") publish.focus({ preventScroll: true });
  }

  function openConfirm() {
    if (publishBlock() !== "") return;
    state.confirming = true;
    drawSummary("confirm");
  }

  function closeConfirm() {
    if (setHeld()) return;
    state.confirming = false;
    drawSummary("publish");
  }

  function closeDiscard() {
    state.discarding = false;
    drawSummary();
  }

  function saveDraft() {
    try {
      download(`loop-${loopId}-draft.json`, JSON.stringify(draft.working, null, 2));
      state.json = "";
    } catch {
      state.json = JSON.stringify(draft.working, null, 2);
    }
    drawSummary();
  }

  function onChoose(conflict, which) {
    if (setHeld()) return;
    conflict.choice = which;
    draft.working = settle(draft.working, conflict, which);
    bump();
    queueValidate();
    drawGraph();
    drawPanel();
    drawFields();
    drawConflicts();
    drawSummary();
    drawFindings(true);
  }

  function doDiscard() {
    store.clear(loopId);
    state.discarding = false;
    if (alive()) window.location.hash = loopHash(loopId);
  }

  async function doPublish() {
    if (setHeld() || publishBlock() !== "") return;
    state.busy = "publish";
    state.confirming = false;
    state.failure = null;
    const sent = draft;
    const attemptedAt = new Date().toISOString();
    draw();
    try {
      await client.publish(loopId, { baseRevision: sent.base.id, blueprint: sent.working, note: sent.note });
      store.clear(loopId);
      state.busy = "";
      if (alive()) window.location.hash = loopHash(loopId);
    } catch (error) {
      state.busy = "";
      await publishFailed(error, attemptedAt);
    }
  }

  async function publishFailed(error, attemptedAt) {
    if (isKind(error, "unauthorized")) {
      fail(error);
      return;
    }
    if (!alive()) return;
    if (isKind(error, "conflict")) {
      state.stale = "moved";
      state.notice = null;
      await reapplyOnto();
      return;
    }
    if (isKind(error, "invalid_draft") && error.body) {
      state.validation = { generation: state.generation, result: { valid: false, lint: error.body.lint || [], warnings: error.body.warnings || [], error: error.body.error } };
      state.failure = { text: "The server refused the draft as not valid. The findings are shown below; your draft is kept.", allocated: [] };
    } else if (isKind(error, "network") || (error instanceof ApiError && error.status === 0)) {
      draft.outcomeUnknown = { at: attemptedAt };
      persist();
      state.failure = null;
      draw();
      await reconcile();
      return;
    } else {
      state.failure = error instanceof ApiError ? publishFailure(error) : { text: "Unexpected failure. Your draft is kept.", allocated: [] };
    }
    draw("failure");
  }

  async function reconcile() {
    if (setHeld()) return;
    state.busy = "reconcile";
    draw();
    try {
      const fresh = await client.loop(loopId);
      const landed = landedRevision(fresh, draft);
      state.loop = fresh;
      state.landed = landed;
      if (!landed && fresh.current.id !== draft.base.id) state.stale = "moved";
    } catch (error) {
      if (isKind(error, "unauthorized")) {
        state.busy = "";
        fail(error);
        return;
      }
    }
    state.busy = "";
    draw(state.landed ? "landed" : "unknown");
  }

  async function reapplyOnto() {
    if (state.busy === "reapply") return;
    state.busy = "reapply";
    draw();
    try {
      const fresh = await client.loop(loopId);
      const revision = await client.process(fresh.current.id);
      if (!alive()) {
        state.busy = "";
        return;
      }
      const ability = editability(revision);
      if (!ability.allowed) {
        state.busy = "";
        state.stale = "moved";
        state.failure = { text: `The new current revision cannot be edited: ${ability.reason} Your draft is kept; download it if you want to keep the work.`, allocated: [] };
        draw("failure");
        return;
      }
      const { merged, conflicts } = reapply(draft.base.blueprint, draft.working, revision.blueprint, draft.conflicts.filter((c) => !c.choice));
      draft = { ...draft, loopName: fresh.name || draft.loopName, base: { id: fresh.current.id, name: revision.process.name || "", hash: revision.process.hash || "", blueprint: JSON.parse(JSON.stringify(revision.blueprint)) }, working: merged, conflicts, known: revisionIds(fresh), outcomeUnknown: null };
      state.loop = fresh;
      state.stale = null;
      state.landed = null;
      state.failure = null;
      state.validation = null;
      state.generation += 1;
      persist();
      const name = revisionLabel(fresh, fresh.current.id);
      state.notice = conflicts.length > 0 ? { tone: "caution", text: `Your changes were reapplied on ${name}. ${conflicts.length} ${conflicts.length === 1 ? "change clashes" : "changes clash"} with it and ${conflicts.length === 1 ? "needs" : "need"} your choice. Nothing was published.` } : { tone: "success", text: `Your changes were reapplied on ${name}. Nothing was published; validate, then publish.` };
      state.busy = "";
      draw(conflicts.length > 0 ? "conflicts" : "notice");
      queueValidate();
    } catch (error) {
      state.busy = "";
      if (isKind(error, "unauthorized")) {
        fail(error);
        return;
      }
      state.stale = "unread";
      draw("stale");
    }
  }

  function draw(focus) {
    drawBanners(focus === "conflicts" ? "" : focus);
    drawFindings();
    drawConflicts();
    drawFields();
    drawGraph();
    drawPanel();
    drawSummary();
    if (focus === "conflicts") {
      const title = slots.conflicts.querySelectorAll("h2")[0];
      if (title) title.focus({ preventScroll: true });
    }
  }

  setTitle(`Editing ${loop.name || `loop ${loop.id}`} · Processor`);
  root.append(
    h("header", { class: "proc-head" }, h("div", { class: "title-row" }, h("h1", {}, `Editing ${loop.name || `Loop ${loop.id}`}`), h("span", { class: "badge" }, `draft based on ${baseName()}`)), h("p", { class: "muted" }, "The draft is kept in this tab. The server is the only judge: validate before you publish. ", h("a", { href: loopHash(loopId) }, "Back to the loop"))),
    slots.banners,
    slots.findings,
    slots.conflicts,
    h("div", { class: "draft-bar" }, slots.summary, h("div", { class: "note-row" }, h("label", { for: "draft-note", class: "note-label" }, "Note on the new revision"), noteInput)),
    h("div", { class: "process-layout" }, slots.graph, h("div", {}, slots.fields, slots.panel, slots.list)),
  );
  draw();
  if (state.selected) choose(state.selected, false);
  if (draft.outcomeUnknown) void reconcile();
  void runValidate();
  return root;
}
