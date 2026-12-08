function cursorPager(fetchPage, shape) {
  let generation = 0;
  let filter = {};
  let cursor = null;

  async function run(mine, cursorValue) {
    const query = { ...filter, cursor: cursorValue };
    let page;
    try {
      page = await fetchPage(query);
    } catch (error) {
      if (mine !== generation) return null;
      throw error;
    }
    if (mine !== generation) return null;
    cursor = page.continue ?? null;
    return shape(page, query, cursor !== null);
  }

  return {
    reset(nextFilter) {
      generation += 1;
      filter = nextFilter;
      cursor = null;
      return run(generation, undefined);
    },
    more() {
      return run(generation, cursor);
    },
  };
}

/**
 * Creates the cursor pager behind the process list; a response is delivered only while its filter generation is still current.
 * @param fetchPage Loads one page for a prefix and an optional cursor.
 */
export function createPager(fetchPage) {
  const pager = cursorPager(fetchPage, (page, query, hasMore) => ({ processes: page.processes, hasMore, prefix: query.prefix }));
  return { reset: (prefix) => pager.reset({ prefix }), more: pager.more };
}

/**
 * Creates the cursor pager behind the runs list; a response is delivered only while its filter generation is still current.
 * @param fetchPage Loads one page for a query and an optional cursor.
 */
export function createRunPager(fetchPage) {
  return cursorPager(fetchPage, (page, query, hasMore) => ({ runs: page.runs, hasMore, recording: page.recording }));
}

/**
 * Creates the cursor pager behind the loops list; a response is delivered only while its generation is still current.
 * @param fetchPage Loads one page for an optional cursor.
 */
export function createLoopPager(fetchPage) {
  const pager = cursorPager(fetchPage, (page, query, hasMore) => ({ loops: page.loops, hasMore }));
  return { reset: () => pager.reset({}), more: pager.more };
}
