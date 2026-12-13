import { adoptionControl, adoptionPlacement } from "./adopt.js";
import { ApiError, describe } from "./api.js";
import { h } from "./dom.js";
import { bodyText, formatTime, shortHash, transitionDetail } from "./format.js";
import { renderGraph } from "./graph.js";
import { layout } from "./layout.js";
import { loopContext, loopIndex } from "./lineage.js";
import { badge, definition, toolBadges } from "./parts.js";
import { createPager } from "./pager.js";
import { buildModel } from "./model.js";
import { takenText, visitText } from "./overlay.js";
import { runForm } from "./runform.js";
import { runPicker } from "./runpicker.js";
import { loopHash, processHash, runHash } from "./router.js";
import { ordinalWord } from "./runmodel.js";
import { toolFacts } from "./rules.js";

const PAGE = 50;

/**
 * The token entry screen. onSubmit receives the pasted token and may throw an ApiError.
 * @param options The screen inputs.
 * @param options.message An error line to show on entry, empty for none.
 * @param options.onSubmit Called with the pasted token; a thrown ApiError is shown to the user.
 */
export function tokenView({ message, onSubmit }) {
  const input = h("input", { id: "token", type: "password", autocomplete: "off", spellcheck: "false", required: true, "aria-describedby": "token-help" });
  const status = h("p", { class: "error", role: "alert", hidden: !message }, message || "");
  const button = h("button", { type: "submit", class: "primary" }, "Continue");
  const form = h(
    "form",
    {
      onsubmit: async (event) => {
        event.preventDefault();
        const token = input.value.trim();
        if (!token) return;
        button.disabled = true;
        status.hidden = true;
        try {
          await onSubmit(token);
        } catch (error) {
          const info = error instanceof ApiError ? describe(error) : { message: "Unexpected failure." };
          status.textContent = info.message;
          status.hidden = false;
          button.disabled = false;
          input.value = "";
          input.focus();
        }
      },
    },
    h("label", { for: "token" }, "Workflow token"),
    input,
    h("p", { id: "token-help", class: "muted" }, "Paste the workflow token. It is kept in this tab only and sent only to this service."),
    status,
    button,
  );
  return h("section", { class: "card" }, h("h1", {}, "Processor"), form);
}

/**
 * A full-page failure state with an optional retry.
 * @param error The failure to show.
 * @param subject What was requested, used in the not-found wording.
 * @param retry Called when the user presses Retry, when the failure allows one.
 */
export function errorView(error, subject, retry) {
  const info = error instanceof ApiError ? describe(error, subject) : { title: "Unexpected failure", message: String(error && error.message ? error.message : error), retry: false };
  return h(
    "section",
    { class: "error", role: "alert" },
    h("h2", {}, info.title),
    h("p", {}, info.message),
    info.retry && retry ? h("button", { type: "button", onclick: retry }, "Retry") : null,
  );
}

/**
 * The process list with a prefix filter and cursor paging.
 * @param context The view dependencies.
 * @param context.client The API client.
 * @param context.fail Called with a failure that happens after the first page.
 */
export async function processListView({ client, fail }) {
  const loops = await loopIndex(client);
  const body = h("tbody");
  const table = h("table", {}, h("caption", { class: "sr-only" }, "Processes"), h("thead", {}, h("tr", {}, ...["Name", "Id", "Created", "Loop"].map((t) => h("th", { scope: "col" }, t)))), body);
  const status = h("p", { class: "muted", "aria-live": "polite" });
  const more = h("button", { type: "button", hidden: true }, "Load more");
  const input = h("input", { type: "search", id: "prefix", placeholder: "Name starts with…", "aria-label": "Filter by name prefix" });
  const pager = createPager(({ prefix, cursor }) => client.processes({ count: PAGE, cursor, prefix }));
  let prefix = "";
  let rows = 0;

  function show(result, reset) {
    if (!result) return;
    if (reset) {
      body.replaceChildren();
      rows = 0;
      prefix = result.prefix;
    }
    for (const p of result.processes) {
      body.append(
        h(
          "tr",
          {},
          h("td", {}, h("a", { href: processHash(p.id) }, p.name || `process ${p.id}`), ...(p.operatorManaged ? [" ", badge("operator-managed", "warn")] : [])),
          h("td", { class: "num" }, String(p.id)),
          h("td", {}, formatTime(p.created)),
          h("td", {}, ...loopCell(p, loops)),
        ),
      );
    }
    rows += result.processes.length;
    more.hidden = !result.hasMore;
    more.disabled = false;
    table.hidden = rows === 0;
    status.textContent = rows === 0 ? (prefix ? `No process name starts with "${prefix}".` : "There are no processes yet.") : `${rows} shown${result.hasMore ? ", more available" : ""}.`;
  }

  async function guarded(call, reset) {
    more.disabled = true;
    try {
      show(await call(), reset);
    } catch (error) {
      more.disabled = false;
      fail(error);
    }
  }

  more.addEventListener("click", () => guarded(() => pager.more(), false));
  const form = h(
    "form",
    {
      class: "filter",
      role: "search",
      onsubmit: (event) => {
        event.preventDefault();
        const wanted = input.value.trim();
        guarded(() => pager.reset(wanted), true);
      },
    },
    input,
    h("button", { type: "submit" }, "Filter"),
  );

  show(await pager.reset(""), true);
  return h("section", {}, h("h1", {}, "Processes"), h("a", { href: "#/processes/new", class: "button-link" }, "Create new process"), h("p", { class: "muted" }, "Every published process revision, newest first."), form, status, table, more);
}

