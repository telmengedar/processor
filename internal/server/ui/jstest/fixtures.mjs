import { readFileSync } from "node:fs";
import { fileURLToPath } from "node:url";

const artifact = fileURLToPath(new URL("../../../process/testdata/blueprints/gangolf-v2.json", import.meta.url));

/** Wraps the repository's Gangolf v2 artifact as the revision read the API returns. */
export function gangolfRevision() {
  const blueprint = JSON.parse(readFileSync(artifact, "utf8"));
  const provenance = {};
  blueprint.nodes.forEach((node, i) => {
    provenance[node.symbol] = { node: 1000 + i, type: node.type, sha256: `sha256:${String(i).padStart(64, "a")}` };
  });
  return {
    process: { id: 7, name: blueprint.name, hash: "sha256:abc" },
    operatorManaged: false,
    integrity: { status: "loadable" },
    blueprint,
    provenance,
  };
}

/**
 * Builds a minimal revision from step symbols and transition pairs.
 * @param symbols The step symbols in blueprint order.
 * @param edges The default transitions as from and to symbol pairs.
 * @param entry The entry step symbol.
 * @param exception The exception handler symbol, empty for none.
 */
export function smallRevision(symbols, edges, entry, exception = "") {
  return {
    blueprint: {
      name: "small",
      entry,
      exception,
      nodes: symbols.map((symbol) => ({ symbol, type: "process-step", name: symbol, body: { kind: "action" } })),
      edges: edges.map(([from, to]) => ({ from, to, default: true })),
    },
    provenance: {},
  };
}

/**
 * Builds a run record over a revision: one trace row per symbol, each with the edge to the next symbol carrying the context of the matching transition.
 * @param revision The revision read the run is laid over.
 * @param symbols The step symbols the run visited, in order.
 * @param extra Fields that replace those of the record.
 */
export function runOver(revision, symbols, extra = {}) {
  const node = (symbol) => revision.provenance[symbol].node;
  const trace = symbols.map((symbol, i) => {
    const next = symbols[i + 1];
    const row = { ordinal: i + 1, stepId: node(symbol), key: symbol, kind: "action", outcome: next ? "completed" : "returned", elapsedMs: 5, context: [], offered: [] };
    if (next) {
      const t = revision.blueprint.edges.find((edge) => !edge.role && edge.from === symbol && edge.to === next);
      row.edge = { sourceId: node(symbol), targetId: node(next), linkType: "U", context: JSON.stringify({ name: t && t.name, when: t && t.when, default: t && t.default }) };
    }
    return row;
  });
  return { runId: "run1", process: { id: revision.process.id, name: revision.process.name, hash: revision.process.hash }, via: "workflow", startedAt: "2026-12-02T09:07:00Z", elapsedMs: 900, status: "completed", arguments: {}, output: {}, trace, ...extra };
}

export const GANGOLF_TOOL_RUN = ["recall_context", "assess_situation", "execute_tool", "refresh_context", "assess_again", "execute_tool", "refresh_context", "assess_again", "load_persona", "compose_response", "check_draft", "return_draft"];
