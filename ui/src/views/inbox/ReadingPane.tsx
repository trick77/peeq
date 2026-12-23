import { useEffect, useState, type MouseEvent } from "react";
import { ChannelLink } from "../../components/ChannelLink";
import { Icon } from "../../icons";
import { Button, Spinner } from "../../ui";
import { getVideo } from "../../api/videos";
import { categoryMeta } from "../../categories";
import { formatAgo, formatDuration } from "../../format";
import type { PendingItem, Video } from "../../api/types";
import type { SummaryStatus } from "../../api/enums";
import { ReadingBody } from "../reading/ReadingBody";
import { hasPage, readState } from "./state";
import { videoURL } from "./order";

export type SummaryEvent = { videoId: string; status: SummaryStatus };

// useReading loads what peeq wrote about the item. It asks again when the
// item's own state moves on, which is how a summary that finishes while its
// video is selected appears.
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
  // Never the previous item's text under this one's title.
  return got?.id === id ? got : null;
}

function categoryLabel(item: PendingItem): string {
  const cat = categoryMeta(item.category);
  if (!cat) return "";
  const subs = (item.subcategories ?? []).map((s) => s.label);
  return subs.length > 0 ? `${cat.label}: ${subs.join(", ")}` : cat.label;
}

// ReadingPane is the selected upload, set for reading, with the decision under
// it. The bar stays put while the text scrolls and while items change, so a
// backlog is worked through without moving the pointer.
export function ReadingPane({
  item,
  busy,
  onDecide,
  onOpenChannel,
  onChanged,
  summaryEvent,
}: {
  item: PendingItem;
  busy: boolean;
  onDecide: (item: PendingItem, kind: "download" | "ignore") => void;
  onOpenChannel?: (id: string) => void;
  /** Something about the item changed on the server. */
  onChanged: () => void;
  summaryEvent?: SummaryEvent | null;
}) {
  const got = useReading(item, summaryEvent);
  const category = categoryLabel(item);
  const decide = (kind: "download" | "ignore") => (e: MouseEvent) => {
    // The bar does not move, so a double-click's second press would decide the
    // next video unseen.
    if (e.detail < 2) onDecide(item, kind);
  };

  return (
    <section className="ibread" aria-label="Selected video">
      <div className="ibscroll" key={item.video_id}>
        <h1>{item.title}</h1>
        <div className="ibsub">
          <ChannelLink
            channelId={item.channel_id}
            name={item.channel_name}
            onOpenChannel={onOpenChannel}
          />
          {item.duration_seconds > 0 ? (
            <span>{formatDuration(item.duration_seconds)}</span>
          ) : null}
          {/* Only a real publish date belongs here, never discovered_at. */}
          {item.published_at ? (
            <span>{formatAgo(item.published_at)}</span>
          ) : null}
          {category ? <span>{category}</span> : null}
          <a href={videoURL(item)} target="_blank" rel="noopener noreferrer">
            Watch on YouTube
          </a>
        </div>
        {!hasPage(item) ? (
          <p className="readnote">
            {readState(item) === "off"
              ? "peeq does not summarize this channel. You can change that in the channel’s settings."
              : "Waiting for YouTube to publish captions for this video."}
          </p>
        ) : got?.video ? (
          <ReadingBody
            video={got.video}
            gaveUp={item.summary_gave_up}
            onChanged={onChanged}
          />
        ) : got?.error ? (
          <div className="errline">{got.error}</div>
        ) : (
          <p className="readnote">
            <Spinner size="15px" />
            Loading
          </p>
        )}
      </div>
      <div className="ibdecide">
        <Button type="button" disabled={busy} onClick={decide("download")}>
          <Icon name="download" size="16px" />
          Download <kbd aria-hidden="true">D</kbd>
        </Button>
        <Button
          type="button"
          variant="secondary"
          disabled={busy}
          onClick={decide("ignore")}
        >
          Ignore <kbd aria-hidden="true">I</kbd>
        </Button>
      </div>
    </section>
  );
}
