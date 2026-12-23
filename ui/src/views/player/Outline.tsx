import { memo, type ReactNode } from "react";
import { formatDuration } from "../../format";
import { seekOnClick } from "../../selection";
import type { Video } from "../../api/types";
import { buildOutline } from "./chapters";

// Outline is the video's structure in one list: its chapters, each with the
// highlights that fall inside it, and the one playing now lit.
//
// Without a seek (a video whose file was removed) the rows are text: a button
// there could only do nothing.
//
// Memoised: the Player re-renders on every timeupdate. `currentTs` is the start
// of the chapter playing, not the playhead, so it moves once a chapter.
export const Outline = memo(function Outline({
  video,
  currentTs,
  seek,
}: {
  video: Video;
  currentTs?: number;
  seek?: (seconds: number) => void;
}) {
  const row = (ts: number, text: string, kind: "chap" | "point"): ReactNode => {
    const body = (
      <>
        <span className="ts">{formatDuration(ts)}</span>
        <span>{text}</span>
      </>
    );
    return seek ? (
      <button
        type="button"
        className={`outrow ${kind}`}
        aria-current={kind === "chap" && ts === currentTs ? "true" : undefined}
        onClick={seekOnClick(seek, ts)}
      >
        {body}
      </button>
    ) : (
      <div className={`outrow ${kind}`}>{body}</div>
    );
  };

  return (
    <ol className="outlist">
      {buildOutline(video.chapters, video.key_points).map((e, i) => (
        <li key={i}>
          {e.chapter ? row(e.chapter.ts, e.chapter.title, "chap") : null}
          {e.points.length > 0 ? (
            <ul aria-label="Highlights">
              {e.points.map((p, j) => (
                <li key={j}>{row(p.ts, p.text, "point")}</li>
              ))}
            </ul>
          ) : null}
        </li>
      ))}
    </ol>
  );
});
