import type { Video } from "../../api/types";

type Chapter = Video["chapters"][number];
type KeyPoint = Video["key_points"][number];

export type OutlineEntry = {
  /** null for the highlights that come before the first chapter. */
  chapter: Chapter | null;
  points: KeyPoint[];
};

// buildOutline files each highlight under the chapter it falls in. Highlights
// ahead of the first chapter, or of a video without any, lead the list under no
// heading. Both lists arrive in time order as a rule, but the model writes the
// highlights, so neither is trusted to.
export function buildOutline(
  chapters: Chapter[],
  points: KeyPoint[],
): OutlineEntry[] {
  const entries: OutlineEntry[] = byTime(chapters).map((chapter) => ({
    chapter,
    points: [],
  }));
  const loose: KeyPoint[] = [];
  for (const p of byTime(points)) {
    const home = entries.filter((e) => e.chapter!.ts <= p.ts).at(-1);
    (home ? home.points : loose).push(p);
  }
  return loose.length > 0
    ? [{ chapter: null, points: loose }, ...entries]
    : entries;
}

// chapterAt is the chapter playing at `seconds`, if one has begun.
export function chapterAt<T extends { ts: number }>(
  chapters: T[],
  seconds: number,
): T | undefined {
  let at: T | undefined;
  for (const c of chapters) {
    if (c.ts <= seconds && (!at || c.ts >= at.ts)) at = c;
  }
  return at;
}

function byTime<T extends { ts: number }>(list: T[]): T[] {
  return [...list].sort((a, b) => a.ts - b.ts);
}
