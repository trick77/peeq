import { useEffect, useRef, useState } from "react";
import { getVideo } from "../../api/videos";
import type { Video } from "../../api/types";
import { useStableCallback } from "../../hooks/useStableCallback";

// Reading is one entry of what peeq wrote about a video. An error is kept only
// until the next request starts: reselecting the card asks again.
export type Reading = { video?: Video; error?: string };

function sameVideo(a: Video, b: Video): boolean {
  return JSON.stringify(a) === JSON.stringify(b);
}

// useReadings is the Inbox's cache of what peeq read, one entry per video. It
// lives with the view, so leaving the Inbox forgets everything.
export function useReadings() {
  const [entries, setEntries] = useState<Record<string, Reading>>({});
  const entriesRef = useRef(entries);
  // One live request token per video. A response counts only while its token is
  // still the active one: forgetting removes it, and a later load mints a fresh
  // token.
  const active = useRef(new Map<string, number>());
  // Ids whose refresh request arrived while another was in flight: the current
  // answer is left to settle, then one more request is made.
  const dirty = useRef(new Set<string>());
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
        const cur = entriesRef.current[id];
        if (cur?.video && sameVideo(cur.video, video)) {
          // Revalidation answered the same text: keep the entry's identity.
        } else {
          put(id, { video });
        }
        if (dirty.current.delete(id)) fetchNow(id);
      },
      (e: unknown) => {
        if (!mounted.current || active.current.get(id) !== token) return;
        active.current.delete(id);
        const cur = entriesRef.current[id];
        const hasText = !!cur?.video && (cur.video.summary ?? "").trim() !== "";
        // A quiet revalidation must not replace good summary text with a
        // failure; an empty cached page has nothing to protect.
        if (!hasText) {
          put(id, {
            error: e instanceof Error ? e.message : String(e),
          });
        }
        if (dirty.current.delete(id)) fetchNow(id);
      },
    );
  }

  function fetchNow(id: string) {
    const cur = entriesRef.current[id];
    if (cur && !cur.video) put(id, null);
    start(id);
  }

  const get = useStableCallback((id: string) => entriesRef.current[id]);

  const load = useStableCallback((id: string) => {
    if (active.current.has(id)) return;
    fetchNow(id);
  });

  // refresh is for an event that says the server's text moved on: unlike load
  // it does not vanish when an older request is still in flight, it asks again
  // once that one settles.
  const refresh = useStableCallback((id: string) => {
    if (active.current.has(id)) {
      dirty.current.add(id);
      return;
    }
    fetchNow(id);
  });

  const prefetch = useStableCallback((id: string) => {
    if (entriesRef.current[id] || active.current.has(id)) return;
    start(id);
  });

  const forget = useStableCallback((id: string) => {
    active.current.delete(id);
    dirty.current.delete(id);
    put(id, null);
  });

  const prune = useStableCallback((keep: Set<string>) => {
    for (const id of Array.from(active.current.keys())) {
      if (!keep.has(id)) {
        active.current.delete(id);
        dirty.current.delete(id);
      }
    }
    for (const id of Array.from(dirty.current)) {
      if (!keep.has(id)) dirty.current.delete(id);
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

  return { get, load, refresh, prefetch, forget, prune };
}
