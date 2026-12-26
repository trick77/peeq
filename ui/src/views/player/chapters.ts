import type { Video } from "../../api/types";

type Chapter = Video["chapters"][number];
type KeyPoint = Video["key_points"][number];

/** key names a row among all rows of the outline, where two may share a time. */
type Keyed<T> = T & { key: string };

export type OutlineEntry = {
  /** null for the highlights that come before the first chapter. */
  chapter: Keyed<Chapter> | null;
  points: Keyed<KeyPoint>[];
};

// buildOutline files each highlight under the chapter it falls in. Highlights
// ahead of the first chapter, or of a video without any, lead the list under no
// heading. Both lists arrive in time order as a rule, but the model writes the
// highlights, so neither is trusted to.
export function buildOutline(
  chapters: Chapter[],
  points: KeyPoint[],
): OutlineEntry[] {
  const entries: OutlineEntry[] = keyed(chapters, "chap").map((chapter) => ({
    chapter,
    points: [],
  }));
  const loose: Keyed<KeyPoint>[] = [];
  for (const p of keyed(points, "point")) {
    const home = entries.filter((e) => e.chapter!.ts <= p.ts).at(-1);
    (home ? home.points : loose).push(p);
  }
  return loose.length > 0
    ? [{ chapter: null, points: loose }, ...entries]
    : entries;
}

// currentRow is the key of the row reached last at `seconds`, chapter or
// highlight, if any has been. Rows sharing that time are told apart by `picked`,
// the row clicked last; without it the topmost one stands for them all.
export function currentRow(
  entries: OutlineEntry[],
  seconds: number,
  picked?: string,
): string | undefined {
  let at: { ts: number; key: string } | undefined;
  for (const { chapter, points } of entries) {
    for (const row of chapter ? [chapter, ...points] : points) {
      if (row.ts > seconds) continue;
      if (!at || row.ts > at.ts || (row.ts === at.ts && row.key === picked))
        at = row;
    }
  }
  return at?.key;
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

function keyed<T extends { ts: number }>(list: T[], kind: string): Keyed<T>[] {
  return byTime(list).map((row, i) => ({ ...row, key: `${kind}-${i}` }));
}

function byTime<T extends { ts: number }>(list: T[]): T[] {
  return [...list].sort((a, b) => a.ts - b.ts);
}
