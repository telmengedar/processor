import { echoBlueprint, newCreationId } from "./createmodel.js";
import { stepControls } from "./stepcontrols.js";
import { ApiError } from "./api.js";
import { conflictPanel, proposalOf } from "./conflictpanel.js";
import { INTERFACE_TEXT, changeSet, cloneBlueprint, declKey, declNodeKey, declarationEntries, editedSymbols, fieldId, fieldKey, interfaceChanged, parseBody, parseDeclName, parseFieldText, parseMaxVisits, parseName, parseWhen, patchRow, rowKeys, shiftDecl, shiftInvalid, stepSymbols, transitionRows, unshiftDecl, sameValue, withBody, withBodyField, withDeclarations, withField, withRestoredField, withMode, withTransitions } from "./draftmodel.js";
import { dropParts, entriesOf, mapOf, partId, partKey, shiftParts, starterOf, unshiftParts, whenParts } from "./shapemodel.js";
import { changeCount, hasWork } from "./draftstore.js";
import { saveText } from "./download.js";
import { h, mount } from "./dom.js";
import { discardConfirm, findingsBlock, publishConfirm } from "./editparts.js";
import { createModeStore } from "./editmode.js";
import { declarationsNeedAttention, declarationsPanel, declarationsSummary } from "./declforms.js";
import { editPanel, processFields } from "./editpanel.js";
import { editability, landedRevision, newDraft, publishFailure, revisionIds } from "./editmodel.js";
import { countText, countsOf, mapFindings } from "./findings.js";
import { renderGraph } from "./graph.js";
import { layout } from "./layout.js";
import { revisionLabel } from "./loopmodel.js";
import { currentOf, reapply, settle } from "./merge.js";
import { buildModel } from "./model.js";
import { badge, loopsUnavailable } from "./parts.js";
import { editHash, loopHash, processHash } from "./router.js";
import { NODE_REF, dataMembersOf, declarationTypesOf, defaultDeclarationType, fieldFacts, toolFacts } from "./rules.js";

const DEBOUNCE_MS = 800;
const STEP_TYPE = "process-step";
const INVALID_REASON = "Fix the fields marked invalid first.";
const EMPTY_REASON = "Fill in or remove the empty fields first.";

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
 * @param context.flash Carries a message to the loop page the user lands on after a publish; absent means none.
 * @param context.now Returns the current time as a Date; absent means the clock.
 * @param context.mode The store of how steps and tools are edited, form or JSON, kept per tab; absent means one that forgets on reload.
 * @param route The parsed route with the loop id and the symbol to select.
 */
