/** Rendered height of a step name in drawing units. */
export const TITLE_PX = 16;

/** The smallest height in pixels Fit may shrink a step name to. */
export const MIN_NAME_PX = 10;

/** The smallest zoom the graph viewport allows. */
export const MIN_SCALE = 0.2;

/** The largest zoom the graph viewport allows. */
export const MAX_SCALE = 4;

/**
 * Returns the true scale of a view in a viewport, as screen pixels per drawing unit.
 * @param view The visible region in drawing units.
 * @param rect The viewport size in pixels.
 */
export function scaleOf(view, rect) {
  return Math.min(rect.width / view.w, rect.height / view.h);
}

/**
 * Returns the view for a given scale: horizontally centred when the drawing is narrower than the viewport, top-aligned.
 * @param size The drawing size in drawing units.
 * @param rect The viewport size in pixels.
 * @param k The scale in pixels per drawing unit.
 */
export function viewAtScale(size, rect, k) {
  const w = rect.width / k;
  return { x: w >= size.width ? (size.width - w) / 2 : 0, y: 0, w, h: rect.height / k };
}

/**
 * Returns the view that shows the whole drawing, never below a minimum scale so text stays readable and never above 1:1.
 * @param size The drawing size in drawing units.
 * @param rect The viewport size in pixels.
 * @param floor The smallest scale Fit may choose.
 */
export function fitView(size, rect, floor) {
  const k = Math.max(floor, Math.min(1, rect.width / size.width, rect.height / size.height));
  return viewAtScale(size, rect, k);
}

/**
 * Returns the view zoomed by a factor around an anchor, clamped to the zoom limits.
 * @param view The current view.
 * @param rect The viewport size in pixels.
 * @param factor The zoom factor, above 1 zooms in.
 * @param anchor The drawing point that keeps its screen position; the view centre when omitted.
 */
export function zoomView(view, rect, factor, anchor) {
  const next = Math.min(MAX_SCALE, Math.max(MIN_SCALE, scaleOf(view, rect) * factor));
  const w = rect.width / next;
  const h = rect.height / next;
  const at = anchor || { x: view.x + view.w / 2, y: view.y + view.h / 2 };
  const fx = (at.x - view.x) / view.w;
  const fy = (at.y - view.y) / view.h;
  return { x: at.x - fx * w, y: at.y - fy * h, w, h };
}

/**
 * Returns the view moved the least needed so a box lies wholly inside it, zoomed out only when the box cannot fit.
 * @param view The current view.
 * @param rect The viewport size in pixels.
 * @param box The box to show, in drawing units.
 * @param pad The clear margin to keep around the box, in drawing units.
 */
export function revealView(view, rect, box, pad) {
  let next = view;
  if (box.w + 2 * pad > view.w || box.h + 2 * pad > view.h) {
    const k = Math.max(MIN_SCALE, Math.min(rect.width / (box.w + 2 * pad), rect.height / (box.h + 2 * pad)));
    next = { x: view.x, y: view.y, w: rect.width / k, h: rect.height / k };
  }
  let { x, y } = next;
  if (box.x - pad < x) x = box.x - pad;
  else if (box.x + box.w + pad > x + next.w) x = box.x + box.w + pad - next.w;
  if (box.y - pad < y) y = box.y - pad;
  else if (box.y + box.h + pad > y + next.h) y = box.y + box.h + pad - next.h;
  return { x, y, w: next.w, h: next.h };
}
