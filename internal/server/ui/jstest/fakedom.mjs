class FakeNode {
  constructor(tag) {
    this.tag = tag;
    this.children = [];
    this.attrs = new Map();
    this.listeners = new Map();
    this.parent = null;
    this.hidden = false;
    this.disabled = false;
    this.classes = new Set();
    this.dataset = {};
    const owner = this;
    this.classList = { toggle: (name, on) => (on ? owner.classes.add(name) : owner.classes.delete(name)), contains: (name) => owner.classes.has(name) };
  }

  setAttribute(name, value) {
    this.attrs.set(name, value);
    if (name === "class") this.classes = new Set(String(value).split(/\s+/).filter(Boolean));
    if (name === "hidden") this.hidden = true;
    if (name.startsWith("data-")) this.dataset[name.slice(5)] = value;
  }

  getAttribute(name) {
    return this.attrs.has(name) ? this.attrs.get(name) : null;
  }

  addEventListener(name, listener) {
    this.listeners.set(name, listener);
  }

  click() {
    return this.listeners.get("click")?.();
  }

  append(...nodes) {
    for (const node of nodes) {
      node.parent = this;
      this.children.push(node);
    }
  }

  replaceChildren(...nodes) {
    this.children = [];
    this.append(...nodes);
  }

  get textContent() {
    return this.children.map((child) => child.textContent).join("");
  }

  set textContent(value) {
    this.children = [];
    this.append(new FakeText(String(value)));
  }

  closest(tag) {
    for (let node = this; node; node = node.parent) if (node.tag === tag) return node;
    return null;
  }

  all(predicate, found = []) {
    for (const child of this.children) {
      if (child instanceof FakeNode) {
        if (predicate(child)) found.push(child);
        child.all(predicate, found);
      }
    }
    return found;
  }

  querySelectorAll(tag) {
    return this.all((node) => node.tag === tag);
  }

  querySelector(tag) {
    return this.querySelectorAll(tag)[0] || null;
  }

  focus() {}

  getBoundingClientRect() {
    return { width: 1000, height: 700, left: 0, top: 0 };
  }
}

class FakeText {
  constructor(text) {
    this.text = text;
    this.parent = null;
  }

  get textContent() {
    return this.text;
  }
}

/** Installs a minimal document, Node and history so the view modules can build trees under the Node test runner. */
export function installFakeDom() {
  globalThis.Node = FakeNode;
  globalThis.document = { createElement: (tag) => new FakeNode(tag), createElementNS: (ns, tag) => new FakeNode(tag), createTextNode: (text) => new FakeText(text) };
  globalThis.ResizeObserver = class { observe() {} };
  globalThis.history = { calls: [], replaceState(...args) { this.calls.push(args); } };
}

/**
 * Finds every element under a root that matches a predicate.
 * @param root The root element.
 * @param predicate Receives an element and returns whether it matches.
 */
export function findAll(root, predicate) {
  return root.all(predicate);
}
