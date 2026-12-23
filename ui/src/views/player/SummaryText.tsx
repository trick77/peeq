import { memo } from "react";
import { Spinner } from "../../ui";
import type { Video } from "../../api/types";
import { InDepthBody } from "./InDepthBody";

// SummaryText is the reading text under the video: the summary, and the
// in-depth text continuing it. Every state without a summary says so.
//
// Memoised: the Player re-renders on every timeupdate, and none of these props
// change with the playhead.
export const SummaryText = memo(function SummaryText({
  video,
  seek,
}: {
  video: Video;
  seek?: (seconds: number) => void;
}) {
  switch (video.summary_status) {
    case "done":
      break;
    // Covers both "there are no captions" and "the captions turned out to be
    // music", so the words have to fit both.
    case "no_transcript":
      return <p className="readnote">No speech in this video.</p>;
    // No has_subtitles split, unlike the reading page: every downloaded video
    // has a summary job, so one without captions is queued, not waiting on
    // YouTube.
    case "pending":
    case "running":
      return (
        <p className="readnote">
          <Spinner size="15px" />
          Summarizing
        </p>
      );
    case "error":
      return <p className="errline">Summarization failed.</p>;
    default:
      return <p className="readnote">No summary yet.</p>;
  }

  const paragraphs = video.summary.split(/\n\n+/).filter((p) => p.trim());
  return (
    <>
      {paragraphs.length > 0 ? (
        <div className="prose">
          {paragraphs.map((p, i) => (
            <p key={i}>{p}</p>
          ))}
          {/* Absent for a video analysed before the step existed. */}
          {video.in_depth ? (
            <InDepthBody text={video.in_depth} seek={seek} />
          ) : null}
        </div>
      ) : (
        <p className="readnote">No summary text.</p>
      )}
      {/* The summary is done, the indexing step behind it is not. Not a
          summary failure: the text is right there. */}
      {video.indexed ? null : <p className="readnote">Not searchable yet.</p>}
    </>
  );
});
