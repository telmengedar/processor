/**
 * Builds the function a view uses to set the document title; it writes only while the view is still the one on screen.
 * @param current Returns whether the view is still the one on screen.
 * @param doc The document whose title is set.
 */
export function titleSetter(current, doc) {
  return (text) => {
    if (current()) doc.title = text;
  };
}
