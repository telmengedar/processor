const KEY = "processor.editorMode";

/**
 * Creates the store of how the editor shows steps and tools, form or JSON, over a Storage-like object; the choice is kept per tab and defaults to the form.
 * @param storage The storage to keep the choice in; null or a throwing storage keeps it in memory only.
 */
export function createModeStore(storage) {
  let held = "";
  return {
    get() {
      if (held) return held;
      try {
        const stored = storage.getItem(KEY);
        return stored === "json" ? "json" : "form";
      } catch {
        return "form";
      }
    },
    set(mode) {
      held = mode === "json" ? "json" : "form";
      try {
        storage.setItem(KEY, held);
      } catch {
        return;
      }
    },
  };
}