function loopCell(process, loops) {
  if (!process.loop) return [];
  const loop = loops.get(process.loop);
  const link = h("a", { href: loopHash(process.loop) }, (loop && loop.name) || `loop ${process.loop}`);
  return loop && loop.current.id === process.id ? [link, " ", badge("current", "ok")] : [link];
}

function declarations(map) {
  const entries = Object.entries(map || {});
  if (entries.length === 0) return "none";
  return entries.map(([name, d]) => `${name}: ${d.nodeType ? `${d.type} (${d.nodeType})` : d.type}`).join(", ");
}

function header(revision, control, lineage) {
  const { process: identity, integrity } = revision;
  const loadable = integrity.status === "loadable";
  return h(
    "header",
    { class: "proc-head" },
    h(
      "div",
      { class: "title-row" },
      h("h1", {}, identity.name || `Process ${identity.id}`),
      badge(loadable ? "loadable" : "not loadable", loadable ? "ok" : "bad"),
      revision.operatorManaged ? badge("operator-managed", "warn") : null,
    ),
    h(
      "div",
      { class: "meta" },
      h("span", {}, "id ", h("b", {}, String(identity.id))),
      h("span", {}, "hash ", h("code", { title: identity.hash }, shortHash(identity.hash))),
      revision.version ? h("span", {}, "version ", h("b", {}, String(revision.version))) : null,
      revision.maxVisits ? h("span", {}, "max visits ", h("b", {}, String(revision.maxVisits))) : null,
      h("span", {}, "inputs: ", declarations(revision.inputs)),
      h("span", {}, "outputs: ", declarations(revision.outputs)),
      h("a", { href: `#/processes/${identity.id}/runs` }, "Runs of this process"),
      control,
    ),
    lineage,
  );
}

function notLoadable(revision) {
  const { integrity } = revision;
  const members = revision.members || [];
  const rows = members.map((m) => {
    const mismatch = !m.found || (m.currentSha256 && m.currentSha256 !== m.expectedSha256);
    return h(
      "tr",
      {},
      h("td", {}, m.name || "(unnamed)"),
      h("td", {}, m.type || ""),
      h("td", { class: "num" }, String(m.id)),
      h("td", {}, !m.found ? h("span", { class: "mismatch" }, "missing") : mismatch ? h("span", { class: "mismatch" }, "changed") : "found"),
      h("td", { class: "num", title: m.expectedSha256 }, shortHash(m.expectedSha256)),
      h("td", { class: mismatch && m.found ? "num mismatch" : "num", title: m.currentSha256 || "" }, m.found ? shortHash(m.currentSha256) : ""),
    );
  });
  return h(
    "div",
    {},
    h(
      "section",
      { class: "error", role: "alert" },
      h("h2", {}, "This revision cannot be drawn as a graph"),
      h("p", {}, integrity.message || "The revision is not loadable."),
      integrity.code ? h("p", {}, "Code: ", h("code", {}, integrity.code)) : null,
    ),
    h("h2", {}, "Members"),
    members.length === 0
      ? h("p", { class: "empty" }, "The revision lists no members.")
      : h("table", {}, h("thead", {}, h("tr", {}, ...["Name", "Type", "Node", "State", "Expected sha256", "Current sha256"].map((t) => h("th", { scope: "col" }, t)))), h("tbody", {}, ...rows)),
  );
}

