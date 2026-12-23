import { useEffect, useRef, useState } from "react";
import { downloadPending, ignorePending, listPending } from "../../api/pending";
import type { PendingItem } from "../../api/types";

// How long a burst of live frames is gathered before the list is refetched.
const LIVE_REFRESH_MS = 300;

// useInboxItems owns the inbox's list: the first load, the quiet refreshes the
// live stream asks for, and the two decisions that take an item off it.
export function useInboxItems({
  onCountChange,
  onQueued,
  liveTick,
}: {
  onCountChange?: (n: number | undefined) => void;
  onQueued?: () => void;
  liveTick?: number;
}) {
  const [items, setItems] = useState<PendingItem[]>([]);
  // Whether the first fetch has settled: until then an empty `items` does not
  // mean an empty inbox, and saying so would flash a wrong page.
  const [loaded, setLoaded] = useState(false);
  const [error, setError] = useState<string | null>(null);
  // Whether `items` is the server's answer. After a failed list the count is
  // unknown, and the rail is told so (undefined, no number) rather than left on
  // the last one that happened to arrive. A failed action leaves this alone.
  const [countKnown, setCountKnown] = useState(false);
  const [busyId, setBusyId] = useState<string | null>(null);
  const [bulkBusy, setBulkBusy] = useState(false);

  // Reported as an effect on the length, not from inside a setItems updater:
  // an updater runs during render, where calling the parent's setter is an
  // error, and StrictMode runs it twice. Nothing is reported before the first
  // list settles; the shell has its own count until then.
  const onCountChangeRef = useRef(onCountChange);
  useEffect(() => {
    onCountChangeRef.current = onCountChange;
  });
  useEffect(() => {
    if (!loaded) return;
    onCountChangeRef.current?.(countKnown ? items.length : undefined);
  }, [items.length, loaded, countKnown]);

  // False once the view has unmounted: a stale answer must not arm another
  // refresh from a page the user has left.
  const alive = useRef(true);
  useEffect(() => {
    alive.current = true;
    return () => {
      alive.current = false;
    };
  }, []);

  // Only the newest request may land: a slow first load answering after a
  // refresh would put the older list back.
  //
  // `removals` counts items taken off locally. A list requested before a
  // decision can land after it, still holding the item; such an answer is
  // thrown away and asked for again.
  //
  // A quiet failure keeps the list and any error on screen; the next tick
  // retries. A quiet success clears only an error a failed list left, never
  // one from a decision the user is still reading.
  const requests = useRef(0);
  const removals = useRef(0);
  const listFailed = useRef(false);
  const settled = useRef(false);
  const refreshTimer = useRef<number | undefined>(undefined);

  // Debounced: one scan or summary arrives as a burst of frames.
  function refresh() {
    window.clearTimeout(refreshTimer.current);
    refreshTimer.current = window.setTimeout(
      () => fetchList(true),
      LIVE_REFRESH_MS,
    );
  }

  function fetchList(quiet: boolean) {
    const seq = ++requests.current;
    const asked = removals.current;
    const current = () => alive.current && seq === requests.current;
    listPending()
      .then((list) => {
        if (!current()) return;
        if (asked !== removals.current) {
          refresh();
          return;
        }
        // An unchanged answer keeps the array, so a tick that changed nothing
        // re-renders nothing.
        setItems((prev) =>
          JSON.stringify(prev) === JSON.stringify(list) ? prev : list,
        );
        setCountKnown(true);
        if (listFailed.current) {
          listFailed.current = false;
          setError(null);
        }
        settle();
      })
      .catch((e: Error) => {
        if (!current()) return;
        // Before the first list has settled there is nothing on screen to
        // keep, so even a refresh's failure has to be shown.
        if (quiet && settled.current) return;
        listFailed.current = true;
        setError(e.message);
        setCountKnown(false);
        settle();
      });
  }

  function settle() {
    settled.current = true;
    setLoaded(true);
  }

  useEffect(() => {
    fetchList(false);
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, []);

  useEffect(() => () => window.clearTimeout(refreshTimer.current), []);
  // The tick the page mounts with is already covered by the mount fetch.
  const seenTick = useRef(liveTick);
  useEffect(() => {
    if (liveTick === seenTick.current) return;
    seenTick.current = liveTick;
    refresh();
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [liveTick]);

  function remove(videoID: string) {
    removals.current++;
    setItems((prev) => prev.filter((i) => i.video_id !== videoID));
  }

  // onDone runs in the same commit that takes the item off the list.
  async function decide(
    item: PendingItem,
    kind: "download" | "ignore",
    onDone: () => void,
  ) {
    setBusyId(item.video_id);
    setError(null);
    try {
      await (kind === "download"
        ? downloadPending(item.video_id)
        : ignorePending(item.video_id));
      remove(item.video_id);
      onDone();
      if (kind === "download") onQueued?.();
    } catch (err) {
      setError((err as Error).message);
    } finally {
      setBusyId(null);
    }
  }

  // One request per video, in order: there is no bulk endpoint, and a failure
  // midway stops cleanly with the rest still on the page.
  async function downloadAll(batch: PendingItem[]) {
    setBulkBusy(true);
    setError(null);
    let queuedAny = false;
    try {
      for (const item of batch) {
        await downloadPending(item.video_id);
        remove(item.video_id);
        queuedAny = true;
      }
    } catch (err) {
      setError((err as Error).message);
    } finally {
      setBulkBusy(false);
      if (queuedAny) onQueued?.();
    }
  }

  return {
    items,
    loaded,
    error,
    busyId,
    bulkBusy,
    decide,
    downloadAll,
    refresh,
  };
}
