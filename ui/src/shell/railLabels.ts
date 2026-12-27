import { useCallback, useRef, useState } from "react";

// Not peeq.rail.collapsed: browsers that ran an older version still hold that
// one, and what they once chose there was a different rail.
const RAIL_LABELS_KEY = "peeq.railLabels";

/**
 * Does this browser show the words under the rail's icons? Shown unless it was
 * told otherwise. Guarded like readSignedInHint: there may be no window, and a
 * browser can refuse storage.
 */
export function readRailLabels(): boolean {
  try {
    return (
      typeof window === "undefined" ||
      window.localStorage?.getItem(RAIL_LABELS_KEY) !== "0"
    );
  } catch {
    return true;
  }
}

export function writeRailLabels(shown: boolean) {
  try {
    window.localStorage?.setItem(RAIL_LABELS_KEY, shown ? "1" : "0");
  } catch {
    /* storage blocked — the toggle still works, it just forgets. */
  }
}

/**
 * The state and its toggle. Read in the initializer, not an effect: a reload
 * must not draw the wide rail first. The toggle is stable because Rail is
 * memoised.
 */
export function useRailLabels(): [shown: boolean, toggle: () => void] {
  const [shown, setShown] = useState(readRailLabels);
  const latest = useRef(shown);
  const toggle = useCallback(() => {
    latest.current = !latest.current;
    writeRailLabels(latest.current);
    setShown(latest.current);
  }, []);
  return [shown, toggle];
}