function bodyBlock(entry) {
  return h("pre", { tabindex: "0", "aria-label": `Body of ${entry.symbol}` }, bodyText(entry.body));
}

function memberButton(member, role, select, catalogue) {
  const facts = role === "tool" ? toolFacts(catalogue, member.body) : null;
  const label = [`${role}: ${member.symbol}`, ...(facts ? facts.badges.map((badge) => badge.text) : [])].join(", ");
  return h("li", {}, h("button", { type: "button", "aria-pressed": "false", "aria-label": label, "data-symbol": member.symbol, onclick: () => select(member.symbol) }, `${role}: ${member.symbol}`, ...toolBadges(facts)), facts ? h("span", { class: "chip-note muted" }, facts.description) : null);
}

async function readCatalogue(client) {
  try {
    return await client.catalogue();
  } catch (error) {
    if (error instanceof ApiError && error.kind === "unauthorized") throw error;
    return null;
  }
}

function runVisits(run, entry) {
  const ordinals = run.overlay.visits.get(entry.symbol) || [];
  const links = ordinals.map((ordinal, index) => h("li", {}, h("a", { href: runHash(run.record.runId, String(ordinal)) }, `${ordinals.length > 1 ? `${ordinalWord(index + 1)} visit, ` : ""}trace step ${ordinal}`)));
  return [h("h3", {}, "In the shown run"), h("p", {}, `${entry.symbol} was ${visitText(ordinals)}.`), links.length > 0 ? h("ul", { class: "chips-list" }, ...links) : null];
}

function detail(model, symbol, select, run, catalogue) {
  const entry = model.bySymbol.get(symbol);
  if (!entry) {
    return h("div", { class: "panel" }, h("h2", { tabindex: "-1" }, "Details"), h("p", { class: "muted" }, "Select a step or member to read its body, prompt template or tools."));
  }
  const prov = entry.provenance;
  const parts = [
    h("h2", { tabindex: "-1" }, entry.symbol),
    definition(
      ["Type", entry.type],
      ["Name", entry.name],
      ["Kind", entry.isStep ? entry.kind : ""],
      ["Graph node", prov ? String(prov.node) : ""],
      ["sha256", prov ? prov.sha256 : ""],
      entry.symbol === model.entry ? ["Role", "entry"] : null,
      entry.symbol === model.exception ? ["Role", "exception handler"] : null,
    ),
  ];
  if (entry.isStep) {
    const refs = [...entry.prompts.map((m) => memberButton(m, "prompt", select, catalogue)), ...entry.tools.map((m) => memberButton(m, "tool", select, catalogue)), ...entry.codes.map((m) => memberButton(m, "code", select, catalogue))];
    if (refs.length > 0) parts.push(h("h3", {}, "Uses"), h("ul", { class: "chips-list" }, ...refs));
    if (run) parts.push(...runVisits(run, entry));
    const out = model.outgoing.get(entry.symbol) || [];
    parts.push(h("h3", {}, "Transitions out"));
    parts.push(
      out.length === 0
        ? h("p", { class: "muted" }, "None; the process ends here.")
        : h(
            "ul",
            { class: "picker" },
            ...out.map((t) =>
              h("li", {}, h("button", { type: "button", onclick: () => select(t.to) }, `${transitionDetail(t)} → ${t.to}`, run ? ` · ${takenText((run.overlay.taken.get(t.index) || []).length, run.backs.has(t.index))}` : "")),
            ),
          ),
    );
  } else {
    const users = model.steps.filter((step) => [...step.prompts, ...step.tools, ...step.codes].includes(entry));
    parts.push(h("h3", {}, "Used by"), users.length === 0 ? h("p", { class: "muted" }, "No step references this member.") : h("ul", { class: "chips-list" }, ...users.map((step) => h("li", {}, h("button", { type: "button", onclick: () => select(step.symbol) }, step.symbol)))));
  }
  parts.push(h("h3", {}, entry.isStep ? "Step definition" : "Body"), bodyBlock(entry));
  return h("div", { class: "panel", "aria-live": "polite" }, ...parts);
}

