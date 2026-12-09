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

/**
 * Reapplies a user's changes on top of a newer revision with a per-key three-way merge over fields, nodes by symbol and edges by endpoints.
 * Where only one side changed a key, that side wins; equal changes agree; where both changed a key differently the result takes the newer revision's value and lists a conflict for the user to settle.
 * Nothing is decided for the user and nothing is published.
 * @param base The blueprint the draft started from.
 * @param mine The blueprint the user edited.
 * @param theirs The blueprint of the loop's new current revision.
 */
export function reapply(base, mine, theirs) {
  const a = keyed(base);
  const m = keyed(mine);
  const t = keyed(theirs);
  const parts = { fields: new Map(), nodes: new Map(), edges: new Map() };
  const conflicts = [];
  for (const kind of ["field", "node", "edge"]) {
    const group = kind === "field" ? "fields" : kind === "node" ? "nodes" : "edges";
    for (const key of orderedKeys(t[group], m[group], a[group])) {
      const choice = pick(valueOf(a[group], key), valueOf(m[group], key), valueOf(t[group], key));
      if (choice) {
        if (choice.value !== ABSENT) parts[group].set(key, choice.value);
        continue;
      }
      const theirValue = valueOf(t[group], key);
      if (theirValue !== ABSENT) parts[group].set(key, theirValue);
      const sample = present(valueOf(m[group], key)) || present(theirValue) || present(valueOf(a[group], key));
      conflicts.push({ kind, key, label: label(kind, key, sample), base: present(valueOf(a[group], key)), mine: present(valueOf(m[group], key)), theirs: present(theirValue), mineAbsent: valueOf(m[group], key) === ABSENT, theirsAbsent: theirValue === ABSENT, choice: null });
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
  const group = conflict.kind === "field" ? "fields" : conflict.kind === "node" ? "nodes" : "edges";
  if (absent) parts[group].delete(conflict.key);
  else parts[group].set(conflict.key, cloneBlueprint({ value }).value);
  return build(parts);
}
