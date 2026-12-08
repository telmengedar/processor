import { ApiError, describe } from "./api.js";
import { h } from "./dom.js";
import { bodyText, formatTime, shortHash, transitionLabel } from "./format.js";
import { renderGraph } from "./graph.js";
import { layout } from "./layout.js";
import { buildModel } from "./model.js";
import { processHash } from "./router.js";

const PAGE = 50;

/** The token entry screen. onSubmit receives the pasted token and may throw an ApiError. */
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

/** A full-page failure state with an optional retry. */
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

function badge(text, tone) {
  return h("span", { class: `badge ${tone || ""}`.trim() }, text);
}

/** The process list with a prefix filter and cursor paging. */
export async function processListView({ client, fail }) {
  const body = h("tbody");
  const table = h("table", {}, h("caption", { class: "sr-only" }, "Processes"), h("thead", {}, h("tr", {}, ...["Name", "Id", "Created", ""].map((t) => h("th", { scope: "col" }, t)))), body);
  const status = h("p", { class: "muted", "aria-live": "polite" });
  const more = h("button", { type: "button", hidden: true }, "Load more");
  const input = h("input", { type: "search", id: "prefix", placeholder: "Name starts with…", "aria-label": "Filter by name prefix" });
  let prefix = "";
  let cursor = null;
  let rows = 0;

  async function load(reset) {
    if (reset) {
      body.replaceChildren();
      rows = 0;
      cursor = null;
    }
    more.disabled = true;
    const page = await client.processes({ count: PAGE, cursor: cursor ?? undefined, prefix });
    for (const p of page.processes) {
      body.append(
        h(
          "tr",
          {},
          h("td", {}, h("a", { href: processHash(p.id) }, p.name || `process ${p.id}`)),
          h("td", { class: "num" }, String(p.id)),
          h("td", {}, formatTime(p.created)),
          h("td", {}, p.operatorManaged ? badge("operator-managed", "warn") : null),
        ),
      );
    }
    rows += page.processes.length;
    cursor = page.continue ?? null;
    more.hidden = cursor === null;
    more.disabled = false;
    table.hidden = rows === 0;
    status.textContent = rows === 0 ? (prefix ? `No process name starts with "${prefix}".` : "There are no processes yet.") : `${rows} shown${cursor === null ? "" : ", more available"}.`;
  }

  async function guarded(reset) {
    try {
      await load(reset);
    } catch (error) {
      more.disabled = false;
      fail(error);
    }
  }

  more.addEventListener("click", () => guarded(false));
  const form = h(
    "form",
    {
      class: "filter",
      role: "search",
      onsubmit: (event) => {
        event.preventDefault();
        prefix = input.value.trim();
        guarded(true);
      },
    },
    input,
    h("button", { type: "submit" }, "Filter"),
  );

  await load(true);
  return h("section", {}, h("h1", {}, "Processes"), h("p", { class: "muted" }, "Every published process revision, newest first."), form, status, table, more);
}

function definition(...pairs) {
  const dl = h("dl");
  for (const [term, value] of pairs.filter(Boolean)) {
    if (value === "" || value === null || value === undefined) continue;
    dl.append(h("dt", {}, term), h("dd", {}, value));
  }
  return dl;
}

function declarations(map) {
  const entries = Object.entries(map || {});
  if (entries.length === 0) return "none";
  return entries.map(([name, d]) => `${name}: ${d.nodeType ? `${d.type} (${d.nodeType})` : d.type}`).join(", ");
}

