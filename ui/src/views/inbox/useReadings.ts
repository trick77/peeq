import { useEffect, useRef, useState } from "react";
import { getVideo } from "../../api/videos";
import type { Video } from "../../api/types";
import { useStableCallback } from "../../hooks/useStableCallback";

// Reading is one entry of what peeq wrote about a video. An error is kept only
// until the next request starts: reselecting the card asks again.
export type Reading = { video?: Video; error?: string };

// useReadings is the Inbox's cache of what peeq read, one entry per video. It
// lives with the view, so leaving the Inbox forgets everything.
export function useReadings() {
  const [entries, setEntries] = useState<Record<string, Reading>>({});
  const entriesRef = useRef(entries);
  // One live request token per video. A response counts only while its token is
  // still the active one: forgetting increments nothing, it just removes it,
  // and a later load mints a fresh token.
  const active = useRef(new Map<string, number>());
  const seq = useRef(0);
  const mounted = useRef(true);
  useEffect(() => {
    mounted.current = true;
    return () => {
      mounted.current = false;
    };
  }, []);

  function put(id: string, entry: Reading | null) {
    const next = { ...entriesRef.current };
    if (entry === null) {
      if (!(id in next)) return;
      delete next[id];
    } else {
      next[id] = entry;
    }
    entriesRef.current = next;
    if (mounted.current) setEntries(next);
  }

  function start(id: string) {
    const token = ++seq.current;
    active.current.set(id, token);
    getVideo(id).then(
      (video) => {
        if (!mounted.current || active.current.get(id) !== token) return;
        active.current.delete(id);
        put(id, { video });
      },
      (e: unknown) => {
        if (!mounted.current || active.current.get(id) !== token) return;
        active.current.delete(id);
        // A quiet revalidation must not replace good text with a failure.
        if (entriesRef.current[id]?.video) return;
        put(id, {
          error: e instanceof Error ? e.message : String(e),
        });
      },
    );
  }

  const get = useStableCallback((id: string) => entriesRef.current[id]);

  const load = useStableCallback((id: string) => {
    if (active.current.has(id)) return;
    const cur = entriesRef.current[id];
    if (cur && !cur.video) put(id, null);
    start(id);
  });

  const prefetch = useStableCallback((id: string) => {
    if (entriesRef.current[id] || active.current.has(id)) return;
    start(id);
  });

  const forget = useStableCallback((id: string) => {
    active.current.delete(id);
    put(id, null);
  });

  const prune = useStableCallback((keep: Set<string>) => {
    for (const id of Array.from(active.current.keys())) {
      if (!keep.has(id)) active.current.delete(id);
    }
    const cur = entriesRef.current;
    let changed = false;
    const next: Record<string, Reading> = {};
    for (const [id, entry] of Object.entries(cur)) {
      if (keep.has(id)) next[id] = entry;
      else changed = true;
    }
    if (!changed) return;
    entriesRef.current = next;
    if (mounted.current) setEntries(next);
  });

  return { get, load, prefetch, forget, prune };
}
