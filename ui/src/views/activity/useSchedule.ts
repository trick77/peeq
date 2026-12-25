import { useCallback, useEffect, useState } from "react";
import {
  listFailedSummaries,
  listUpcoming,
  retryFailedSummaries,
  skipScheduledMeta,
  skipScheduledScan,
  type UpcomingItem,
} from "../../api";
import type { SummaryJob } from "../../api/types";
import { parseSqlUTC } from "../../format";

// The scheduled kinds that can be skipped. Both endpoints are their own undo
// when handed an instant, so one function per kind covers both directions. The
// retention sweep and the yt-dlp check have no stored next run to push out.
const SKIPPABLE: Record<
  string,
  (id: string, at?: string) => Promise<{ previous_at: string }>
> = {
  scan: skipScheduledScan,
  channel_meta: skipScheduledMeta,
};

export function canSkip(item: UpcomingItem): boolean {
  return Boolean(SKIPPABLE[item.kind] && item.subject_id);
}

// rowKey names a scheduled row across refetches: there is one scan and one
// metadata refresh per channel, and an index would move under an open Undo.
export function rowKey(item: UpcomingItem): string {
  return `${item.kind}:${item.subject_id ?? ""}`;
}

export type SkipState = { previousAt: string; busy: boolean };

// useSchedule holds what Activity fetches about the future: peeq's own timed
// work, and the summaries that spent every attempt.
//
// laneSignature is which jobs exist and in what state. It is the refetch key
// because App's poll hands down fresh arrays every 3 seconds while anything
// runs: keyed on those, this would refetch for the whole length of a download.
//
// now is the page's minute tick. Scheduled work that touches no job moves its
// own next run and nothing else, and it says nothing either: a scan that found
// nothing writes no event. So a row whose instant has passed is asked about
// again, at once and then every tick, until the answer moves it.
export function useSchedule(laneSignature: string, now: number) {
  const [items, setItems] = useState<UpcomingItem[]>([]);
  const [truncated, setTruncated] = useState(0);
  // Settled at least once. Never reset, or every job that starts or ends would
  // flash the loading line.
  const [loaded, setLoaded] = useState(false);
  const [failed, setFailed] = useState(false);
  // Skipping moves the schedule and no job, so it needs a trigger of its own.
  const [nonce, setNonce] = useState(0);
  const [skipped, setSkipped] = useState<Record<string, SkipState>>({});
  const [skipError, setSkipError] = useState<string | null>(null);
  const overdue = items.some((i) => i.at && parseSqlUTC(i.at).getTime() <= now);
  // An effect of its own, not a key of the fetch below: keyed there, the row
  // moving back out of "overdue" would fetch once more for nothing.
  useEffect(() => {
    // eslint-disable-next-line react-hooks/set-state-in-effect -- asks again while a run is overdue
    if (overdue) setNonce((n) => n + 1);
  }, [overdue, now]);

  useEffect(() => {
    let active = true;
    listUpcoming()
      .then((up) => {
        if (!active) return;
        // Queued jobs have rows of their own; an older backend still projects
        // them here, without an instant.
        setItems(up.items.filter((i) => i.at && !i.approx));
        setTruncated(up.truncated);
        setFailed(false);
        setLoaded(true);
      })
      .catch(() => {
        if (!active) return;
        setFailed(true);
        setLoaded(true);
      });
    return () => {
      active = false;
    };
  }, [laneSignature, nonce]);

  const forget = useCallback((key: string) => {
    setSkipped((s) => {
      const next = { ...s };
      delete next[key];
      return next;
    });
  }, []);

  const skip = useCallback(
    (item: UpcomingItem) => {
      if (!item.subject_id) return;
      const key = rowKey(item);
      setSkipError(null);
      setSkipped((s) => ({ ...s, [key]: { previousAt: "", busy: true } }));
      SKIPPABLE[item.kind](item.subject_id)
        .then((res) => {
          setSkipped((s) => ({
            ...s,
            [key]: { previousAt: res.previous_at, busy: false },
          }));
          setNonce((n) => n + 1);
        })
        .catch(() => {
          // Nothing moved, so there is nothing an Undo could restore.
          forget(key);
          setSkipError("That could not be skipped. Nothing was changed.");
        });
    },
    [forget],
  );

  // undo hands back the exact instant the skip reported: every channel sits on
  // its own slot in the cycle.
  const undo = useCallback(
    (item: UpcomingItem, previousAt: string) => {
      if (!item.subject_id) return;
      const key = rowKey(item);
      setSkipError(null);
      setSkipped((s) => ({ ...s, [key]: { previousAt, busy: true } }));
      SKIPPABLE[item.kind](item.subject_id, previousAt)
        .then(() => {
          forget(key);
          setNonce((n) => n + 1);
        })
        .catch(() => {
          // The skip did happen, so the Undo stays to be tried again.
          setSkipped((s) => ({ ...s, [key]: { previousAt, busy: false } }));
          setSkipError("That could not be undone. The item is still skipped.");
        });
    },
    [forget],
  );

  // Summaries that ran out of attempts. App does not poll these: they are not
  // work in flight. A failed fetch stays silent, the page has bigger news.
  const [gaveUp, setGaveUp] = useState<SummaryJob[]>([]);
  const [gaveUpNonce, setGaveUpNonce] = useState(0);
  const [retrying, setRetrying] = useState(false);
  useEffect(() => {
    let active = true;
    listFailedSummaries()
      .then((f) => {
        if (active) setGaveUp(f);
      })
      .catch(() => {
        if (active) setGaveUp([]);
      });
    return () => {
      active = false;
    };
  }, [laneSignature, gaveUpNonce]);

  const retryAll = useCallback(() => {
    setRetrying(true);
    retryFailedSummaries()
      .catch(() => {})
      .finally(() => {
        setRetrying(false);
        setGaveUpNonce((n) => n + 1);
      });
  }, []);

  return {
    items,
    truncated,
    loaded,
    failed,
    skipped,
    skipError,
    skip,
    undo,
    gaveUp,
    retrying,
    retryAll,
  };
}
