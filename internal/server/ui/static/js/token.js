const KEY = "processor.workflowToken";

/** Creates the token store over a Storage-like object (the tab's sessionStorage in the app). */
export function createTokenStore(storage) {
  return {
    get() {
      try {
        return storage.getItem(KEY) || "";
      } catch {
        return "";
      }
    },
    set(token) {
      try {
        storage.setItem(KEY, token);
      } catch {
        return false;
      }
      return true;
    },
    forget() {
      try {
        storage.removeItem(KEY);
      } catch {
        return;
      }
    },
  };
}
