import { memo } from "react";
import type { MouseEvent } from "react";
import { Icon } from "../icons";
import { isSelectingText } from "../selection";
import { Button } from "../ui";
import { ThumbFill } from "./ThumbFill";
import { ChannelLink } from "./ChannelLink";
import type { LibraryVideo } from "../api/types";
import {
  daysSince,
  formatAgo,
  formatDuration,
  shortWatchLink,
  videoLabel,
  watchURL,
} from "../format";

// VideoCard — one grid tile. Pure presentational: all data comes in as props,
// all mutation goes out via callbacks, so the list owns the API calls and can
// update optimistically.
//
// The poster stays clean: it carries the runtime, the resume bar and, once the
// file is gone, the word for that. Everything a card can do sits beneath it.
//
// Memoised: a grid holds hundreds of these, and without it every one re-ran on
// any render of the view (a queue poll, a keystroke in the search box). The
// callbacks it is handed must therefore keep their identity — see
// useVideoToggles.
export const VideoCard = memo(function VideoCard({
  video,
  retentionDays,
  dimWatched = false,
  onOpen,
  onToggleFavorite,
  onToggleWatched,
  onRedownload,
  onOpenChannel,
}: {
  video: LibraryVideo;
  /** settings.retention_days — needed to compute "Expires in N days". */
  retentionDays: number;
  /** For lists that mix watched and unwatched videos. */
  dimWatched?: boolean;
  onOpen: (id: string) => void;
  onToggleFavorite: (id: string) => void;
  onToggleWatched: (id: string) => void;
  /** Re-queues a failed or removed video's download. */
  onRedownload?: (id: string) => void;
  onOpenChannel?: (id: string) => void;
}) {
  const duration = video.duration_seconds ?? 0;
  const resuming =
    !video.watched && video.resume_position_seconds > 0 && duration > 0;

  // A video added by URL is enqueued before its metadata is known, so its card
  // carries no title until the download worker's preflight resolves one. The
  // title slot says what is happening — the same wording Activity uses, from
  // the same helper — and the id takes the channel's place as a link to
  // YouTube. On a card whose download ended in an error no title is coming at
  // all, so the placeholder there stops implying that one is on its way.
  const label = videoLabel(
    video.title,
    video.status === "error" ? "failed" : "fetching",
  );
  // The accessible name of the open button stays the id when there is no title:
  // "Open Reading details from YouTube" names an action rather than a video,
  // and a grid of untitled cards would announce every tile identically.
  const openLabel = video.title?.trim() || video.id;
  // The heading's own name has one extra constraint the thumbnail's does not:
  // the heading SHOWS text, and an accessible name that does not contain the
  // visible text breaks speech control (WCAG 2.5.3) — "click Details
  // unavailable" would match nothing. So it leads with the words on screen and
  // appends the id, which is what still tells two untitled tiles apart.
  const titleLabel = label.placeholder
    ? `${label.text} — ${video.id}`
    : undefined;

  // The card is one big open-the-video target: the thumbnail and title
  // buttons only cover part of it. Two exceptions — a click that landed on a
  // real control belongs to that control (and the title/thumbnail buttons must
  // not open twice by bubbling here), and a click that ends a text selection is
  // a selection, not a tap.
  function handleCardClick(e: MouseEvent<HTMLElement>) {
    if ((e.target as HTMLElement).closest('button, a, [role="button"]')) return;
    if (isSelectingText()) return;
    onOpen(video.id);
  }

  return (
    <article
      className={`vcard${dimWatched && video.watched ? " seen" : ""}`}
      onClick={handleCardClick}
    >
      <div className="thumb">
        <button
          type="button"
          className="thumb-btn"
          onClick={() => onOpen(video.id)}
          aria-label={`Open ${openLabel}`}
        >
          <ThumbFill
            id={video.id}
            hasThumbnail={video.has_thumbnail}
            version={video.thumbnail_version}
          />
          <span className="thumb-br">
            {/* "Removed", not "Deleted": what goes is the file. The summary,
                transcript, chapters and poster stay, and the video keeps
                turning up in search. Same word as the setting that causes it,
                the search card and the player stage. */}
            {video.status === "tombstoned" ? (
              <span className="gone">Removed</span>
            ) : null}
            <span className="dur">
              {formatDuration(video.duration_seconds)}
            </span>
          </span>
          {resuming ? (
            <span className="resume">
              <i
                style={{
                  width: `${Math.min(100, Math.round((video.resume_position_seconds / duration) * 100))}%`,
                }}
              />
            </span>
          ) : null}
        </button>
      </div>

      <div className="vc-under">
        <div className="vc-text">
          <h3 className={label.placeholder ? "placeholder" : undefined}>
            <button
              type="button"
              className="title-btn"
              onClick={() => onOpen(video.id)}
              // Only while the title is a placeholder: every untitled card
              // would otherwise be announced by the same sentence. With a real
              // title the text IS the name.
              aria-label={titleLabel}
            >
              {label.text}
            </button>
          </h3>
          <div className="vc-meta">
            {label.placeholder && !video.channel_id && !video.channel_name ? (
              <a
                className="act-id"
                href={watchURL(video.id)}
                target="_blank"
                rel="noreferrer"
                title="Open on YouTube"
              >
                {shortWatchLink(video.id)}
              </a>
            ) : (
              <ChannelLink
                channelId={video.channel_id}
                name={video.channel_name}
                onOpenChannel={onOpenChannel}
              />
            )}
            {video.published_at ? (
              <span className="when">, {formatAgo(video.published_at)}</span>
            ) : null}
          </div>
          <Lifecycle video={video} retentionDays={retentionDays} />
        </div>
        <div className="vc-acts">
          <button
            type="button"
            className={video.favorite ? "on" : undefined}
            aria-label={
              video.favorite ? "Remove from favorites" : "Add to favorites"
            }
            title={video.favorite ? "Remove from favorites" : "Keep forever"}
            onClick={() => onToggleFavorite(video.id)}
          >
            <Icon name={video.favorite ? "starFilled" : "star"} size="18px" />
          </button>
          <button
            type="button"
            className={video.watched ? "on" : undefined}
            aria-label={video.watched ? "Mark unwatched" : "Mark watched"}
            title={video.watched ? "Mark unwatched" : "Mark watched"}
            onClick={() => onToggleWatched(video.id)}
          >
            <Icon name="check" size="18px" />
          </button>
        </div>
      </div>

      {/* The way back from a failed download or a removed file, and the only
          place in the app that offers it. A list that wires no handler (the
          channel's Archive tab) shows none. */}
      {onRedownload &&
      (video.status === "error" || video.status === "tombstoned") ? (
        <Button
          type="button"
          variant="tinted"
          small
          className="vc-again"
          onClick={() => onRedownload(video.id)}
        >
          <Icon name="refresh" size="15px" /> Re-download
        </Button>
      ) : null}
    </article>
  );
});

function Lifecycle({
  video,
  retentionDays,
}: {
  video: LibraryVideo;
  retentionDays: number;
}) {
  if (video.status === "error") {
    return <div className="vc-life err">Download failed</div>;
  }
  // Nothing is left to expire once the file is gone. The favorite check is
  // load-bearing: a watched favorite is never swept, and falling through would
  // count down to a sweep that never comes.
  if (video.status === "tombstoned" || video.favorite || !video.watched) {
    return null;
  }
  const expiresIn = Math.max(0, retentionDays - daysSince(video.watched_at));
  return (
    <div className="vc-life">
      {expiresIn === 0
        ? "Expires soon"
        : `Expires in ${expiresIn} day${expiresIn === 1 ? "" : "s"}`}
    </div>
  );
}