function picker(model, select) {
  const item = (entry) => h("li", {}, h("button", { type: "button", "aria-pressed": "false", "data-symbol": entry.symbol, onclick: () => select(entry.symbol) }, `${entry.symbol}${entry.isStep ? ` (${entry.kind || "step"})` : ` (${entry.type.replace(/^process-/, "")})`}`));
  return h(
    "details",
    { class: "panel" },
    h("summary", {}, `Step and member list (${model.steps.length} steps, ${model.members.length} members)`),
    h("h3", {}, "Steps"),
    h("ul", { class: "picker" }, ...model.steps.map(item)),
    h("h3", {}, "Members"),
    model.members.length === 0 ? h("p", { class: "muted" }, "None.") : h("ul", { class: "picker" }, ...model.members.map(item)),
  );
}

/**
 * The process view: header, graph with detail panel, or the not-loadable fallback.
 * @param context The view dependencies.
 * @param context.client The API client.
 * @param context.live Returns whether the view is still the one on screen; absent means always.
 * @param context.fail Called with a failure that ends the view, such as a rejected token during adoption.
 * @param route The parsed route with the process id, the selected symbol and the run to lay over the graph.
 */
export async function processView({ client, live, fail }, route) {
  const revision = await client.process(route.id);
  const adoption = adoptionControl({ client, fail, live }, revision, await adoptionPlacement(client, revision));
  const head = header(revision, adoption.control, await loopContext(client, revision));
  if (revision.integrity.status !== "loadable" || !revision.blueprint) {
    return h("section", {}, head, adoption.panel, notLoadable(revision));
  }

  const catalogue = await readCatalogue(client);
  const model = buildModel(revision);
  const placed = layout(model);
  const panel = h("div");
  const listing = picker(model, (symbol) => choose(symbol, false));
  let current = "";
  let run = null;
  let shown = "";
  const alive = live || (() => true);

  const graph = model.steps.length === 0 ? h("p", { class: "empty" }, "This process has no steps.") : null;
  const drawn = graph ? null : renderGraph(model, placed, { onSelect: (symbol) => choose(symbol, false) });

  function usersOf(entry) {
    if (!entry || entry.isStep) return [];
    return model.steps.filter((step) => [...step.prompts, ...step.tools, ...step.codes].includes(entry)).map((step) => step.symbol);
  }

  function choose(symbol, focus, remember = true) {
    current = model.bySymbol.has(symbol) ? symbol : "";
    const entry = model.bySymbol.get(current);
    const users = usersOf(entry);
    panel.replaceChildren(detail(model, current, (next) => choose(next, true), run, catalogue));
    for (const button of listing.querySelectorAll("button[data-symbol]")) button.setAttribute("aria-pressed", button.dataset.symbol === current ? "true" : "false");
    if (remember) history.replaceState(null, "", processHash(route.id, current, { run: shown }));
    if (!drawn) return;
    drawn.setSelected(current, users);
    if (entry && entry.isStep) drawn.reveal(current);
    else if (users.length > 0) drawn.reveal(users[0]);
    if (!focus) return;
    if (entry && entry.isStep) drawn.focusStep(current);
    else panel.querySelector("h2").focus({ preventScroll: true });
  }

  const runControl = drawn
    ? await runPicker({
        client,
        revision,
        model,
        placed,
        alive,
        initial: route.run,
        onChange: (record, overlay, byUser) => {
          run = overlay ? { record, overlay, backs: new Set(placed.edges.filter((edge) => edge.back).map((edge) => edge.index)) } : null;
          shown = record ? record.runId : "";
          drawn.setOverlay(overlay);
          choose(current, false, false);
          if (byUser) history.replaceState(null, "", processHash(route.id, current, { run: shown }));
        },
      })
    : null;

  const layoutRoot = h("div", { class: "process-layout" }, graph || drawn.element, h("div", {}, runControl ? runControl.element : null, panel, listing));
  layoutRoot.addEventListener("keydown", (event) => {
    if (event.key !== "Escape" || !current) return;
    const inPanel = panel.contains(document.activeElement);
    choose("", false);
    if (inPanel) panel.querySelector("h2").focus({ preventScroll: true });
  });
  choose(route.select, false, false);
  return h("section", {}, head, revision.loop ? h("p", {}, h("a", { href: `#/loops/${revision.loop}/edit`, class: "button-link" }, "Edit steps")) : null, runForm({ client, revision, fail, alive }), adoption.panel, layoutRoot);
}

/** The view for an unknown route. */
export function unknownView() {
  return h("section", { class: "notice" }, h("h2", {}, "Page not found"), h("p", {}, h("a", { href: "#/loops" }, "Go to the loops")));
}
