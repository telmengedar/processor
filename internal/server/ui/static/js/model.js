const STEP_TYPE = "process-step";
const ROLE_GROUP = { prompt: "prompts", tool: "tools", code: "codes" };

/**
 * Builds the step-graph model from a loadable revision read; the model is keyed by symbol.
 * @param revision The revision read with its blueprint and provenance.
 */
export function buildModel(revision) {
  const blueprint = revision.blueprint;
  const provenance = revision.provenance || {};
  const steps = [];
  const members = [];
  const bySymbol = new Map();
  for (const node of blueprint.nodes) {
    const isStep = node.type === STEP_TYPE;
    const entry = {
      symbol: node.symbol,
      type: node.type,
      name: node.name,
      body: node.body,
      provenance: provenance[node.symbol] || null,
      isStep,
    };
    if (isStep) {
      entry.kind = node.body && typeof node.body === "object" ? String(node.body.kind || "") : "";
      entry.prompts = [];
      entry.tools = [];
      entry.codes = [];
      steps.push(entry);
    } else {
      members.push(entry);
    }
    bySymbol.set(node.symbol, entry);
  }

  const transitions = [];
  const references = [];
  for (const edge of blueprint.edges) {
    if (edge.role) {
      references.push({ from: edge.from, to: edge.to, role: edge.role });
      const target = bySymbol.get(edge.to);
      const group = ROLE_GROUP[edge.role];
      const source = bySymbol.get(edge.from);
      if (target && target.isStep && group && source) target[group].push(source);
    } else {
      transitions.push({
        index: transitions.length,
        from: edge.from,
        to: edge.to,
        name: edge.name || "",
        when: edge.when || null,
        default: Boolean(edge.default),
      });
    }
  }

  const outgoing = new Map(steps.map((step) => [step.symbol, []]));
  for (const transition of transitions) {
    if (outgoing.has(transition.from)) outgoing.get(transition.from).push(transition);
  }

  return {
    entry: blueprint.entry,
    exception: blueprint.exception || "",
    steps,
    members,
    transitions,
    references,
    outgoing,
    bySymbol,
  };
}
