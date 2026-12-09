function escape(text) {
  return text.replace(/[.*+?^${}()|[\]\\]/g, "\\$&");
}

/**
 * Tells whether a finding message names a symbol as a whole word.
 * @param message The finding message.
 * @param symbol The symbol to look for.
 */
export function mentions(message, symbol) {
  return symbol !== "" && new RegExp(`(^|[^A-Za-z0-9_-])${escape(symbol)}($|[^A-Za-z0-9_-])`).test(message);
}

/**
 * Words where the server says it refused the draft, from the location's own fields and nothing else.
 * @param location The location the validation answered: a symbol, a field, a declaration name, each optional.
 * @param noun What the symbol's node is called, "step" or "member".
 */
export function locationText(location, noun) {
  const field = location.field ? ` at its field "${location.field}"` : "";
  const name = location.declaration ? `${location.symbol ? ", " : ""}for the name "${location.declaration}"` : "";
  return location.symbol ? `The server refused ${noun} ${location.symbol}${field}${name}.` : `The server refused the declared name "${location.declaration}".`;
}

/**
 * Sorts the result of a validation by where it belongs: per node symbol, as a draft-level list for symbols no node carries, and as the loader's own verdict.
 * A refusal the server located is kept as `refusal` with its sentence, and is `placed` only when the symbol names a node of the draft.
 * Lint is kept apart from warnings throughout.
 * @param validation The validation body, or null when there is none.
 * @param blueprint The blueprint that was validated.
 */
export function mapFindings(validation, blueprint) {
  const symbols = new Set(blueprint.nodes.map((node) => node.symbol));
  const located = validation && validation.error && validation.location ? validation.location : null;
  const refusal = located ? { symbol: located.symbol || "", field: located.field || "", declaration: located.declaration || "", placed: symbols.has(located.symbol) } : null;
  if (refusal) refusal.text = locationText(refusal, blueprint.nodes.find((node) => node.symbol === refusal.symbol)?.type === "process-step" ? "step" : "member");
  const bySymbol = new Map();
  const unplaced = [];
  const all = [];
  const slot = (symbol) => {
    if (!bySymbol.has(symbol)) bySymbol.set(symbol, { lint: [], warnings: [] });
    return bySymbol.get(symbol);
  };
  for (const [group, list] of [["lint", validation ? validation.lint || [] : []], ["warnings", validation ? validation.warnings || [] : []]]) {
    for (const finding of list) {
      const placed = symbols.has(finding.symbol);
      const entry = { ...finding, group, placed };
      all.push(entry);
      if (placed) slot(finding.symbol)[group].push(entry);
      else unplaced.push(entry);
    }
  }
  return { bySymbol, unplaced, all, error: validation && validation.error ? validation.error : null, refusal };
}

/**
 * Counts the findings of one symbol.
 * @param mapped The result of mapFindings.
 * @param symbol The node symbol.
 */
export function countsOf(mapped, symbol) {
  const found = mapped.bySymbol.get(symbol);
  return { lint: found ? found.lint.length : 0, warnings: found ? found.warnings.length : 0 };
}

/**
 * Words the counts of one symbol for a badge or a chip.
 * @param counts The lint and warning counts.
 */
export function countText(counts) {
  const parts = [];
  if (counts.lint > 0) parts.push(`${counts.lint} ${counts.lint === 1 ? "error" : "errors"}`);
  if (counts.warnings > 0) parts.push(`${counts.warnings} ${counts.warnings === 1 ? "warning" : "warnings"}`);
  return parts.join(", ");
}

/**
 * Tells which transition rows of a step an edge finding concerns: the rows whose target the message names, or the self edge.
 * @param mapped The result of mapFindings.
 * @param symbol The step symbol.
 * @param rows The transition rows of the step.
 */
export function rowFindings(mapped, symbol, rows) {
  const found = mapped.bySymbol.get(symbol);
  const result = rows.map(() => []);
  if (!found) return result;
  for (const finding of found.lint) {
    if (!["self_edge", "repeated_edge_pair", "unknown_symbol"].includes(finding.code)) continue;
    rows.forEach((row, index) => {
      if (finding.code === "self_edge" ? row.to === symbol : mentions(finding.message, row.to)) result[index].push(finding);
    });
  }
  return result;
}
