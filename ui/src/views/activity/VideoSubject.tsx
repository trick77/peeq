import { shortWatchLink, watchURL, type VideoLabel } from "../../format";
import { DOT } from "../../sep";

// VideoSubject is a video's name as Activity prints it: a button into the
// player, or plain text while there is only a placeholder, because the player
// has nothing to open yet.
export function VideoSubject({
  id,
  label,
  onOpenVideo,
}: {
  id: string;
  label: VideoLabel;
  onOpenVideo?: (id: string) => void;
}) {
  return (
    <div
      className={`act-subject${label.placeholder ? " placeholder" : ""}${label.pending ? " pending" : ""}`}
    >
      {onOpenVideo && id && !label.placeholder ? (
        <button
          type="button"
          className="act-link"
          onClick={() => onOpenVideo(id)}
        >
          {label.text}
        </button>
      ) : (
        label.text
      )}
    </div>
  );
}

// VideoIdLink stands in for a video that has no title yet: the one way to check
// that the link that was pasted is the video that was queued.
export function VideoIdLink({ id }: { id: string }) {
  return (
    <>
      {DOT}
      <a
        className="act-id"
        href={watchURL(id)}
        target="_blank"
        rel="noreferrer"
        title="Open on YouTube"
      >
        {shortWatchLink(id)}
      </a>
    </>
  );
}
