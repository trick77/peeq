import type { PendingItem, VideoSort } from "../../api/types";

// sortKey is the date an item orders by: its publish date when known, else
// the day the scan discovered it. This mirrors the Library's air_* clauses'
// COALESCE(published_at, date(created_at)) ORDER BY, so a dateless row (one
// the scanner hasn't healed yet) still lands somewhere sensible instead of
// sinking to the bottom. discovered_at is a datetime; slicing to 10 chars
// keeps the comparison on the same YYYY-MM-DD granularity as published_at.
function sortKey(i: PendingItem): string {
  return i.published_at || i.discovered_at.slice(0, 10);
}

// compareBy returns the comparator for one INBOX_SORT_OPTIONS id, matching the
// backend's sortClauses (videos/store.go) so the two lists order alike.
// video_id is the final tiebreak everywhere, which is what keeps the list
// from reshuffling between renders when the primary keys tie.
export function compareBy(
  sort: VideoSort,
): (a: PendingItem, b: PendingItem) => number {
  const byID = (a: PendingItem, b: PendingItem) =>
    a.video_id.localeCompare(b.video_id);
  switch (sort) {
    case "oldest":
      return (a, b) => sortKey(a).localeCompare(sortKey(b)) || byID(a, b);
    case "longest":
      return (a, b) =>
        (b.duration_seconds || 0) - (a.duration_seconds || 0) || byID(a, b);
    case "title":
      return (a, b) =>
        a.title.localeCompare(b.title, undefined, { sensitivity: "base" }) ||
        byID(a, b);
    default:
      return (a, b) => sortKey(b).localeCompare(sortKey(a)) || byID(a, b);
  }
}

export function matchesSearch(item: PendingItem, search: string): boolean {
  const q = search.trim().toLowerCase();
  return (
    q === "" ||
    item.title.toLowerCase().includes(q) ||
    (item.channel_name ?? "").toLowerCase().includes(q)
  );
}

// channelsOf lists the channels present, by name. Two channels can share a
// display name; the id tiebreak keeps those from swapping places as items go.
export function channelsOf(
  items: PendingItem[],
): { id: string; name: string }[] {
  const seen = new Map<string, string>();
  for (const it of items) {
    if (it.channel_id && !seen.has(it.channel_id)) {
      seen.set(it.channel_id, it.channel_name || it.channel_id);
    }
  }
  return Array.from(seen, ([id, name]) => ({ id, name })).sort(
    (a, b) =>
      a.name.localeCompare(b.name, undefined, {
        sensitivity: "base",
        numeric: true,
      }) || a.id.localeCompare(b.id),
  );
}

// videoURL is the item on YouTube. The ledger's url is best-effort, and a peeq
// video id IS the YouTube id, so the fallback is always right.
export function videoURL(item: PendingItem): string {
  return item.url || `https://www.youtube.com/watch?v=${item.video_id}`;
}
