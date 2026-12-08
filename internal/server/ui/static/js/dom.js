const SVG = ["http:", "", "www.w3.org", "2000", "svg"].join("/");

function apply(element, attrs, children) {
  for (const [key, value] of Object.entries(attrs || {})) {
    if (value === false || value === null || value === undefined) continue;
    if (key.startsWith("on") && typeof value === "function") element.addEventListener(key.slice(2), value);
    else element.setAttribute(key, value === true ? "" : String(value));
  }
  for (const child of children.flat()) {
    if (child === null || child === undefined || child === false) continue;
    element.append(child instanceof Node ? child : document.createTextNode(String(child)));
  }
  return element;
}

/** Creates an HTML element; strings become text nodes, never markup. */
export function h(tag, attrs, ...children) {
  return apply(document.createElement(tag), attrs, children);
}

/** Creates an SVG element; strings become text nodes, never markup. */
export function s(tag, attrs, ...children) {
  return apply(document.createElementNS(SVG, tag), attrs, children);
}

/** Replaces all children of a node. */
export function mount(parent, ...children) {
  parent.replaceChildren(...children.flat().filter((child) => child !== null && child !== undefined && child !== false));
}
