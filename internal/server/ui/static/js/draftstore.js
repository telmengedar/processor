import { changeSet, sameValue } from "./draftmodel.js";

const PREFIX = "processor.draft.";

/**
 * Tells whether a draft holds work that would be lost: changes against its base, a note, text not yet valid or unsettled conflicts.
 * @param draft The draft record.
 */
export function hasWork(draft) {
  if (!draft) return false;
  return !sameValue(draft.base.blueprint, draft.working) || draft.note !== "" || Object.keys(draft.invalid).length > 0 || draft.conflicts.length > 0;
}

/**
 * Counts the changes of a draft against its base.
 * @param draft The draft record.
 */
export function changeCount(draft) {
  return changeSet(draft.base.blueprint, draft.working).length + Object.keys(draft.invalid).length;
}

function shaped(value) {
  return Boolean(value) && value.v === 1 && Number.isInteger(value.loopId) && value.base && Number.isInteger(value.base.id) && value.base.blueprint && value.working && typeof value.note === "string" && value.invalid && Array.isArray(value.conflicts);
}

/**
 * Creates the draft store over a Storage-like object (the tab's sessionStorage in the app); one draft per loop, under its own key and never next to the token.
 * Every draft is also kept in memory, so a refused write loses nothing while the page lives.
 * @param storage The storage to mirror drafts to; null or a throwing storage keeps them in memory only.
 */
export function createDraftStore(storage) {
  const memory = new Map();

  function read(loopId) {
    try {
      const raw = storage.getItem(`${PREFIX}${loopId}`);
      if (raw) {
        const found = JSON.parse(raw);
        if (shaped(found)) return found;
      }
    } catch {
      return memory.get(loopId) || null;
    }
    return memory.get(loopId) || null;
  }

  return {
    load(loopId) {
      return read(Number(loopId));
    },
    save(draft) {
      memory.set(draft.loopId, draft);
      try {
        storage.setItem(`${PREFIX}${draft.loopId}`, JSON.stringify({ v: 1, ...draft }));
      } catch {
        return false;
      }
      return true;
    },
    clear(loopId) {
      memory.delete(Number(loopId));
      try {
        storage.removeItem(`${PREFIX}${Number(loopId)}`);
      } catch {
        return;
      }
    },
    all() {
      const ids = new Set(memory.keys());
      try {
        for (let i = 0; i < storage.length; i += 1) {
          const key = storage.key(i);
          if (key && key.startsWith(PREFIX) && /^\d+$/.test(key.slice(PREFIX.length))) ids.add(Number(key.slice(PREFIX.length)));
        }
      } catch {
        return [...ids].map((id) => memory.get(id)).filter(Boolean);
      }
      return [...ids].map(read).filter(Boolean);
    },
    anyWork() {
      return this.all().some(hasWork);
    },
  };
}

/**
 * Arms the browser's leave-page confirmation for as long as any draft of this tab holds work.
 * @param target The window to listen on.
 * @param store The draft store.
 */
export function armLeaveGuard(target, store) {
  target.addEventListener("beforeunload", (event) => {
    if (!store.anyWork()) return;
    event.preventDefault();
    event.returnValue = "";
  });
}
