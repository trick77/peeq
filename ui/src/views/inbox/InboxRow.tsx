import { memo, useEffect, useRef, type MouseEvent } from "react";
import { ThumbFill } from "../../components/ThumbFill";
import { Icon } from "../../icons";
import { Button } from "../../ui";
import { pendingThumbnailUrl } from "../../api/videos";
import { formatDuration } from "../../format";
import type { PendingItem } from "../../api/types";
import { hasPage, rowNote } from "./state";
import { videoURL } from "./order";

// InboxRow is one new upload in the list. Beside the reading pane it only
// selects; without one (a phone, a narrow window) it carries the decision
// itself and opens the reading page.
export const InboxRow = memo(function InboxRow({
  item,
  split,
  current,
  busy,
  onSelect,
  onDecide,
}: {
  item: PendingItem;
  split: boolean;
  current: boolean;
  busy: boolean;
  onSelect: (item: PendingItem) => void;
  onDecide: (item: PendingItem, kind: "download" | "ignore") => void;
}) {
  // Moving through the list by key has to keep the selected row on screen.
  const row = useRef<HTMLLIElement>(null);
  useEffect(() => {
    if (split && current) row.current?.scrollIntoView?.({ block: "nearest" });
  }, [split, current]);

  const note = rowNote(item);
  const body = (
    <>
      <span className="thumb">
        <ThumbFill
          id={item.video_id}
          // Always ask the proxy: the backend falls back to a poster YouTube
          // generates for every video, and a true 404 degrades to the gradient.
          hasThumbnail={true}
          src={pendingThumbnailUrl(item.video_id, item.thumbnail_version)}
        />
      </span>
      <span className="ibtext">
        <span className="ibtitle">{item.title}</span>
        <span className="ibmeta">
          {item.channel_name || item.channel_id}
          {item.duration_seconds > 0
            ? `, ${formatDuration(item.duration_seconds)}`
            : ""}
        </span>
        {note ? <span className="ibnote">{note}</span> : null}
      </span>
    </>
  );

  // A double-click would decide twice: the first press takes this row away and
  // the second lands on the one that slides into its place.
  const decide = (kind: "download" | "ignore") => (e: MouseEvent) => {
    if (e.detail < 2) onDecide(item, kind);
  };

  return (
    <li ref={row} className={`ibrow${current && split ? " on" : ""}`}>
      {split || hasPage(item) ? (
        <button
          type="button"
          className="ibpick"
          aria-current={split && current ? "true" : undefined}
          onClick={() => onSelect(item)}
        >
          {body}
        </button>
      ) : (
        // Nothing has been read yet, so there is no page to open: the row
        // leads to the video itself.
        <a
          className="ibpick"
          href={videoURL(item)}
          target="_blank"
          rel="noopener noreferrer"
          title="Open on YouTube"
        >
          {body}
        </a>
      )}
      {split ? null : (
        <div className="ibacts">
          <Button
            type="button"
            variant="secondary"
            disabled={busy}
            onClick={decide("download")}
          >
            <Icon name="download" size="16px" />
            Download
          </Button>
          <Button
            type="button"
            variant="ghost"
            disabled={busy}
            onClick={decide("ignore")}
          >
            Ignore
          </Button>
        </div>
      )}
    </li>
  );
});
