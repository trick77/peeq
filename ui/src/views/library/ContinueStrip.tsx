import { useState } from "react";
import { ThumbFill } from "../../components/ThumbFill";
import { Button } from "../../ui";
import { timeLeft, videoLabel } from "../../format";
import type { LibraryVideo } from "../../api/types";

// Folded, the strip is one row: a library where many videos were started must
// not push the unwatched ones off the first screen. How many a row holds is the
// stylesheet's to know (.contgrid.folded), so this renders one more than the
// widest row, which is also how it tells whether anything is folded away.
const FOLDED = 6;
// The narrowest row. Up to here nothing is ever folded.
const NARROWEST = 2;

// ContinueStrip holds the videos that were started and not finished, above the
// unwatched ones: the likeliest thing to open next.
export function ContinueStrip({
  videos,
  onOpen,
}: {
  videos: LibraryVideo[];
  onOpen: (id: string) => void;
}) {
  const [all, setAll] = useState(false);
  if (videos.length === 0) return null;
  const shown = all ? videos : videos.slice(0, FOLDED);

  return (
    <section aria-label="Continue watching" className="cont">
      <div className={`grid contgrid${all ? "" : " folded"}`}>
        {shown.map((v) => {
          const duration = v.duration_seconds ?? 0;
          const at = v.resume_position_seconds;
          const left = duration > at ? timeLeft(duration - at) : "";
          return (
            <button
              key={v.id}
              type="button"
              className="contcard"
              onClick={() => onOpen(v.id)}
            >
              <span className="thumb">
                <ThumbFill
                  id={v.id}
                  hasThumbnail={v.has_thumbnail}
                  version={v.thumbnail_version}
                />
                {duration > 0 ? (
                  <span className="resume">
                    <i
                      style={{
                        width: `${Math.min(100, Math.round((at / duration) * 100))}%`,
                      }}
                    />
                  </span>
                ) : null}
              </span>
              <span className="conttext">
                <span className="conttitle">
                  {videoLabel(v.title, "failed").text}
                </span>
                <span className="contleft">
                  {left ? `Continue, ${left} left` : "Continue"}
                </span>
              </span>
            </button>
          );
        })}
      </div>
      {videos.length > NARROWEST ? (
        <Button
          type="button"
          variant="ghost"
          small
          onClick={() => setAll((a) => !a)}
        >
          {all ? "Show fewer" : `Show all ${videos.length}`}
        </Button>
      ) : null}
    </section>
  );
}
