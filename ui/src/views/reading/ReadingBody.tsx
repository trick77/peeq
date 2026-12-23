import { useState, type ReactNode } from "react";
import { Icon } from "../../icons";
import { Button, Spinner } from "../../ui";
import { TranscriptCard } from "../../components/TranscriptCard";
import { InDepthBody } from "../player/InDepthBody";
import { retryCaptions } from "../../api/pending";
import { subtitlesUrl } from "../../api/search";
import { formatDuration } from "../../format";
import { transcriptFilenameBase } from "../../vtt";
import type { Video } from "../../api/types";

// ReadingBody is what peeq read of a video it has not downloaded: the summary,
// the highlights, the longer text and the transcript, or why there is none.
// Shared by the Inbox's summary panel and the page of its own such a video has.
//
// Nothing here seeks: there is no media yet, so stamps are text.
//
// Callers key it on the video, so an opened text or a pressed Try again never
// carries over to the next one.
export function ReadingBody({
  video,
  gaveUp = false,
  onChanged,
  links,
}: {
  video: Video;
  /** Every summary attempt is spent. The status alone cannot say it. */
  gaveUp?: boolean;
  /** Try again put the video back in line, so lists showing it are stale. */
  onChanged?: () => void;
  /**
   * Set by the Inbox: these share one quiet line with the in-depth text and the
   * transcript, which then opens beneath it instead of in a card.
   */
  links?: ReactNode;
}) {
  const [deepOpen, setDeepOpen] = useState(false);
  // The summarizer separates paragraphs with a blank line.
  const paragraphs = (video.summary ?? "")
    .split(/\n\n+/)
    .filter((p) => p.trim());
  const points = video.key_points ?? [];
  const noSummary = video.summary_status === "no_transcript";
  // null until the reader decides: captions can arrive while this is open, and
  // they are the whole content only as long as no summary is coming.
  const [transcriptChoice, setTranscriptChoice] = useState<boolean | null>(
    null,
  );
  const transcriptOpen = transcriptChoice ?? noSummary;
  const compact = links !== undefined;

  const deepButton =
    paragraphs.length > 0 && video.in_depth ? (
      <Button
        type="button"
        variant="ghost"
        small
        className="deep-open"
        aria-expanded={deepOpen}
        onClick={() => setDeepOpen((o) => !o)}
      >
        <Icon name="bookOpenText" size="15px" />
        {deepOpen ? "Hide in depth" : "Read in depth"}
      </Button>
    ) : null;

  return (
    <div className="readbody">
      {paragraphs.length > 0 ? (
        <>
          <div className="prose">
            {paragraphs.map((p, i) => (
              <p key={i}>{p}</p>
            ))}
          </div>
          {points.length > 0 ? (
            <ul className="readpoints" aria-label="Highlights">
              {points.map((k, i) => (
                <li key={i}>
                  <span className="ts">{formatDuration(k.ts)}</span>
                  <span>{k.text}</span>
                </li>
              ))}
            </ul>
          ) : null}
          {video.in_depth ? (
            <>
              {compact ? null : deepButton}
              {deepOpen ? (
                <div className="prose">
                  <InDepthBody text={video.in_depth} />
                </div>
              ) : null}
            </>
          ) : null}
        </>
      ) : (
        <NoSummary video={video} gaveUp={gaveUp} onChanged={onChanged} />
      )}

      {compact ? (
        <div className="readlinks">
          {deepButton}
          {video.has_subtitles ? (
            <Button
              type="button"
              variant="ghost"
              small
              aria-expanded={transcriptOpen}
              onClick={() => setTranscriptChoice(!transcriptOpen)}
            >
              <Icon name="captions" size="15px" />
              {transcriptOpen ? "Hide transcript" : "Transcript"}
            </Button>
          ) : null}
          {links}
        </div>
      ) : null}

      {/* The captions are already on disk, so this costs no model call.
          Skimming for one term often settles what the summary left open. Open
          at once where no summary is coming: it is then the whole content. */}
      {video.has_subtitles && (!compact || transcriptOpen) ? (
        <div className="readtranscript">
          <TranscriptCard
            vttUrl={subtitlesUrl(video.id)}
            filenameBase={transcriptFilenameBase(video.title)}
            defaultOpen={noSummary}
            bare={compact}
          />
        </div>
      ) : null}
    </div>
  );
}

// NoSummary says why there is nothing to read, and offers the one retry nothing
// else will make.
function NoSummary({
  video,
  gaveUp,
  onChanged,
}: {
  video: Video;
  gaveUp: boolean;
  onChanged?: () => void;
}) {
  const [retried, setRetried] = useState(false);
  const [retrying, setRetrying] = useState(false);
  const [error, setError] = useState<string | null>(null);

  async function retry() {
    setRetrying(true);
    setError(null);
    try {
      await retryCaptions(video.id);
      setRetried(true);
      onChanged?.();
    } catch (e) {
      setError(e instanceof Error ? e.message : "Something went wrong");
    } finally {
      setRetrying(false);
    }
  }

  const waiting = (
    <p className="readnote">
      Waiting for YouTube to publish captions for this video.
    </p>
  );

  if (video.summary_status === "error") {
    return (
      <p className="readnote">
        {gaveUp
          ? "Summarizing this video failed. You can retry it under Activity."
          : "Summarizing this video failed. It will be tried again."}
      </p>
    );
  }
  if (video.summary_status === "no_transcript") {
    // Captions with no summary cover music, an empty file and one that could
    // not be read, so no cause is named.
    if (video.has_subtitles) {
      return (
        <p className="readnote">
          No speech peeq could summarize in this video. The captions it fetched
          are below.
        </p>
      );
    }
    // The prop still says no_transcript until the video is next loaded.
    if (retried) return waiting;
    // A failed fetch ends here exactly like a video YouTube never captioned,
    // so it says what happened, with the fetcher's own reason if it left one.
    return (
      <div className="readnocaptions">
        <p className="readnote">
          peeq could not fetch captions for this video, so there is no summary.
          {video.caption_error ? " The last attempt failed:" : null}
        </p>
        {video.caption_error ? (
          <pre className="readreason">{video.caption_error}</pre>
        ) : null}
        <div>
          <Button
            type="button"
            variant="secondary"
            disabled={retrying}
            onClick={retry}
          >
            <Icon name="refresh" size="15px" />
            Try again
          </Button>
        </div>
        {error ? <div className="errline">{error}</div> : null}
      </div>
    );
  }
  // No transcript means no summary job, and the next attempt can be a day away:
  // no spinner, nothing is running.
  if (!video.has_subtitles) return waiting;
  return (
    <p className="readnote">
      <Spinner size="15px" />
      Summarizing this video.
    </p>
  );
}
