/**
 * Creates the cursor pager behind the process list; a response is delivered only while its filter generation is still current.
 * @param fetchPage Loads one page for a prefix and an optional cursor.
 */
export function createPager(fetchPage) {
  let generation = 0;
  let prefix = "";
  let cursor = null;

  async function run(mine, query) {
    let page;
    try {
      page = await fetchPage(query);
    } catch (error) {
      if (mine !== generation) return null;
      throw error;
    }
    if (mine !== generation) return null;
    cursor = page.continue ?? null;
    return { processes: page.processes, hasMore: cursor !== null, prefix: query.prefix };
  }

  return {
    reset(nextPrefix) {
      generation += 1;
      prefix = nextPrefix;
      cursor = null;
      return run(generation, { prefix, cursor: undefined });
    },
    more() {
      return run(generation, { prefix, cursor });
    },
  };
}

/**
 * Creates the cursor pager behind the runs list; a response is delivered only while its filter generation is still current.
 * @param fetchPage Loads one page for a query and an optional cursor.
 */
export function createRunPager(fetchPage) {
  let generation = 0;
  let query = {};
  let cursor = null;

  async function run(mine, cursorValue) {
    let page;
    try {
      page = await fetchPage({ ...query, cursor: cursorValue });
    } catch (error) {
      if (mine !== generation) return null;
      throw error;
    }
    if (mine !== generation) return null;
    cursor = page.continue ?? null;
    return { runs: page.runs, hasMore: cursor !== null, recording: page.recording };
  }

  return {
    reset(nextQuery) {
      generation += 1;
      query = nextQuery;
      cursor = null;
      return run(generation, undefined);
    },
    more() {
      return run(generation, cursor);
    },
  };
}
