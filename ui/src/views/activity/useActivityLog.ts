import { useEffect, useRef, useState } from "react";
import { useDebouncedValue } from "../../hooks/useDebouncedValue";
import { listActivity, type ActivityEvent } from "../../api";

export const PAGE_SIZE = 20;

// matchesSearch is the client-side twin of the store's LIKE filter, applied to
// LIVE events only: they arrive over SSE and have never been through the
// server's query. Same three fields, same case-insensitive contains.
function matchesSearch(e: ActivityEvent, search: string): boolean {
  if (!search) return true;
  const q = search.toLowerCase();
  return [e.subject, e.summary, e.detail].some((f) =>
    (f ?? "").toLowerCase().includes(q),
  );
}

// newestFirst is the server's order (id descending), which paging back from
// the last row relies on.
function newestFirst(events: ActivityEvent[]): ActivityEvent[] {
  return events.sort((a, b) => b.id - a.id);
}

// reachOf is the id the rows held reach back to while the server has more
// behind them; 0 once they are the whole log. A live event at or below it is
// left to paging back: App's live buffer is not gapless (the stream has no
// replay), and such a row under the page would become loadMore's cursor and
// skip everything between it and the page.
function reachOf(rows: ActivityEvent[], hasMore: boolean): number {
  return hasMore && rows.length > 0 ? rows[rows.length - 1].id : 0;
}

// useActivityLog holds the log of finished work, newest first. The search is a
// server query, because the client only holds the pages it has loaded. The live
// events come from App, which owns the one SSE subscription: the hub has no
// memory, so a subscription here would miss everything that happened while
// another page was open.
export function useActivityLog(live: ActivityEvent[], search: string) {
  const [events, setEvents] = useState<ActivityEvent[]>([]);
  const [hasMore, setHasMore] = useState(false);
  const [loaded, setLoaded] = useState(false);
  const [loadingMore, setLoadingMore] = useState(false);
  // Two slots on purpose: `error` means there is no log to show, `moreError`
  // that paging back failed while a good log is on screen.
  const [error, setError] = useState<string | null>(null);
  const [moreError, setMoreError] = useState<string | null>(null);
  const query = useDebouncedValue(search.trim(), 250);
  // The query the rows on screen are the answer to: it tells a refetch of the
  // same query (merge) from a new one (replace).
  const answeredQuery = useRef(query);

  useEffect(() => {
    let active = true;
    listActivity(undefined, PAGE_SIZE, query || undefined)
      .then((page) => {
        if (!active) return;
        // Merge, not replace, when the query is unchanged: a live event can
        // arrive between the server building this page and it landing here.
        // Across a query change only rows newer than the whole page survive.
        //
        // Read before setEvents, not inside the updater: React runs the updater
        // after the ref below has been reassigned.
        const previousQuery = answeredQuery.current;
        answeredQuery.current = query;
        const newest = page.events.length > 0 ? page.events[0].id : null;
        const reach = reachOf(page.events, page.has_more);
        setEvents((prev) => {
          const ids = new Set(page.events.map((e) => e.id));
          const liveOnly = prev.filter(
            (e) =>
              !ids.has(e.id) &&
              e.id > reach &&
              matchesSearch(e, query) &&
              (previousQuery === query || (newest !== null && e.id > newest)),
          );
          // By id, not live rows first: App collects more live events than a
          // page holds, so the older ones belong BELOW this page's rows.
          return newestFirst([...liveOnly, ...page.events]);
        });
        setHasMore(page.has_more);
        setLoaded(true);
        setError(null);
        setMoreError(null);
      })
      .catch((e: Error) => {
        if (active) setError(e.message);
      });
    return () => {
      active = false;
    };
  }, [query]);

  // Keyed on id, so a reconnect that replays an event cannot double it.
  useEffect(() => {
    if (live.length === 0) return;
    // eslint-disable-next-line react-hooks/set-state-in-effect -- merges the live buffer into the paged rows
    setEvents((prev) => {
      const seen = new Set(prev.map((e) => e.id));
      const reach = reachOf(prev, hasMore);
      const fresh = live.filter(
        (e) => !seen.has(e.id) && e.id > reach && matchesSearch(e, query),
      );
      if (fresh.length === 0) return prev;
      return newestFirst([...fresh, ...prev]);
    });
  }, [live, query, hasMore]);

  // Pages back from the oldest row held. Keyset, not offset, so a live event
  // arriving mid-read cannot shift the window and duplicate a row.
  function loadMore() {
    const oldest = events[events.length - 1];
    if (!oldest || loadingMore) return;
    setLoadingMore(true);
    setMoreError(null);
    // The box can change while this is in flight; its rows then belong to a
    // query that is no longer on screen.
    const forQuery = query;
    listActivity(oldest.id, PAGE_SIZE, query || undefined)
      .then((page) => {
        if (answeredQuery.current !== forQuery) return;
        setEvents((prev) => {
          const seen = new Set(prev.map((e) => e.id));
          return [...prev, ...page.events.filter((e) => !seen.has(e.id))];
        });
        setHasMore(page.has_more);
      })
      .catch((e: Error) => setMoreError(e.message))
      .finally(() => setLoadingMore(false));
  }

  return {
    events,
    hasMore,
    loaded,
    loadingMore,
    error,
    moreError,
    loadMore,
  };
}
