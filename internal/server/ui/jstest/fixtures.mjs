import { readFileSync } from "node:fs";
import { fileURLToPath } from "node:url";

const artifact = fileURLToPath(new URL("../../../process/artifacts/gangolf-v2.json", import.meta.url));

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