function header(revision) {
  const { process: identity, integrity } = revision;
  const loadable = integrity.status === "loadable";
  return h(
    "header",
    {},
    h("h1", {}, identity.name || `Process ${identity.id}`),
    h(
      "div",
      { class: "meta" },
      h("span", {}, "id ", h("b", {}, String(identity.id))),
      h("span", {}, "hash ", h("code", { title: identity.hash }, shortHash(identity.hash))),
      badge(loadable ? "loadable" : "not loadable", loadable ? "ok" : "bad"),
      revision.operatorManaged ? badge("operator-managed", "warn") : null,
      revision.version ? h("span", {}, "version ", h("b", {}, String(revision.version))) : null,
      revision.maxVisits ? h("span", {}, "max visits ", h("b", {}, String(revision.maxVisits))) : null,
    ),
    h("div", { class: "meta" }, h("span", {}, "inputs: ", declarations(revision.inputs)), h("span", {}, "outputs: ", declarations(revision.outputs))),
    h("p", { class: "links" }, h("a", { href: `#/processes/${identity.id}/runs` }, "Runs of this process")),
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

function memberButton(member, role, select) {
  return h("li", {}, h("button", { type: "button", "aria-pressed": "false", "data-symbol": member.symbol, onclick: () => select(member.symbol) }, `${role}: ${member.symbol}`));
}

function detail(model, symbol, select) {
  const entry = model.bySymbol.get(symbol);
  if (!entry) {
    return h("div", { class: "panel" }, h("h2", {}, "Details"), h("p", { class: "muted" }, "Select a step or member to read its body, prompt template or tools."));
  }
  const prov = entry.provenance;
  const parts = [
    h("h2", {}, entry.symbol),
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
    const refs = [...entry.prompts.map((m) => memberButton(m, "prompt", select)), ...entry.tools.map((m) => memberButton(m, "tool", select)), ...entry.codes.map((m) => memberButton(m, "code", select))];
    if (refs.length > 0) parts.push(h("h3", {}, "Uses"), h("ul", { class: "chips-list" }, ...refs));
    const out = model.outgoing.get(entry.symbol) || [];
    parts.push(h("h3", {}, "Transitions out"));
    parts.push(
      out.length === 0
        ? h("p", { class: "muted" }, "None; the process ends here.")
        : h(
            "ul",
            { class: "picker" },
            ...out.map((t) =>
              h("li", {}, h("button", { type: "button", onclick: () => select(t.to) }, `${transitionLabel(t) || "unconditional"} → ${t.to}`)),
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

/** The process view: header, graph with detail panel, or the not-loadable fallback. */
export async function processView({ client }, route) {
  const revision = await client.process(route.id);
  const head = header(revision);
  if (revision.integrity.status !== "loadable" || !revision.blueprint) {
    return h("section", {}, head, notLoadable(revision));
  }

  const model = buildModel(revision);
  const placed = layout(model);
  const panel = h("div");
  const listing = picker(model, (symbol) => select(symbol));
  let current = "";

  const graph = model.steps.length === 0 ? h("p", { class: "empty" }, "This process has no steps.") : null;
  const drawn = graph ? null : renderGraph(model, placed, { onSelect: (symbol) => select(symbol) });

  function select(symbol) {
    current = model.bySymbol.has(symbol) ? symbol : "";
    if (drawn) drawn.setSelected(current);
    panel.replaceChildren(detail(model, current, select));
    for (const button of listing.querySelectorAll("button[data-symbol]")) button.setAttribute("aria-pressed", button.dataset.symbol === current ? "true" : "false");
    history.replaceState(null, "", processHash(route.id, current));
  }

  const layoutRoot = h("div", { class: "process-layout" }, graph || drawn.element, h("div", {}, panel, listing));
  select(route.select);
  return h("section", {}, head, layoutRoot);
}

/** The placeholder for the run screens, which a later unit delivers. */
export function laterView() {
  return h("section", { class: "notice" }, h("h2", {}, "Runs are not available in this version"), h("p", {}, "The run screens arrive in a later release."), h("p", {}, h("a", { href: "#/processes" }, "Back to the processes")));
}

/** The view for an unknown route. */
export function unknownView() {
  return h("section", { class: "notice" }, h("h2", {}, "Page not found"), h("p", {}, h("a", { href: "#/processes" }, "Go to the processes")));
}
