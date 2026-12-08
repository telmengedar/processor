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
