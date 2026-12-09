import { cloneBlueprint, keyed, sameValue } from "./draftmodel.js";

const ABSENT = Symbol("absent");

function valueOf(map, key) {
  return map.has(key) ? map.get(key) : ABSENT;
}

function present(value) {
  return value === ABSENT ? null : value;
}

function label(kind, key, value) {
  if (kind === "field") return `field ${key}`;
  if (kind === "node") return `node ${key}`;
  if (value && value.role) return `reference ${value.from} → ${value.to} (${value.role})`;
  return `transition ${key.replace(">", " → ")}`;
}

function equal(x, y) {
  if (x === ABSENT || y === ABSENT) return x === y;
  return sameValue(x, y);
}

function pick(base, mine, theirs) {
  if (equal(mine, theirs)) return { value: mine };
  if (equal(mine, base)) return { value: theirs };
  if (equal(theirs, base)) return { value: mine };
  return null;
}

function build(parts) {
  const next = {};
  for (const [name, value] of parts.fields) next[name] = value;
  next.nodes = [...parts.nodes].map(([symbol, node]) => ({ symbol, ...node }));
  next.edges = [...parts.edges.values()].map((edge) => ({ ...edge }));
  return next;
}

function orderedKeys(...maps) {
  const keys = [];
  const seen = new Set();
  for (const map of maps) {
    for (const key of map.keys()) {
      if (seen.has(key)) continue;
      seen.add(key);
      keys.push(key);
    }
  }
  return keys;
}

const GROUPS = { field: "fields", node: "nodes", edge: "edges" };

/**
 * Reapplies a user's changes onto a newer revision with a per-key three-way merge over fields, nodes by symbol and edges by endpoints.
 * The user's side is always the working blueprint, so a value typed after a clash opened is never dropped; where both sides changed a key differently the result holds the user's value and lists an open clash with the true base and the newer value.
 * A clash carried from an earlier reapply stays open until the user closes it, unless the user's value now equals the newer revision's.
 * @param base The blueprint the draft started from.
 * @param mine The blueprint the user edited.
 * @param theirs The blueprint of the loop's new current revision.
 * @param context The reapply inputs.
 * @param context.carried The clashes of the draft that the user has not closed yet.
 * @param context.from The revision the draft started from, as an id and a name.
 * @param context.to The revision being reapplied onto, as an id and a name.
 */
export function reapply(base, mine, theirs, { carried = [], from, to }) {
  const a = keyed(base);
  const m = keyed(mine);
  const t = keyed(theirs);
  const parts = { fields: new Map(), nodes: new Map(), edges: new Map() };
  const conflicts = [];
  for (const kind of ["field", "node", "edge"]) {
    const group = GROUPS[kind];
    const held = new Map(carried.filter((c) => c.kind === kind).map((c) => [c.key, c]));
    for (const key of orderedKeys(t[group], m[group], a[group])) {
      const theirValue = valueOf(t[group], key);
      const mineValue = valueOf(m[group], key);
      const old = held.get(key);
      const chosen = old ? (equal(mineValue, theirValue) ? { value: mineValue } : null) : pick(valueOf(a[group], key), mineValue, theirValue);
      const value = chosen ? chosen.value : mineValue;
      if (value !== ABSENT) parts[group].set(key, value);
      if (chosen) continue;
      const baseValue = old ? (old.baseAbsent ? ABSENT : old.base) : valueOf(a[group], key);
      const sample = present(mineValue) || present(theirValue) || present(baseValue);
      conflicts.push({ kind, key, label: label(kind, key, sample), base: present(baseValue), baseAbsent: baseValue === ABSENT, baseRevision: old ? old.baseRevision : from, theirs: present(theirValue), theirsAbsent: theirValue === ABSENT, theirsRevision: to, choice: null });
    }
  }
  return { merged: build(parts), conflicts };
}

/**
 * Closes a clash on a copy of the blueprint. Keeping mine writes nothing, because the user's value already is in the blueprint; taking theirs writes the newer revision's value or removes the key.
 * @param blueprint The working blueprint of the reapplied draft.
 * @param conflict The conflict to settle.
 * @param choice Either mine or theirs.
 */
export function settle(blueprint, conflict, choice) {
  if (choice === "mine") return blueprint;
  const parts = keyed(blueprint);
  const group = GROUPS[conflict.kind];
  if (conflict.theirsAbsent) parts[group].delete(conflict.key);
  else parts[group].set(conflict.key, cloneBlueprint({ value: conflict.theirs }).value);
  return build(parts);
}

/**
 * Reads the user's current value of a clashed key from the working blueprint.
 * @param blueprint The working blueprint.
 * @param conflict The conflict.
 */
export function currentOf(blueprint, conflict) {
  const parts = keyed(blueprint)[GROUPS[conflict.kind]];
  return parts.has(conflict.key) ? { value: parts.get(conflict.key), absent: false } : { value: null, absent: true };
}
