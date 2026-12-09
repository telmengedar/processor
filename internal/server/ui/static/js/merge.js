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
 * Where both sides changed a key differently the result takes the newer value and lists a clash; a clash carried over from an earlier reapply stays one until the user chooses.
 * @param base The blueprint the draft started from.
 * @param mine The blueprint the user edited.
 * @param theirs The blueprint of the loop's new current revision.
 * @param carried The clashes of the draft that the user has not settled yet.
 */
export function reapply(base, mine, theirs, carried = []) {
  const a = keyed(base);
  const m = keyed(mine);
  const t = keyed(theirs);
  const parts = { fields: new Map(), nodes: new Map(), edges: new Map() };
  const conflicts = [];
  for (const kind of ["field", "node", "edge"]) {
    const group = GROUPS[kind];
    const held = new Map(carried.filter((c) => c.kind === kind).map((c) => [c.key, c]));
    for (const key of orderedKeys(t[group], m[group], a[group], held)) {
      const theirValue = valueOf(t[group], key);
      const old = held.get(key);
      const mineValue = old ? (old.mineAbsent ? ABSENT : old.mine) : valueOf(m[group], key);
      const baseValue = old ? (old.baseAbsent ? ABSENT : old.base) : valueOf(a[group], key);
      const choice = old && !equal(mineValue, theirValue) ? null : pick(baseValue, mineValue, theirValue);
      if (choice) {
        if (choice.value !== ABSENT) parts[group].set(key, choice.value);
        continue;
      }
      if (theirValue !== ABSENT) parts[group].set(key, theirValue);
      const sample = present(mineValue) || present(theirValue) || present(baseValue);
      conflicts.push({ kind, key, label: label(kind, key, sample), base: present(baseValue), baseAbsent: baseValue === ABSENT, mine: present(mineValue), theirs: present(theirValue), mineAbsent: mineValue === ABSENT, theirsAbsent: theirValue === ABSENT, choice: null });
    }
  }
  return { merged: build(parts), conflicts };
}

/**
 * Settles one conflict on a copy of the blueprint by taking the user's side or the newer revision's side of that key.
 * @param blueprint The working blueprint of the reapplied draft.
 * @param conflict The conflict to settle.
 * @param choice Either mine or theirs.
 */
export function settle(blueprint, conflict, choice) {
  const absent = choice === "mine" ? conflict.mineAbsent : conflict.theirsAbsent;
  const value = choice === "mine" ? conflict.mine : conflict.theirs;
  const parts = keyed(blueprint);
  const group = GROUPS[conflict.kind];
  if (absent) parts[group].delete(conflict.key);
  else parts[group].set(conflict.key, cloneBlueprint({ value }).value);
  return build(parts);
}
