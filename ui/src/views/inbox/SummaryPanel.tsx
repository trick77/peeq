import { useEffect, useRef, useState } from "react";
import { Spinner } from "../../ui";
import { getVideo } from "../../api/videos";
import { categoryMeta } from "../../categories";
import type { PendingItem, Video } from "../../api/types";
import type { SummaryStatus } from "../../api/enums";
import { ReadingBody } from "../reading/ReadingBody";
import { hasPage, readState } from "./state";
import { videoURL } from "./order";

export type SummaryEvent = { videoId: string; status: SummaryStatus };

// useReading loads what peeq wrote about the item. It asks again when the
// item's own state moves on, which is how a summary that finishes while its
// video is open appears.
//
// A finished summary is announced twice, and the in-depth text lands before the
// second time without the status moving, so every "done" counts.
function useReading(item: PendingItem, summaryEvent?: SummaryEvent | null) {
  const [got, setGot] = useState<{
    id: string;
    video?: Video;
    error?: string;
  } | null>(null);
  const { video_id: id, summary_status, has_subtitles } = item;
  const page = hasPage(item);
  const done =
    summaryEvent?.videoId === id && summaryEvent.status === "done"
      ? summaryEvent
      : null;
  useEffect(() => {
    if (!page) return;
    let active = true;
    getVideo(id)
      .then((video) => {
        if (active) setGot({ id, video });
      })
      .catch((e: Error) => {
        if (active) setGot({ id, error: e.message });
      });
    return () => {
      active = false;
    };
  }, [id, page, summary_status, has_subtitles, done]);
  // Never the previous item's text under this one's card.
  return got?.id === id ? got : null;
}

function categoryLabel(item: PendingItem): string {
  const cat = categoryMeta(item.category);
  if (!cat) return "";
  const subs = (item.subcategories ?? []).map((s) => s.label);
  return subs.length > 0 ? `${cat.label}: ${subs.join(", ")}` : cat.label;
}

// SummaryPanel is what peeq read of the open card, across the full width under
// the card's row. Title, length and the decision stay on the card.
export function SummaryPanel({
  item,
  onChanged,
  summaryEvent,
}: {
  item: PendingItem;
  /** Something about the item changed on the server. */
  onChanged: () => void;
  summaryEvent?: SummaryEvent | null;
}) {
  const got = useReading(item, summaryEvent);
  const category = categoryLabel(item);

  // Opened under the last row on screen, the text would be out of sight. The
  // card comes second: where both do not fit, it is the one to see.
  const panel = useRef<HTMLLIElement>(null);
  const settled = got !== null || !hasPage(item);
  useEffect(() => {
    panel.current?.scrollIntoView?.({ block: "nearest" });
    panel.current?.previousElementSibling?.scrollIntoView?.({
      block: "nearest",
    });
  }, [item.video_id, settled]);

  const links = (
    <>
      <a href={videoURL(item)} target="_blank" rel="noopener noreferrer">
        Watch on YouTube
      </a>
      {category ? <span>{category}</span> : null}
    </>
  );

  return (
    <li ref={panel} className="ibpanel">
      <section aria-label={`Summary of ${item.title}`}>
        {got?.video ? (
          <ReadingBody
            key={item.video_id}
            video={got.video}
            gaveUp={item.summary_gave_up}
            onChanged={onChanged}
            links={links}
          />
        ) : (
          <>
            {!hasPage(item) ? (
              <p className="readnote">
                {readState(item) === "off"
                  ? "peeq does not summarize this channel. You can change that in the channel’s settings."
                  : "Waiting for YouTube to publish captions for this video."}
              </p>
            ) : got?.error ? (
              <div className="errline">{got.error}</div>
            ) : (
              <p className="readnote">
                <Spinner size="15px" />
                Loading
              </p>
            )}
            <div className="readlinks">{links}</div>
          </>
        )}
      </section>
    </li>
  );
}
