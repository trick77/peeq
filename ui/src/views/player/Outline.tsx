import { memo, useRef, type ReactNode } from "react";
import { formatDuration } from "../../format";
import { seekOnClick } from "../../selection";
import type { OutlineEntry } from "./chapters";
import { useFollowRow } from "./useFollowRow";

// Outline is the video's structure in one list: its chapters, each with the
// highlights that fall inside it, and the row reached last marked, whichever of
// the two it is.
//
// Without a seek (a video whose file was removed) the rows are text: a button
// there could only do nothing, and nothing is playing to mark.
//
// Memoised: the Player re-renders on every timeupdate, about four times a
// second. Every prop holds still across those, and `current` is the key of the
// marked row, not the playhead, so it moves once a row.
export const Outline = memo(function Outline({
  entries,
  current,
  seek,
  onPick,
}: {
  entries: OutlineEntry[];
  current?: string;
  seek?: (seconds: number) => void;
  // onPick reports the row clicked. The time alone cannot say which one it was:
  // a chapter and its first highlight may share theirs.
  onPick?: (key: string) => void;
}) {
  const listRef = useRef<HTMLOListElement>(null);
  useFollowRow(listRef, current);

  const row = (
    key: string,
    ts: number,
    text: string,
    kind: "chap" | "point",
  ): ReactNode => {
    const body = (
      <>
        <span className="ts">{formatDuration(ts)}</span>
        <span className="tx">{text}</span>
      </>
    );
    return seek ? (
      <button
        type="button"
        className={`outrow ${kind}`}
        aria-current={key === current ? "true" : undefined}
        onClick={seekOnClick((seconds) => {
          onPick?.(key);
          seek(seconds);
        }, ts)}
      >
        {body}
      </button>
    ) : (
      <div className={`outrow ${kind}`}>{body}</div>
    );
  };

  return (
    <ol className="outlist" ref={listRef}>
      {entries.map(({ chapter, points }) => (
        <li key={chapter?.key ?? "loose"}>
          {chapter ? row(chapter.key, chapter.ts, chapter.title, "chap") : null}
          {points.length > 0 ? (
            <ul
              aria-label="Highlights"
              className={chapter ? "under" : undefined}
            >
              {points.map((p) => (
                <li key={p.key}>{row(p.key, p.ts, p.text, "point")}</li>
              ))}
            </ul>
          ) : null}
        </li>
      ))}
    </ol>
  );
});
