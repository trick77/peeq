import { memo, type MouseEvent } from "react";
import { ChannelLink } from "../../components/ChannelLink";
import { ThumbFill } from "../../components/ThumbFill";
import { Icon } from "../../icons";
import { Button } from "../../ui";
import { pendingThumbnailUrl } from "../../api/videos";
import { formatAgo, formatDuration } from "../../format";
import type { PendingItem } from "../../api/types";
import { hasPage, rowNote } from "./state";
import { videoURL } from "./order";

// InboxRow is one new upload with its decision: a card in the grid, whose
// poster and title open the summary under its row, or on a phone a row, which
// opens the reading page instead.
export const InboxRow = memo(function InboxRow({
  item,
  cards,
  open,
  busy,
  onSelect,
  onPeek,
  onPoint,
  onDecide,
  onOpenChannel,
}: {
  item: PendingItem;
  cards: boolean;
  /** Its summary is showing, and D and I decide it. */
  open: boolean;
  busy: boolean;
  onSelect: (item: PendingItem) => void;
  /** Focused, so its summary is likely wanted next. */
  onPeek: (item: PendingItem) => void;
  /** The pointer came onto it, or left (null). */
  onPoint: (item: PendingItem | null) => void;
  onDecide: (item: PendingItem, kind: "download" | "ignore") => void;
  onOpenChannel?: (id: string) => void;
}) {
  const note = rowNote(item);
  const length =
    item.duration_seconds > 0 ? formatDuration(item.duration_seconds) : "";
  const thumb = (
    <span className="thumb">
      <ThumbFill
        id={item.video_id}
        // Always ask the proxy: the backend falls back to a poster YouTube
        // generates for every video, and a true 404 degrades to the gradient.
        hasThumbnail={true}
        src={pendingThumbnailUrl(item.video_id, item.thumbnail_version)}
      />
      {cards && length ? (
        <span className="thumb-br">
          <span className="dur">{length}</span>
        </span>
      ) : null}
    </span>
  );
  const title = <span className="ibtitle">{item.title}</span>;
  const noteLine = note ? <span className="ibnote">{note}</span> : null;
  const row = (
    <>
      {thumb}
      <span className="ibtext">
        {title}
        <span className="ibmeta">
          {item.channel_name || item.channel_id}
          {length ? `, ${length}` : ""}
        </span>
        {noteLine}
      </span>
    </>
  );

  // A double-click would decide twice: the first press takes this video away
  // and the second lands on the one that slides into its place.
  const decide = (kind: "download" | "ignore") => (e: MouseEvent) => {
    if (e.detail < 2) onDecide(item, kind);
  };

  return (
    <li className={`ibrow${open ? " on" : ""}`}>
      {cards ? (
        <>
          <button
            type="button"
            className="ibpick"
            aria-expanded={open}
            onClick={() => onSelect(item)}
            onPointerEnter={() => onPoint(item)}
            onPointerLeave={() => onPoint(null)}
            onFocus={() => onPeek(item)}
          >
            {thumb}
            {title}
          </button>
          <div className="ibmeta">
            <ChannelLink
              channelId={item.channel_id}
              name={item.channel_name}
              onOpenChannel={onOpenChannel}
            />
            {/* Only a real publish date belongs here, never discovered_at. */}
            {item.published_at ? (
              <span className="when">, {formatAgo(item.published_at)}</span>
            ) : null}
          </div>
          {noteLine}
        </>
      ) : hasPage(item) ? (
        <button type="button" className="ibpick" onClick={() => onSelect(item)}>
          {row}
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
          {row}
        </a>
      )}
      <div className="ibacts">
        <Button
          type="button"
          variant={open ? "primary" : "secondary"}
          disabled={busy}
          onClick={decide("download")}
        >
          <Icon name="download" size="16px" />
          Download
          {open ? <kbd aria-hidden="true">D</kbd> : null}
        </Button>
        <Button
          type="button"
          variant="ghost"
          disabled={busy}
          onClick={decide("ignore")}
        >
          Ignore
          {open ? <kbd aria-hidden="true">I</kbd> : null}
        </Button>
      </div>
    </li>
  );
});
