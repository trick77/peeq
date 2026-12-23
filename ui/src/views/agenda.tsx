import { type IconName } from "../icons";
import { parseSqlUTC } from "../format";

// agenda is the vocabulary Activity's planned and finished rows share: the
// wording, the icons and the time arithmetic.

// plannedWhen labels a FUTURE row, coarsely. It never says "ago": an item whose
// instant has passed is one the worker has not reached yet (YouTube is paused,
// say), so it is "soon".
export function plannedWhen(atStr: string | undefined, now: number): string {
  if (!atStr) return "up next";
  const secs = Math.round((parseSqlUTC(atStr).getTime() - now) / 1000);
  if (secs < 60) return "soon";
  if (secs < 3600) return `in ${Math.round(secs / 60)}m`;
  if (secs < 86400) return `in ${Math.round(secs / 3600)}h`;
  return `in ${Math.round(secs / 86400)}d`;
}

// clockOf renders a backend timestamp as a wall clock in the viewer's zone.
export function clockOf(at: string): string {
  const d = parseSqlUTC(at);
  return `${String(d.getHours()).padStart(2, "0")}:${String(d.getMinutes()).padStart(2, "0")}`;
}

// leadCap uppercases a leading lowercase ASCII letter, without mangling a
// number ("3 new") or a term that is already cased ("512 MB").
export function leadCap(s: string): string {
  const c = s.charCodeAt(0);
  return c >= 97 && c <= 122 ? s[0].toUpperCase() + s.slice(1) : s;
}

// KIND maps an event/projection kind to its icon and display label. The label
// is the fallback subject for an event without one (retention, yt-dlp).
const KIND: Record<string, { icon: IconName; label: string }> = {
  scan: { icon: "search", label: "Scan" },
  channel_meta: { icon: "refresh", label: "Metadata" },
  download: { icon: "download", label: "Download" },
  summary: { icon: "alignLeft", label: "Summary" },
  retention: { icon: "trash", label: "Cleanup" },
  ytdlp: { icon: "settings", label: "yt-dlp" },
  access: { icon: "warning", label: "Access" },
};

export function kindOf(k: string): { icon: IconName; label: string } {
  return KIND[k] ?? { icon: "clock", label: k };
}

const CHANNEL_KINDS = new Set(["scan", "channel_meta"]);
const VIDEO_KINDS = new Set(["download", "summary"]);

// subjectNode renders a row's subject as a link when we know what it points at,
// plain text otherwise.
//
// A video link can outlive its video: the log freezes the title and is never
// re-joined. That is not guarded here, because the player answers a missing id
// with its own error line.
export function subjectNode(
  kind: string,
  subjectID: string | undefined,
  text: string,
  onOpenChannel?: (id: string) => void,
  onOpenVideo?: (id: string) => void,
) {
  const open = CHANNEL_KINDS.has(kind)
    ? onOpenChannel
    : VIDEO_KINDS.has(kind)
      ? onOpenVideo
      : undefined;
  if (!subjectID || !open) return text;
  return (
    <button type="button" className="act-link" onClick={() => open(subjectID)}>
      {text}
    </button>
  );
}
