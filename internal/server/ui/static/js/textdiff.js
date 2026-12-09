const CELL_LIMIT = 4_000_000;

function align(base, side) {
  const n = base.length;
  const m = side.length;
  const keep = new Array(n).fill(false);
  const inserted = new Map();
  const put = (at, line) => {
    if (!inserted.has(at)) inserted.set(at, []);
    inserted.get(at).push(line);
  };
  if ((n + 1) * (m + 1) > CELL_LIMIT) {
    side.forEach((line) => put(0, line));
    return { keep, inserted };
  }
  const width = m + 1;
  const table = new Uint32Array((n + 1) * width);
  for (let i = n - 1; i >= 0; i -= 1) {
    for (let j = m - 1; j >= 0; j -= 1) {
      table[i * width + j] = base[i] === side[j] ? table[(i + 1) * width + j + 1] + 1 : Math.max(table[(i + 1) * width + j], table[i * width + j + 1]);
    }
  }
  let i = 0;
  let j = 0;
  while (i < n && j < m) {
    if (base[i] === side[j]) {
      keep[i] = true;
      i += 1;
      j += 1;
    } else if (table[(i + 1) * width + j] >= table[i * width + j + 1]) {
      i += 1;
    } else {
      put(i, side[j]);
      j += 1;
    }
  }
  while (j < m) {
    put(n, side[j]);
    j += 1;
  }
  return { keep, inserted };
}

function sameLines(a, b) {
  return a.length === b.length && a.every((line, index) => line === b[index]);
}

function userFirst(rows) {
  const out = [];
  let run = [];
  const flush = () => {
    for (const row of run.filter((r) => r.tag === "theirs")) {
      const twin = run.find((r) => r.tag === "mine" && r.text === row.text);
      if (!twin) continue;
      twin.tag = "both";
      run.splice(run.indexOf(row), 1);
    }
    out.push(...run.filter((row) => row.tag.endsWith("-del")), ...run.filter((row) => row.tag === "mine" || row.tag === "both"), ...run.filter((row) => row.tag === "theirs"));
    run = [];
  };
  for (const row of rows) {
    if (row.tag === "same") {
      flush();
      out.push(row);
    } else run.push(row);
  }
  flush();
  return out;
}

/**
 * Compares two edits of the same text line by line against the text they both started from.
 * Each row says whose line it is (unchanged, added or removed by mine, by theirs or by both); in a changed stretch the removals come first, then the user's lines, then theirs, and a line both added counts once.
 * @param base The lines both sides started from.
 * @param mine The lines of the user's edit.
 * @param theirs The lines of the newer revision.
 */
export function threeWay(base, mine, theirs) {
  const a = align(base, mine);
  const b = align(base, theirs);
  const rows = [];
  for (let i = 0; i <= base.length; i += 1) {
    const mineAdded = a.inserted.get(i) || [];
    const theirsAdded = b.inserted.get(i) || [];
    if (mineAdded.length > 0 && sameLines(mineAdded, theirsAdded)) mineAdded.forEach((text) => rows.push({ tag: "both", text }));
    else {
      mineAdded.forEach((text) => rows.push({ tag: "mine", text }));
      theirsAdded.forEach((text) => rows.push({ tag: "theirs", text }));
    }
    if (i === base.length) break;
    const byMine = a.keep[i];
    const byTheirs = b.keep[i];
    if (byMine && byTheirs) rows.push({ tag: "same", text: base[i] });
    else if (!byMine && !byTheirs) rows.push({ tag: "both-del", text: base[i] });
    else rows.push({ tag: byMine ? "theirs-del" : "mine-del", text: base[i] });
  }
  return userFirst(rows);
}

const REMOVED = new Set(["mine-del", "theirs-del", "both-del"]);

/**
 * Builds the proposal that holds the changes of both sides: unchanged lines and every added or changed line, the user's lines before the other side's at the same place, without the lines either side removed.
 * @param rows The rows of threeWay.
 */
export function combinedText(rows) {
  return rows.filter((row) => !REMOVED.has(row.tag)).map((row) => row.text).join("\n");
}

/**
 * Collapses the unchanged stretches of a comparison to a few lines of context, so the first difference is visible at once.
 * @param rows The rows of threeWay.
 * @param context How many unchanged lines to keep next to a difference.
 */
export function collapseRows(rows, context = 1) {
  const near = rows.map((row, index) => row.tag !== "same" || rows.slice(Math.max(0, index - context), index + context + 1).some((other) => other.tag !== "same"));
  const out = [];
  let hidden = 0;
  rows.forEach((row, index) => {
    if (near[index]) {
      if (hidden > 0) out.push({ tag: "gap", count: hidden });
      hidden = 0;
      out.push(row);
    } else hidden += 1;
  });
  if (hidden > 0) out.push({ tag: "gap", count: hidden });
  return out;
}

/**
 * Splits a text into lines; no text at all has no lines.
 * @param text The text, or null for an absent value.
 */
export function linesOf(text) {
  return text === null ? [] : text.split("\n");
}