export async function editorView(context, route) {
  const { client, fail, store } = context;
  const alive = context.live || (() => true);
  const schedule = context.schedule || defaultSchedule;
  const download = context.download || saveText;
  const setTitle = context.title || (() => {});
  const now = context.now || (() => new Date());
  const modeStore = context.mode || createModeStore(null);

  const creating = route.name === "create";
  let loop;
  try {
    loop = creating ? { id: 0, name: "New process", current: { id: 0 }, history: [] } : await client.loop(route.id);
  } catch (error) {
    if (isKind(error, "loops_unavailable")) return loopsUnavailable();
    throw error;
  }
  const loopId = loop.id;
  const catalogue = await client.catalogue();
  const limits = { low: 1, byDefault: catalogue.defaults.maxVisits };
  let draft = store.load(loopId);
  if (draft && !hasWork(draft)) draft = null;
  const recoveredNew = creating && Boolean(draft);
  if (!draft) {
    const revision = creating ? { process: { id: 0, name: "New process", hash: "" }, integrity: { status: "loadable" }, blueprint: echoBlueprint() } : await client.process(loop.current.id);
    const ability = editability(revision);
    if (!ability.allowed) return refusal(loop, ability.reason);
    draft = newDraft(loop, revision);
    if (creating) { draft.creationId = newCreationId(); draft.newProcess = true; draft.processName = ""; draft.description = ""; store.save(draft); }
  }

  const creationId = creating ? draft.creationId : null;
  const ownsCreation = (stored) => !creating || Boolean(stored && creationId && stored.creationId === creationId);

  const state = { loop, generation: 0, validation: null, inFlight: 0, validateError: "", selected: route.select || (creating ? draft.working.entry : ""), busy: "", confirming: false, discarding: false, stale: draft.base.id !== loop.current.id, storageFailed: false, notice: recoveredNew ? { text: "Recovered new-process draft. Continue editing or explicitly discard it.", tone: "caution" } : null, failure: null, landed: null, check: null, json: "", removed: null, removedDecls: { inputs: new Map(), outputs: new Map() }, declOpen: false, fieldJson: new Set(), rowsGone: new Map(), shapeMemory: new Map(), goneCount: 0 };
  let cancelTimer = () => {};
  let drawn = null;
  let panel = null;
  let shownNotice = "";
  let heldShown = false;

  const slots = { header: h("header", { class: "proc-head" }), banners: h("div", { class: "banners" }), findings: h("div"), conflicts: h("div"), summary: h("div"), changes: h("div"), graph: h("div", { class: "graph-slot" }), fields: h("div"), panel: h("div"), list: h("div") };
  const noteInput = h("input", { type: "text", id: "draft-note", autocomplete: "off", oninput: () => { draft.note = noteInput.value; persist(); } });
  noteInput.value = draft.note;
  const root = h("section", { class: "editor" });
  const nameInput = h("input", { id: "process-name", type: "text", required: true, autocomplete: "off", oninput: () => { draft.processName = nameInput.value; draft.working.name = nameInput.value.trim() || "New process"; bump(); queueValidate(); drawSummary(); } });
  nameInput.value = draft.processName || "";
  const descriptionInput = h("textarea", { id: "process-description", rows: "2", oninput: () => { draft.description = descriptionInput.value; persist(); } });
  descriptionInput.value = draft.description || "";

  const working = () => draft.working;
  const modelNow = () => buildModel({ blueprint: draft.working, provenance: {} });
  const editedNow = () => editedSymbols(changesNow());
  const graphEditedNow = () => {
    const model = modelNow();
    const symbols = editedNow();
    for (const symbol of [...symbols]) for (const user of usersOf(model, symbol)) symbols.add(user);
    return symbols;
  };
  const mappedNow = () => mapFindings(state.validation ? state.validation.result : null, draft.working);
  const outdated = () => Boolean(state.validation) && state.validation.generation !== state.generation;
  const unresolved = () => draft.conflicts.filter((c) => !c.choice).length;
  const changesNow = () => changeSet(draft.base.blueprint, draft.working);
  const baseName = () => revisionLabel(state.loop, draft.base.id);
  const setHeld = () => state.busy !== "";
  const pendingNow = () => Object.keys(draft.invalid).length > 0;
  const byId = (id) => root.querySelectorAll(`[id="${id}"]`)[0];

  function persist() {
    if (creating) {
      const stored = store.load(loopId);
      if (!ownsCreation(stored)) return;
      draft.outcomeUnknown ||= stored.outcomeUnknown || null;
    }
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
    if (creating) {
      const stored = store.load(loopId);
      if (!ownsCreation(stored)) return "This local draft was discarded or replaced. Open Create to continue its current draft.";
      draft.outcomeUnknown ||= stored.outcomeUnknown || null;
    }
    if (state.busy) return "A request is in flight.";
    if (creating && !draft.processName?.trim()) return "Enter a process name.";
    if (creating && draft.outcomeUnknown) return "Save outcome unknown — inspect the server before explicitly discarding this draft. It will not be replayed.";
    if (state.stale) return "The loop moved on. Reapply your changes onto its current revision first.";
    if (state.landed) return "Your earlier publish probably landed. Discard this draft or check the loop first.";
    if (pendingNow()) return onlyEmptyFields() ? EMPTY_REASON : INVALID_REASON;
    if (unresolved() > 0) return "Settle every clash first.";
    if (!creating && changesNow().length === 0) return "There is nothing to publish yet.";
    if (!state.validation || outdated()) return "Validate the current draft first.";
    if (!state.validation.result.valid) return "The draft is not valid.";
    return "";
  }

  function onlyEmptyFields() {
    return Object.entries(draft.invalid).every(([key, text]) => (key.startsWith("nodefield:") || key.startsWith("part:") || key.startsWith("decl:") || key.startsWith("declnode:")) && text.trim() === "");
  }

  function statusText() {
    if (state.busy === "publish") return "Publishing… waiting for the server. Your draft stays in this tab until it answers.";
    if (state.busy === "reapply") return "Reading the loop's new revision to reapply your changes…";
    if (state.busy === "reconcile") return "Checking whether your publish went through…";
    if (state.inFlight > 0) return "Validating…";
    if (Object.keys(draft.invalid).length > 0) return onlyEmptyFields() ? "Some new fields are still empty, so the draft cannot be validated." : "Some fields hold text that is not valid yet, so the draft cannot be validated.";
    if (state.validateError) return state.validateError;
    if (!state.validation) return "Not validated yet.";
    if (outdated()) return "Checking your latest change…";
    const { valid, lint, warnings, error } = state.validation.result;
    const extras = `${lint.length} ${lint.length === 1 ? "finding" : "findings"}, ${warnings.length} ${warnings.length === 1 ? "warning" : "warnings"}`;
    if (valid) return `Valid. ${extras}.`;
    if (lint.length === 0 && error) return `Not valid: the server rejects this draft (${error.message}).`;
    return `Not valid: the server rejects this draft. ${extras}.`;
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

  function holdEmptyNodeTypes() {
    for (const map of ["inputs", "outputs"]) {
      declarationEntries(working(), map).forEach(([, declaration], index) => {
        const key = declNodeKey(map, index);
        const { type, nodeType } = declBody(declaration);
        if (type !== NODE_REF || (typeof nodeType === "string" && nodeType.trim() !== "")) delete draft.invalid[key];
        else if (draft.invalid[key] === undefined) draft.invalid[key] = "";
      });
    }
  }

  function bump() {
    holdEmptyNodeTypes();
    const summary = slots.fields.querySelectorAll('[id="decl-summary"]')[0];
    if (summary) summary.textContent = declarationsSummary(working(), draft.invalid);
    state.generation += 1;
    state.failure = null;
    state.validateError = "";
    persist();
    if (panel) panel.refreshHold(draft.invalid);
    if (state.stale || (state.notice && noticeSignature(state.notice) !== shownNotice)) drawBanners();
  }

  function change(next, redraw = {}) {
    for (const conflict of draft.conflicts) if (!conflict.choice && !sameValue(currentOf(draft.working, conflict), currentOf(next, conflict))) conflict.touched = true;
    draft.working = next;
    bump();
    queueValidate();
    if (redraw.graph) drawGraph();
    else if (drawn) drawn.setEdited(graphEditedNow());
    if (redraw.panel) drawPanel(redraw.focus);
    if (redraw.fields) drawFields(redraw.focus);
    if (draft.conflicts.length > 0) drawConflicts();
    drawSummary();
    drawFindings(true);
    if (redraw.graph || redraw.panel) drawList();
  }

  function pendingChange() {
    bump();
    cancelTimer();
    if (draft.conflicts.length > 0 && pendingNow() !== heldShown) drawConflicts();
    drawSummary();
  }

  function kindOf(body) {
    return body && typeof body === "object" ? String(body.kind || "") : "";
  }

  function forgetMemory(symbol, field) {
    for (const key of [...state.shapeMemory.keys()]) if (key.startsWith(`${symbol}:${field}:`)) state.shapeMemory.delete(key);
  }

  function forgetRows(symbol, field) {
    state.rowsGone.delete(`${symbol}:${field}`);
    forgetMemory(symbol, field);
  }

  const handlers = {
    select: (symbol) => choose(symbol, true, "panel"),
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
      change(withTransitions(working(), symbol, patchRow(transitionRows(working(), symbol), index, { when: parsed.when })), { graph: true });
      return "";
    },
    onName(symbol, index, text) {
      const parsed = parseName(text);
      const key = `name:${symbol}:${index}`;
      if (!parsed.ok) {
        draft.invalid[key] = text;
        pendingChange();
        return parsed.error;
      }
      delete draft.invalid[key];
      change(withTransitions(working(), symbol, patchRow(transitionRows(working(), symbol), index, { name: parsed.name })), { graph: true });
      return "";
    },
    onRow(symbol, index, patch) {
      const rows = transitionRows(working(), symbol);
      if (patch.mode === undefined) {
        change(withTransitions(working(), symbol, patchRow(rows, index, patch)), { graph: true });
        return;
      }
      delete draft.invalid[`when:${symbol}:${index}`];
      delete draft.invalid[`name:${symbol}:${index}`];
      delete draft.invalid[`whenvalue:${symbol}:${index}`];
      const next = withMode(rows, index, patch.mode);
      if (patch.mode === "when" && !next[index].when) draft.invalid[`when:${symbol}:${index}`] = "";
      if (patch.mode === "name" && !next[index].name) draft.invalid[`name:${symbol}:${index}`] = "";
      change(withTransitions(working(), symbol, next), { graph: true, panel: true, focus: `row-${index}-mode` });
    },
    toClash,
    onAdd(symbol) {
      const rows = transitionRows(working(), symbol);
      const steps = stepSymbols(working());
      const to = steps.find((s) => s !== symbol);
      const index = rows.length;
      const first = rows.some((row) => row.default) ? (hasCode(symbol) ? "name" : "when") : "default";
      if (first !== "default") draft.invalid[`${first}:${symbol}:${index}`] = "";
      change(withTransitions(working(), symbol, [...rows, { to, name: "", when: null, default: first === "default" }]), { graph: true, panel: true, focus: `row-${index}-to` });
    },
    onRemove(symbol, index) {
      const rows = transitionRows(working(), symbol);
      draft.invalid = shiftInvalid(draft.invalid, symbol, index);
      for (const key of [...state.fieldJson]) if (key.startsWith(`${symbol}:`) && /^\d+$/.test(key.slice(symbol.length + 1))) state.fieldJson.delete(key);
      change(withTransitions(working(), symbol, rows.filter((_, i) => i !== index)), { graph: true, panel: true, focus: "add-row" });
    },
    onMode(next) {
      modeStore.set(next);
      drawPanel("mode-switch");
    },
    onKind(symbol, kind) {
      change(withBodyField(working(), symbol, "kind", kind), { graph: true, panel: true, focus: "node-kind" });
    },
    onNodeField(symbol, field, text) {
      const parsed = parseFieldText(text);
      const key = fieldKey(symbol, field);
      if (!parsed.ok) {
        draft.invalid[key] = text;
        pendingChange();
        return parsed.empty ? "" : parsed.error;
      }
      delete draft.invalid[key];
      change(withBodyField(working(), symbol, field, parsed.value));
      return "";
    },
    onNodeText(symbol, field, value) {
      change(withBodyField(working(), symbol, field, value));
    },
    onFieldAdd(symbol, field) {
      const node = working().nodes.find((n) => n.symbol === symbol);
      const facts = fieldFacts(catalogue, node.type === STEP_TYPE ? "step" : "tool", field);
      const starter = facts ? starterOf(facts.shape, field, (dataMembersOf(catalogue, modelNow().members) || []).length) : null;
      if (starter) {
        for (const [index, part] of starter.empty) draft.invalid[partKey(symbol, field, index, part)] = "";
        if (starter.value === undefined) {
          pendingChange();
          drawPanel(starter.focus);
          return;
        }
        change(withBodyField(working(), symbol, field, starter.value), { panel: true, focus: starter.focus });
        return;
      }
      draft.invalid[fieldKey(symbol, field)] = "";
      pendingChange();
      drawPanel(fieldId(field));
    },
    onFieldRemove(symbol, field) {
      const node = working().nodes.find((n) => n.symbol === symbol);
      const key = fieldKey(symbol, field);
      const had = Object.hasOwn(node.body, field);
      const kept = { hadValue: had, value: had ? cloneBlueprint({ value: node.body[field] }).value : undefined, order: Object.keys(node.body), pending: draft.invalid[key] };
      if (kept.hadValue || (kept.pending !== undefined && kept.pending.trim() !== "")) {
        if (!state.removed || state.removed.symbol !== symbol) state.removed = { symbol, items: new Map() };
        state.removed.items.set(field, kept);
      }
      const restore = state.removed && state.removed.items.has(field) ? `restore-${fieldId(field)}` : node.type === STEP_TYPE ? "node-kind" : "nf-name";
      delete draft.invalid[key];
      draft.invalid = dropParts(draft.invalid, symbol, field);
      state.fieldJson.delete(`${symbol}:${field}`);
      forgetRows(symbol, field);
      if (had) {
        change(withBodyField(working(), symbol, field, undefined), { panel: true, focus: restore });
        return;
      }
      pendingChange();
      if (!pendingNow()) queueValidate();
      drawPanel(restore);
    },
    onFieldRestore(symbol, field) {
      const kept = state.removed && state.removed.symbol === symbol ? state.removed.items.get(field) : null;
      if (!kept) return;
      state.removed.items.delete(field);
      if (kept.pending !== undefined) draft.invalid[fieldKey(symbol, field)] = kept.pending;
      if (kept.hadValue) {
        change(withRestoredField(working(), symbol, field, kept.value, kept.order), { panel: true, focus: fieldId(field) });
        return;
      }
      pendingChange();
      drawPanel(fieldId(field));
    },
    onBuiltin(symbol, name) {
      if (name === "") return;
      change(withBodyField(working(), symbol, "builtin", name), { panel: true, focus: "nf-builtin" });
    },
    onPublishedSchema(symbol) {
      const node = working().nodes.find((n) => n.symbol === symbol);
      const facts = toolFacts(catalogue, node.body);
      if (!facts || !facts.builtin.schema) return;
      delete draft.invalid[fieldKey(symbol, "schema")];
      change(withBodyField(working(), symbol, "schema", cloneBlueprint(facts.builtin.schema)), { panel: true, focus: fieldId("schema") });
    },
    valueOf: (symbol, field) => working().nodes.find((n) => n.symbol === symbol).body[field],
    whenOf: (symbol, index) => whenParts(transitionRows(working(), symbol)[index], draft.invalid[`when:${symbol}:${index}`]),
    onFieldJson(symbol, field, on) {
      if (on) state.fieldJson.add(`${symbol}:${field}`);
      else state.fieldJson.delete(`${symbol}:${field}`);
      drawPanel(`${fieldId(field)}-switch`);
    },
    memoryOf(symbol, field, index) {
      const key = `${symbol}:${field}:${index}`;
      if (!state.shapeMemory.has(key)) state.shapeMemory.set(key, new Map());
      return state.shapeMemory.get(key);
    },
    goneOf: (symbol, field) => state.rowsGone.get(`${symbol}:${field}`) || [],
    onValue(symbol, field, value, { focus, clear, set }) {
      for (const [index, part] of clear || []) delete draft.invalid[partKey(symbol, field, index, part)];
      for (const [index, part, text] of set || []) draft.invalid[partKey(symbol, field, index, part)] = text;
      change(withBodyField(working(), symbol, field, value), focus ? { panel: true, focus } : {});
    },
    onPart(symbol, field, index, part, text, focus) {
      const key = partKey(symbol, field, index, part);
      if (text === undefined) delete draft.invalid[key];
      else draft.invalid[key] = text;
      pendingChange();
      if (!pendingNow()) queueValidate();
      if (focus) drawPanel(focus);
    },
    onRowRemoved(symbol, field, index, value, focus, kept) {
      draft.invalid = shiftParts(draft.invalid, symbol, field, index);
      forgetMemory(symbol, field);
      let at = focus;
      if (kept) {
        const key = `${symbol}:${field}`;
        state.goneCount += 1;
        state.rowsGone.set(key, [...(state.rowsGone.get(key) || []), { id: state.goneCount, index, kept }]);
        at = `restore-${partId(field, "gone", state.goneCount)}`;
      }
      change(withBodyField(working(), symbol, field, value), { panel: true, focus: at });
    },
    onRowRestore(symbol, field, id) {
      const key = `${symbol}:${field}`;
      const card = (state.rowsGone.get(key) || []).find((entry) => entry.id === id);
      if (!card) return;
      const current = handlers.valueOf(symbol, field);
      let at;
      let next;
      if (card.kept.entry) {
        const entries = entriesOf(current);
        const taken = entries.findIndex(([name]) => name === card.kept.entry[0]);
        if (taken >= 0) {
          drawPanel(partId(field, taken, "name"));
          return;
        }
        at = Math.min(card.index, entries.length);
        entries.splice(at, 0, cloneBlueprint({ value: card.kept.entry }).value);
        next = mapOf(entries);
      } else {
        const taken = current.findIndex((item) => item.key === card.kept.item.key);
        if (taken >= 0) {
          drawPanel(partId(field, taken, "name"));
          return;
        }
        at = Math.min(card.index, current.length);
        next = [...current];
        next.splice(at, 0, cloneBlueprint({ value: card.kept.item }).value);
      }
      state.rowsGone.set(key, state.rowsGone.get(key).filter((entry) => entry.id !== id));
      draft.invalid = unshiftParts(draft.invalid, symbol, field, at);
      forgetMemory(symbol, field);
      change(withBodyField(working(), symbol, field, next), { panel: true, focus: partId(field, at, "name") });
    },
    onWhenPath(symbol, index, text) {
      const row = transitionRows(working(), symbol)[index];
      const { equals } = whenParts(row, draft.invalid[`when:${symbol}:${index}`]);
      return handlers.onWhen(symbol, index, JSON.stringify({ path: text, equals }));
    },
    onWhenEquals(symbol, index, value, focus) {
      const row = transitionRows(working(), symbol)[index];
      const { path } = whenParts(row, draft.invalid[`when:${symbol}:${index}`]);
      delete draft.invalid[`whenvalue:${symbol}:${index}`];
      const error = handlers.onWhen(symbol, index, JSON.stringify({ path, equals: value }));
      if (focus) drawPanel(focus);
      return error;
    },
    onWhenText(symbol, index, text) {
      const key = `whenvalue:${symbol}:${index}`;
      if (text === undefined) delete draft.invalid[key];
      else draft.invalid[key] = text;
      pendingChange();
      if (!pendingNow()) queueValidate();
    },
    onWhenJson(symbol, index, on) {
      if (on) state.fieldJson.add(`${symbol}:${index}`);
      else state.fieldJson.delete(`${symbol}:${index}`);
      drawPanel(`row-${index}-when-switch`);
    },
  };

  const nounOf = (map) => (map === "inputs" ? "input" : "output");
  const otherNames = (map, index) => declarationEntries(working(), map).filter((_, i) => i !== index).map(([name]) => name);
  const declBody = (declaration) => (declaration && typeof declaration === "object" && !Array.isArray(declaration) ? declaration : {});

  function settleNames(map, blueprint) {
    let next = blueprint;
    let settled = false;
    let again = true;
    while (again) {
      again = false;
      const keys = Object.keys(draft.invalid).filter((key) => key.startsWith(declKey(map, ""))).sort((a, b) => Number(a.slice(declKey(map, "").length)) - Number(b.slice(declKey(map, "").length)));
      for (const key of keys) {
        const index = Number(key.slice(declKey(map, "").length));
        const entries = declarationEntries(next, map);
        const parsed = parseDeclName(draft.invalid[key], entries.filter((_, i) => i !== index).map(([name]) => name), nounOf(map));
        if (!parsed.ok) continue;
        delete draft.invalid[key];
        next = withDeclarations(next, map, index < entries.length ? entries.map(([name, declaration], i) => [i === index ? parsed.name : name, declaration]) : [...entries, [parsed.name, { type: defaultDeclarationType(declarationTypesOf(catalogue)) }]]);
        settled = true;
        again = true;
        break;
      }
    }
    return { blueprint: next, settled };
  }

  const declHandlers = {
    onToggle(open) {
      state.declOpen = open;
    },
    explainName: (map, index, text) => parseDeclName(text, otherNames(map, index), nounOf(map)).error || "",
    onName(map, index, text) {
      const parsed = parseDeclName(text, otherNames(map, index), nounOf(map));
      const key = declKey(map, index);
      if (!parsed.ok) {
        draft.invalid[key] = text;
        pendingChange();
        return parsed.empty ? "" : parsed.error;
      }
      const entries = declarationEntries(working(), map);
      const added = index >= entries.length;
      delete draft.invalid[key];
      const renamed = added ? [...entries, [parsed.name, { type: defaultDeclarationType(declarationTypesOf(catalogue)) }]] : entries.map(([name, declaration], i) => [i === index ? parsed.name : name, declaration]);
      const { blueprint, settled } = settleNames(map, withDeclarations(working(), map, renamed));
      change(blueprint, added || settled ? { fields: true, focus: `decl-${map}-${index}-name` } : {});
      return "";
    },
    onType(map, index, type) {
      const entries = declarationEntries(working(), map);
      const { nodeType, ...rest } = declBody(entries[index][1]);
      const keep = type === NODE_REF && typeof nodeType === "string" && nodeType.trim() !== "";
      const declaration = keep ? { ...rest, type, nodeType } : { ...rest, type };
      change(withDeclarations(working(), map, entries.map(([name, old], i) => [name, i === index ? declaration : old])), { fields: true, focus: `decl-${map}-${index}-type` });
    },
    onNodeType(map, index, text) {
      const entries = declarationEntries(working(), map);
      const { nodeType, ...rest } = declBody(entries[index][1]);
      const key = declNodeKey(map, index);
      if (text.trim() === "") {
        draft.invalid[key] = text;
        if (nodeType === undefined) {
          pendingChange();
          return;
        }
        change(withDeclarations(working(), map, entries.map(([name, old], i) => [name, i === index ? rest : old])));
        return;
      }
      delete draft.invalid[key];
      change(withDeclarations(working(), map, entries.map(([name, old], i) => [name, i === index ? { ...rest, nodeType: text } : old])));
    },
    onAdd(map) {
      const index = declarationEntries(working(), map).length;
      draft.invalid[declKey(map, index)] = "";
      pendingChange();
      drawFields(`decl-${map}-${index}-name`);
    },
    onRemove(map, index) {
      const entries = declarationEntries(working(), map);
      draft.invalid = shiftDecl(draft.invalid, map, index);
      if (index >= entries.length) {
        const { blueprint, settled } = settleNames(map, working());
        if (settled) {
          change(blueprint, { fields: true, focus: `decl-${map}-add` });
          return;
        }
        pendingChange();
        if (!pendingNow()) queueValidate();
        drawFields(`decl-${map}-add`);
        return;
      }
      const [name, declaration] = entries[index];
      state.removedDecls[map].set(name, { declaration: cloneBlueprint({ value: declaration }).value, index });
      const { blueprint } = settleNames(map, withDeclarations(working(), map, entries.filter((_, i) => i !== index)));
      change(blueprint, { fields: true, focus: `decl-${map}-restore-${name}` });
    },
    onRestore(map, name) {
      const kept = state.removedDecls[map].get(name);
      const entries = declarationEntries(working(), map);
      if (kept === undefined) return;
      const taken = entries.findIndex(([existing]) => existing === name);
      if (taken >= 0) {
        drawFields(`decl-${map}-${taken}-name`);
        return;
      }
      state.removedDecls[map].delete(name);
      const at = Math.min(kept.index, entries.length);
      draft.invalid = unshiftDecl(draft.invalid, map, at);
      const { blueprint } = settleNames(map, withDeclarations(working(), map, [...entries.slice(0, at), [name, kept.declaration], ...entries.slice(at)]));
      change(blueprint, { fields: true, focus: `decl-${map}-${at}-name` });
    },
  };

  function onField(name, value) {
    if (name === "maxVisits") {
      const parsed = parseMaxVisits(value, limits);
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

  function hasCode(symbol) {
    const entry = modelNow().bySymbol.get(symbol);
    return Boolean(entry) && entry.codes.length > 0;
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
    drawn.element.addEventListener("keydown", (event) => { if (event.key === "Enter" && state.selected) { event.preventDefault(); const target = byId("node-kind") || byId("body-edit"); if (target) target.focus({ preventScroll: true }); } });
    mount(slots.graph, drawn.element);
    drawn.setSelected(state.selected, usersOf(model, state.selected));
    drawn.setFindings(countsMap());
    drawn.setEdited(graphEditedNow());
  }

  function openClashesOf(symbol) {
    return draft.conflicts.map((c, index) => ({ c, index })).filter(({ c }) => !c.choice && (c.kind === "node" ? c.key === symbol : c.kind === "edge" && c.key.split(">")[0] === symbol)).map(({ index }) => index);
  }

  function toClash(index) {
    const target = slots.conflicts.querySelectorAll(`[data-conflict="${index}"]`)[0];
    if (target) target.querySelectorAll("h3")[0].focus();
  }

  function drawPanel(focus) {
    const model = modelNow();
    const entry = model.bySymbol.get(state.selected);
    if (!entry) {
      panel = null;
      mount(slots.panel, h("div", { class: "panel" }, h("h2", { tabindex: "-1" }, "Details"), h("p", { class: "muted" }, "Select a step or member to edit its body, prompt template or transitions.")));
      return;
    }
    panel = editPanel({ outdated: outdated(), entry, model, steps: stepSymbols(working()), rows: entry.isStep ? transitionRows(working(), entry.symbol) : [], mapped: mappedNow(), edited: editedNow, clashes: openClashesOf(entry.symbol), invalid: draft.invalid, disabled: setHeld(), removed: state.removed && state.removed.symbol === entry.symbol ? state.removed.items : new Map(), catalogue, version: working().version, mode: modeStore.get(), json: state.fieldJson, handlers });
    mount(slots.panel, panel.element);
    panel.fit();
    if (focus) {
      const target = slots.panel.querySelectorAll(`[data-focus="${focus}"]`)[0];
      if (target) target.focus({ preventScroll: true });
    }
  }

  function drawFields(focus) {
    mount(slots.fields, processFields({ blueprint: working(), steps: stepSymbols(working()), limits, invalid: draft.invalid, disabled: setHeld(), onField }), declarationsPanel({ blueprint: working(), types: declarationTypesOf(catalogue), invalid: draft.invalid, removed: state.removedDecls, open: state.declOpen, disabled: setHeld(), handlers: declHandlers }));
    if (focus) {
      const target = slots.fields.querySelectorAll(`[data-focus="${focus}"]`)[0];
      if (target) target.focus({ preventScroll: true });
    }
  }

  function drawList() {
    const model = modelNow();
    const mapped = mappedNow();
    const item = (entry) => {
      const marks = countText(countsOf(mapped, entry.symbol));
      return h("li", {}, h("button", { type: "button", "aria-pressed": entry.symbol === state.selected ? "true" : "false", "data-symbol": entry.symbol, onclick: () => choose(entry.symbol, true, "panel") }, `${entry.symbol}${entry.isStep ? ` (${entry.kind || "step"})` : ` (${entry.type.replace(/^process-/, "")})`}`, editedNow().has(entry.symbol) ? " ✎ edited" : "", marks ? ` — ${marks}` : ""));
    };
    mount(slots.list, stepControls({ blueprint: working(), catalogue, selected: state.selected, pending: pendingNow(), disabled: setHeld(), memory: draft.stepSpec ||= {}, persist, change: (next) => change(next, { graph: true, panel: true, fields: true }), select: (symbol) => choose(symbol, true, "panel") }), h("details", { class: "panel" }, h("summary", {}, `Step and member list (${model.steps.length} steps, ${model.members.length} members)`), h("h3", {}, "Steps"), h("ul", { class: "picker" }, ...model.steps.map(item)), h("h3", {}, "Members"), model.members.length === 0 ? h("p", { class: "muted" }, "None.") : h("ul", { class: "picker" }, ...model.members.map(item))));
  }

  function unreachableNow(mapped) {
    if (!mapped.error || !/unreachable/i.test(`${mapped.error.code} ${mapped.error.message}`)) return [];
    const model = modelNow();
    if (model.steps.length === 0) return [];
    return Object.entries(layout(model).nodes).filter(([, node]) => node.lane === "unreachable").map(([symbol]) => symbol);
  }

  function unreachableLinks() {
    const names = state.validation && !outdated() && !state.validation.result.valid ? unreachableNow(mappedNow()) : [];
    if (names.length === 0) return [];
    return [" Not reachable from the entry: ", ...names.flatMap((symbol, index) => [index > 0 ? ", " : null, h("button", { type: "button", class: "link", onclick: () => choose(symbol, true, "panel") }, symbol)])];
  }

  function drawFindings(quiet) {
    const mapped = mappedNow();
    mount(slots.findings, findingsBlock({ mapped, outdated: outdated(), unreachable: unreachableNow(mapped), onSelect: (symbol, focus) => choose(symbol, true, focus || "panel") }));
    if (panel) panel.refreshFindings(mapped, outdated());
    if (drawn) drawn.setFindings(countsMap());
    if (!quiet) drawList();
  }

  function choose(symbol, user, focus) {
    const model = modelNow();
    state.selected = model.bySymbol.has(symbol) ? symbol : "";
    if (state.removed && state.removed.symbol !== state.selected) state.removed = null;
    if (state.lastShape !== state.selected) {
      state.rowsGone.clear();
      state.shapeMemory.clear();
      state.lastShape = state.selected;
    }
    if (user && state.declOpen) {
      state.declOpen = false;
      drawFields();
    }
    drawPanel();
    drawList();
    for (const button of slots.list.querySelectorAll("button")) if (button.dataset && button.dataset.symbol !== undefined) button.setAttribute("aria-pressed", button.dataset.symbol === state.selected ? "true" : "false");
    if (user) history.replaceState(null, "", creating ? `#/processes/new?select=${encodeURIComponent(state.selected)}` : editHash(loopId, state.selected));
    if (focus === "panel") { const target = byId("node-kind") || byId("body-edit"); if (target) target.focus({ preventScroll: true }); }
    if (!drawn) return;
    drawn.setSelected(state.selected, usersOf(model, state.selected));
    const entry = model.bySymbol.get(state.selected);
    if (entry && entry.isStep) drawn.reveal(state.selected);
    if (user && focus !== "panel" && focus !== "refusal" && panel && declarationsNeedAttention(draft.invalid)) panel.element.querySelector("h2").scrollIntoView({ block: "center" });
    const refused = focus === "refusal" && panel ? panel.refusedControl() : null;
    if (refused) reveal(refused);
    else if ((focus === "panel" || focus === "refusal") && panel) {
      const heading = panel.element.querySelector("h2");
      heading.focus({ preventScroll: true });
      heading.scrollIntoView({ block: declarationsNeedAttention(draft.invalid) ? "center" : "nearest" });
    }
  }

  function notice(text, tone, name) {
    return h("p", { class: `notice ${tone}`, role: tone === "bad" ? "alert" : "status", tabindex: "-1", "data-banner": name }, h("strong", {}, tone === "success" ? "Done. " : tone === "bad" ? "Problem. " : "Caution. "), text);
  }

  function clock() {
    return now().toLocaleTimeString([], { hour: "2-digit", minute: "2-digit", second: "2-digit" });
  }

  function unknownText() {
    const check = state.check;
    const lost = "The answer to your publish was lost, so it is not known whether the publish went through. Your draft is kept.";
    if (!check) return lost;
    if (check.outcome === "unreachable") return `${lost} The server cannot be reached, so nothing could be checked (last try at ${check.at}). Publishing again is safe: if the first publish did land, the server refuses a second one built on the same base instead of creating a duplicate.`;
    return `${lost} Checked at ${check.at}: no new revision has appeared. Publishing again is safe: if the first publish does turn up later, the server refuses a second one built on the same base instead of creating a duplicate.`;
  }

  function leftBehind(ids) {
    if (ids.length === 0) return null;
    const lead = " Node ids left behind for the owner to clean up";
    if (ids.length <= 5) return `${lead}: ${ids.join(", ")}.`;
    return h("details", { class: "left-behind" }, h("summary", {}, `${lead.trim()} (${ids.length})`), h("p", {}, `${ids.join(", ")}.`));
  }

  function noticeText(note) {
    if (note.kind !== "reapplied") return note.text;
    const open = unresolved();
    const head = `Your changes were reapplied on ${note.name}.`;
    const next = changesNow().length === 0 && Object.keys(draft.invalid).length === 0 ? "Your draft now equals that revision, so there is nothing to publish." : "Nothing was published; validate, then publish.";
    if (note.clashes === 0) return `${head} ${next}`;
    if (open === 0) return `${head} Every clash is settled. ${next}`;
    return `${head} ${open} of ${note.clashes} ${note.clashes === 1 ? "change clashes" : "changes clash"} with it and ${open === 1 ? "needs" : "need"} your choice. Nothing was published.`;
  }

  function noticeSignature(note) {
    return `${noticeTone(note)}|${noticeText(note)}`;
  }

  function noticeTone(note) {
    if (note.kind !== "reapplied") return note.tone;
    return unresolved() > 0 ? "caution" : "success";
  }

  function drawBanners(focus) {
    const items = [];
    if (state.storageFailed) items.push(h("div", { class: "notice bad", role: "alert", "data-banner": "storage", tabindex: "-1" }, h("strong", {}, "Not saved. "), "This draft is kept only in this page; do not reload. ", h("button", { type: "button", onclick: () => saveDraft() }, "Download draft")));
    if (state.stale) {
      const held = Object.keys(draft.invalid).length > 0;
      const text = state.stale === "unread" ? "The loop changed, but its new revision could not be read, so your changes were not reapplied. Your draft is kept." : `The loop moved on: your draft is based on ${baseName()}, which is no longer its current revision. Your draft is kept.`;
      items.push(h("div", { class: "notice caution", role: "status", "data-banner": "stale", tabindex: "-1" }, h("strong", {}, "Caution. "), text, " ", h("button", { type: "button", disabled: setHeld() || held, onclick: () => reapplyOnto() }, "Reapply my changes onto the current revision"), held ? h("span", { class: "muted" }, " Fix or clear the fields marked invalid first; a reapply needs every field to read as valid. ", ...pendingLinks()) : null));
    }
    if (state.landed) items.push(h("div", { class: "notice caution", role: "status", "data-banner": "landed", tabindex: "-1" }, h("strong", {}, "Caution. "), `Your publish probably landed as ${state.landed.name || `revision ${state.landed.revision}`}. `, h("a", { href: processHash(state.landed.revision) }, "View it as a graph"), ". Your draft is kept until you discard it."));
    else if (draft.outcomeUnknown) items.push(h("div", { class: "notice bad", role: "alert", "data-banner": "unknown", tabindex: "-1" }, h("strong", {}, "Outcome unknown. "), unknownText(), " ", h("button", { type: "button", disabled: setHeld(), onclick: () => reconcile() }, state.busy === "reconcile" ? "Checking…" : "Check again")));
    if (state.failure) items.push(h("div", { class: "notice bad", role: "alert", "data-banner": "failure", tabindex: "-1" }, h("strong", {}, "Problem. "), state.failure.text, leftBehind(state.failure.allocated)));
    if (state.notice) items.push(notice(noticeText(state.notice), noticeTone(state.notice), "notice"));
    shownNotice = state.notice ? noticeSignature(state.notice) : "";
    mount(slots.banners, ...items);
    if (focus) {
      const target = slots.banners.querySelectorAll(`[data-banner="${focus}"]`)[0];
      if (target) target.focus({ preventScroll: true });
    }
  }

  function drawHeader() {
    const editingName = document.activeElement === nameInput;
    const count = changeCount(draft);
    const title = creating ? "New process" : `Editing ${state.loop.name || `Loop ${loopId}`}`;
    const dirty = hasWork(draft);
    mount(
      slots.header,
      h("div", { class: "title-row" }, h("h1", {}, title), badge(creating ? "Draft — not saved" : dirty ? `Unsaved draft · ${count} ${count === 1 ? "change" : "changes"} · based on ${baseName()}` : `Draft based on ${baseName()} · no changes yet`, dirty ? "warn" : "")),
      creating ? h("div", { class: "create-name" }, h("label", { for: "process-name" }, "Process name"), nameInput, h("details", {}, h("summary", {}, "Description (optional)"), h("label", { for: "process-description", class: "sr-only" }, "Description"), descriptionInput), h("p", { class: "muted" }, "Name your process, edit its steps, then save. Return input text returns the text you enter when you run it. No model or tools.")) : null,
      h("p", { class: "muted" }, "The draft is kept in this tab. The server is the only judge: validate before you publish. ", h("a", { href: creating ? "#/loops" : loopHash(loopId) }, creating ? "Back to the lists" : "Back to the loop")),
    );
    if (editingName) nameInput.focus({ preventScroll: true });
  }

  function drawConflicts() {
    heldShown = pendingNow();
    mount(slots.conflicts, draft.conflicts.length > 0 ? conflictPanel({ conflicts: draft.conflicts, currentOf: (c) => currentOf(working(), c), disabled: setHeld(), pending: pendingNow(), onChoose, onCombine, onEdit, onReopen }) : null);
  }

  function pendingFields() {
    return Object.keys(draft.invalid).map((key) => {
      const first = key.indexOf(":");
      const second = key.indexOf(":", first + 1);
      const kind = key.slice(0, first);
      const symbol = second < 0 ? key.slice(first + 1) : key.slice(first + 1, second);
      const row = second < 0 ? "" : key.slice(second + 1);
      if (kind === "field") return { key, label: "Max visits", symbol: "", target: "max-visits" };
      if (kind === "declnode") return { key, label: `${symbol === "inputs" ? "Input" : "Output"} ${Number(row) + 1}, node type`, symbol: "", target: `decl-${symbol}-${row}-nodetype` };
      if (kind === "decl") return { key, label: `${symbol === "inputs" ? "Input" : "Output"} ${Number(row) + 1}, name`, symbol: "", target: `decl-${symbol}-${row}-name` };
      if (kind === "body") return { key, label: `${symbol} definition`, symbol, target: "body-edit" };
      if (kind === "part") {
        const [field, index, part] = row.split(":");
        const word = { name: `row ${Number(index) + 1}, name`, value: `row ${Number(index) + 1}, value`, text: "", root: "root", anchor: "anchor", type: "node type" }[part];
        const base = partId(field, index, part);
        return { key, label: [`${symbol}, field ${field}`, word].filter(Boolean).join(", "), symbol, target: part === "value" ? [`${base}-number`, `${base}-json`, `${base}-kind`] : [base] };
      }
      if (kind === "whenvalue") return { key, label: `${symbol} condition value, transition ${Number(row) + 1}`, symbol, target: [`row-${row}-equals-number`, `row-${row}-equals-json`, `row-${row}-equals-kind`] };
      if (kind === "nodefield") return { key, label: `${symbol}, field ${row}`, symbol, target: fieldId(row) };
      const word = kind === "when" ? "condition" : "name";
      return { key, label: `${symbol} ${word}, transition ${Number(row) + 1}`, symbol, target: `row-${row}-${kind}` };
    });
  }

  function reveal(target) {
    target.focus({ preventScroll: true });
    target.scrollIntoView({ block: "center" });
  }

  function openPending(field) {
    if (field.key.startsWith("decl")) {
      state.declOpen = true;
      drawFields();
    } else if (field.symbol) choose(field.symbol, true);
    const target = [field.target].flat().map(byId).find(Boolean);
    if (target) reveal(target);
  }

  function pendingLinks() {
    return pendingFields().flatMap((field, index) => [index > 0 ? ", " : null, h("button", { type: "button", class: "link", onclick: () => openPending(field) }, field.label)]);
  }

  function drawSummary(focus) {
    const changes = changesNow();
    const block = publishBlock();
    const pending = Object.keys(draft.invalid).length;
    const confirm = state.confirming ? publishConfirm({ changes, note: draft.note, warnings: state.validation ? state.validation.result.warnings : [], baseName: baseName(), busy: setHeld(), onConfirm: () => doPublish(), onCancel: () => closeConfirm() }) : null;
    const discard = state.discarding ? discardConfirm({ count: changeCount(draft), creating, onConfirm: () => doDiscard(), onCancel: () => closeDiscard() }) : null;
    drawHeader();
    noteInput.disabled = setHeld();
    nameInput.disabled = setHeld();
    descriptionInput.disabled = setHeld();
    if (creating && confirm) { const primary = confirm.element.querySelectorAll("button")[0]; primary.textContent = "Save process"; }
    const publish = h("button", { type: "button", class: "primary", id: "publish", disabled: block !== "", "aria-describedby": "publish-reason", onclick: () => openConfirm() }, creating ? "Save process…" : "Save revision…");
    mount(slots.changes, h("details", { class: "change-details" }, h("summary", {}, `Your changes (${changes.length + pending})`), changes.length + pending === 0 ? h("p", { class: "muted" }, "No changes yet.") : h("ul", { class: "change-list" }, ...changes.map((c) => h("li", {}, `${c.label} ${c.change}`)), interfaceChanged(changes) ? h("li", {}, INTERFACE_TEXT) : null, pending > 0 ? h("li", {}, `${pending} ${pending === 1 ? "field holds" : "fields hold"} text that is not valid yet: `, ...pendingLinks()) : null)));
    mount(
      slots.summary,
      h("p", { class: "validation-status", role: "status", "aria-live": "polite", title: statusText() }, statusText(), " ", state.validation && !state.validation.result.valid && mappedNow().all.length > 0 ? h("button", { type: "button", class: "link", onclick: () => focusFindings() }, "Show the findings") : null, ...unreachableLinks()),
      confirm ? confirm.element : discard ? discard.element : h("div", { class: "actions" }, h("button", { type: "button", id: "validate", disabled: setHeld() || pending > 0, onclick: () => runValidate() }, "Validate"), publish, !creating && !hasWork(draft) ? h("a", { class: "button-link", href: processHash(draft.base.id) }, "Run saved revision") : h("button", { type: "button", disabled: true, title: "Save your process before running it" }, "Run"), h("button", { type: "button", id: "discard", disabled: setHeld(), onclick: () => { state.discarding = true; drawSummary("discard"); } }, "Discard draft"), h("button", { type: "button", onclick: () => saveDraft() }, "Download draft")),
      h("p", { class: "muted" }, "Save your process before running it. Saving does not change callers."),
      h("p", { class: "muted", id: "publish-reason" }, block && !state.confirming ? `Publish is held: ${block}` : "", (block === INVALID_REASON || block === EMPTY_REASON) && !state.confirming ? [" ", ...pendingLinks()] : null),
      state.json ? h("div", {}, h("p", { class: "muted" }, "Your browser did not offer the file. Copy this JSON instead."), h("textarea", { class: "body-edit", readonly: true, rows: "10", "aria-label": "Draft JSON", "data-json": "1" })) : null,
    );
    if (state.json) slots.summary.querySelectorAll('[data-json="1"]')[0].value = state.json;
    if (focus === "confirm" && confirm) confirm.cancel.focus({ preventScroll: true });
    if (focus === "discard" && discard) discard.keep.focus({ preventScroll: true });
    if (focus === "publish") publish.focus({ preventScroll: true });
    if (focus === "trigger") slots.summary.querySelectorAll('[id="discard"]')[0].focus({ preventScroll: true });
  }

  function focusFindings() {
    const target = slots.findings.querySelectorAll("summary")[0] || slots.findings.querySelectorAll("h2")[0];
    if (target) target.focus();
  }

  function openConfirm() {
    if (publishBlock() !== "") { drawSummary(); return; }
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
    drawSummary("trigger");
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
    if (setHeld() || (which === "theirs" && pendingNow())) return;
    conflict.choice = which;
    draft.working = settle(draft.working, conflict, which);
    bump();
    queueValidate();
    drawGraph();
    drawPanel();
    drawFields();
    drawConflicts();
    drawBanners();
    drawSummary();
    drawFindings(true);
    focusNextClash(conflict);
  }

  function onCombine(conflict) {
    if (setHeld() || pendingNow() || conflict.combined) return;
    conflict.combined = true;
    const current = currentOf(working(), conflict);
    change(withBody(working(), conflict.key, proposalOf(conflict, current)), { graph: false, panel: true });
    const target = slots.conflicts.querySelectorAll(`[data-conflict="${draft.conflicts.indexOf(conflict)}"]`)[0];
    if (target) target.querySelectorAll("h3")[0].focus({ preventScroll: true });
  }

  function onReopen(conflict) {
    if (setHeld()) return;
    conflict.choice = null;
    persist();
    drawBanners();
    drawConflicts();
    drawSummary();
    toClash(draft.conflicts.indexOf(conflict));
  }

  function clashedField(conflict) {
    const mine = currentOf(working(), conflict).value;
    const theirs = conflict.theirsAbsent ? null : conflict.theirs;
    if (!mine || !theirs || typeof mine.body !== "object" || typeof theirs.body !== "object" || mine.body === null || theirs.body === null) return "";
    const names = [...new Set([...Object.keys(mine.body), ...Object.keys(theirs.body)])];
    return names.find((name) => Object.hasOwn(mine.body, name) !== Object.hasOwn(theirs.body, name) || !sameValue(mine.body[name], theirs.body[name])) || "";
  }

  function onEdit(conflict) {
    const symbol = conflict.kind === "field" ? "" : conflict.key.split(">")[0];
    if (symbol) choose(symbol, true);
    const row = conflict.kind === "edge" ? rowKeys(working(), symbol).indexOf(conflict.key) : -1;
    if (conflict.kind === "field" && (conflict.key === "inputs" || conflict.key === "outputs")) {
      state.declOpen = true;
      drawFields();
    }
    const ids = { field: { entry: "entry-step", exception: "exception-step", maxVisits: "max-visits", inputs: "decl-inputs-title", outputs: "decl-outputs-title" }[conflict.key], node: "body-edit", edge: row >= 0 ? `row-${row}-to` : "" };
    const field = conflict.kind === "node" ? clashedField(conflict) : "";
    const target = conflict.kind === "node" ? [field === "kind" ? "node-kind" : field ? fieldId(field) : "", "body-edit", "node-kind", "nf-name"].filter(Boolean).map(byId).find(Boolean) : ids[conflict.kind] ? byId(ids[conflict.kind]) : null;
    reveal(target || (panel && panel.element.querySelector("h2")) || byId("conflicts-title"));
  }

  function focusNextClash(from) {
    const at = draft.conflicts.indexOf(from);
    const order = [...draft.conflicts.slice(at + 1), ...draft.conflicts.slice(0, at + 1)];
    const next = order.find((c) => !c.choice);
    const target = next ? slots.conflicts.querySelectorAll(`[data-conflict="${draft.conflicts.indexOf(next)}"]`)[0] : slots.conflicts.querySelectorAll(`[id="conflicts-summary"]`)[0];
    const focusable = next && target ? target.querySelectorAll("h3")[0] : target;
    if (focusable) focusable.focus({ preventScroll: false });
  }

  function doDiscard() {
    if (creating && !ownsCreation(store.load(loopId))) return;
    store.clear(loopId);
    state.discarding = false;
    if (alive()) window.location.hash = creating ? "#/loops" : loopHash(loopId);
  }

  async function doPublish() {
    if (setHeld() || publishBlock() !== "") return;
    state.busy = "publish";
    state.confirming = false;
    state.failure = null;
    persist();
    const sent = { creationId, baseId: draft.base.id, working: cloneBlueprint(draft.working), note: draft.note, draft: cloneBlueprint(draft) };
    const matchesAttempt = (stored) => stored && sameValue(stored, sent.draft);
    const attemptedAt = now().toISOString();
    draw();
    try {
      const answer = creating ? await client.createLoop({ name: sent.draft.processName.trim(), description: sent.draft.description, blueprint: sent.working, note: sent.note }) : await client.publish(loopId, { baseRevision: sent.baseId, blueprint: sent.working, note: sent.note });
      if (creating && (!Number.isSafeInteger(answer?.revision?.id) || answer.revision.id <= 0 || !Number.isSafeInteger(answer?.loop?.id) || answer.loop.id <= 0)) throw new ApiError("network", 0, "", "Save answer could not be verified.");
      const stored = store.load(loopId);
      if (creating && (!stored || stored.creationId !== sent.creationId)) { state.busy = ""; return; }
      const unchanged = matchesAttempt(stored);
      if (unchanged) store.clear(loopId);
      state.busy = "";
      if (alive()) {
        if (creating && !unchanged) {
          draft = stored;
          state.notice = { text: `Saved the submitted snapshot as revision ${answer.revision.id}. Your newer edits remain unsaved.`, tone: "success" };
          draw();
          return;
        }
        const made = answer && answer.revision ? answer.revision : null;
        if (context.flash) context.flash.set(loopId, `Published as ${made && made.name ? made.name : `${state.loop.name || `loop ${loopId}`} · revision ${made ? made.id : ""}`.trim()}.`);
        window.location.hash = creating ? processHash(made.id) : loopHash(loopId);
      }
    } catch (error) {
      if (creating && !ownsCreation(store.load(loopId))) { state.busy = ""; return; }
      if (creating && isKind(error, "network")) {
        const stored = store.load(loopId);
        if (stored && stored.creationId === sent.creationId) { stored.outcomeUnknown = { at: attemptedAt }; store.save(stored); }
      }
      state.busy = "";
      await publishFailed(error, attemptedAt);
    }
  }

  async function publishFailed(error, attemptedAt) {
    if (creating && !ownsCreation(store.load(loopId))) return;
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
      state.validation = { generation: state.generation, result: { valid: false, lint: error.body.lint || [], warnings: error.body.warnings || [], error: error.body.error, location: error.body.location } };
      state.failure = { text: "The server refused the draft as not valid. The findings are shown below; your draft is kept.", allocated: [] };
    } else if (isKind(error, "network") || (error instanceof ApiError && error.status === 0)) {
      if (creating) {
        const stored = store.load(loopId);
        if (!ownsCreation(stored)) return;
        draft = stored;
      }
      draft.outcomeUnknown = { at: attemptedAt };
      state.check = null;
      persist();
      state.failure = null;
      draw();
      if (!creating) await reconcile();
      return;
    } else {
      state.failure = error instanceof ApiError ? publishFailure(error) : { text: "Unexpected failure. Your draft is kept.", allocated: [] };
    }
    draw("failure");
  }

  async function reconcile() {
    if (creating) { if (!ownsCreation(store.load(loopId))) return; state.check = null; state.notice = { text: "Inspect the Loops list and published definition. A matching name alone does not establish save success. Your draft is retained.", tone: "caution" }; draw(); return; }
    if (setHeld()) return;
    state.busy = "reconcile";
    draw();
    try {
      const fresh = await client.loop(loopId);
      const landed = landedRevision(fresh, draft);
      state.loop = fresh;
      state.landed = landed;
      state.check = { at: clock(), outcome: landed ? "landed" : "nothing" };
      if (!landed && fresh.current.id !== draft.base.id) state.stale = "moved";
    } catch (error) {
      if (isKind(error, "unauthorized")) {
        state.busy = "";
        fail(error);
        return;
      }
      state.check = { at: clock(), outcome: "unreachable" };
    }
    state.busy = "";
    draw(state.landed ? "landed" : "unknown");
  }

  async function reapplyOnto() {
    if (state.busy === "reapply") return;
    if (Object.keys(draft.invalid).length > 0) {
      draw("stale");
      return;
    }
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
      const { merged, conflicts } = reapply(draft.base.blueprint, draft.working, revision.blueprint, { carried: draft.conflicts.filter((c) => !c.choice), from: { id: draft.base.id, name: revisionLabel(state.loop, draft.base.id) }, to: { id: fresh.current.id, name: revisionLabel(fresh, fresh.current.id) } });
      draft = { ...draft, loopName: fresh.name || draft.loopName, base: { id: fresh.current.id, name: revision.process.name || "", hash: revision.process.hash || "", blueprint: JSON.parse(JSON.stringify(revision.blueprint)) }, working: merged, conflicts, known: revisionIds(fresh), outcomeUnknown: null };
      state.loop = fresh;
      state.stale = null;
      state.landed = null;
      state.failure = null;
      state.validation = null;
      state.removedDecls = { inputs: new Map(), outputs: new Map() };
      state.generation += 1;
      persist();
      const name = revisionLabel(fresh, fresh.current.id);
      state.notice = { kind: "reapplied", name, clashes: conflicts.length };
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
    drawConflicts();
    drawFields();
    drawGraph();
    drawFindings();
    drawPanel();
    drawSummary();
    if (focus === "conflicts" || focus === "notice") slots.banners.scrollIntoView({ block: "center" });
    if (focus === "conflicts") {
      const title = slots.conflicts.querySelectorAll("h2")[0];
      if (title) title.focus({ preventScroll: true });
    }
  }

  setTitle(`Editing ${loop.name || `loop ${loop.id}`} · Processor`);
  root.addEventListener("keydown", (event) => {
    if (event.key === "Escape" && state.confirming) closeConfirm();
    else if (event.key === "Escape" && state.discarding) closeDiscard();
    else if (event.key === "Enter" && (event.ctrlKey || event.metaKey)) {
      event.preventDefault();
      const publish = byId("publish");
      (publish && !publish.disabled ? publish : byId("validate")).focus();
    }
  });
  root.append(
    slots.header,
    slots.banners,
    slots.conflicts,
    h("div", { class: "draft-bar" }, slots.summary, h("details", { class: "note-row" }, h("summary", {}, "Revision note and changes"), h("label", { for: "draft-note", class: "note-label" }, "Note on the new revision (optional)"), noteInput, h("p", { class: "muted" }, "Ctrl+Enter jumps to Publish."), slots.changes)),
    h("div", { class: "process-layout" }, h("div", { class: "graph-rail" }, slots.list, slots.graph), h("div", { class: "authoring-side" }, slots.panel, h("details", {}, h("summary", {}, "Process options and declarations"), slots.fields))),
    slots.findings,
  );
  draw();
  if (state.selected) choose(state.selected, false);
  if (creating) nameInput.focus();
  if (draft.outcomeUnknown && !creating) void reconcile();
  void runValidate();
  return root;
}
