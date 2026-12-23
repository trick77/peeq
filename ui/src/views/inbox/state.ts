import type { PendingItem } from "../../api/types";

// ReadState is what an inbox video has to offer a reader.
//
//   summary      written
//   reading      a transcript is on hand, so a summary job exists
//   waiting      no captions yet, so no job either: YouTube's ASR pass is
//                chased for roughly 31 hours (captionfetch.Backoff)
//   nocaptions   the fetcher spent that ladder and gave up. A failed fetch
//                ends here exactly like a video YouTube never captioned, and
//                nothing retries it, so it needs saying and a Try again
//   nospeech     captions came in and hold nothing to summarize
//   retrying     the last attempt failed, another is coming
//   failed       every attempt is spent
//   off          the channel is not read at all
export type ReadState =
  | "summary"
  | "reading"
  | "waiting"
  | "nocaptions"
  | "nospeech"
  | "retrying"
  | "failed"
  | "off";

export function readState(item: PendingItem): ReadState {
  switch (item.summary_status) {
    case "done":
      return "summary";
    case "pending":
    case "running":
      return item.has_subtitles ? "reading" : "waiting";
    case "no_transcript":
      if (item.has_subtitles) return "nospeech";
      // Opted out, the fetcher skips the video and the server refuses the
      // retry: a Try again there could only fail.
      return item.auto_summary ? "nocaptions" : "off";
    case "error":
      return item.summary_gave_up ? "failed" : "retrying";
    default:
      return item.auto_summary ? "waiting" : "off";
  }
}

// hasPage is whether there is anything to open for the item. Until the caption
// fetcher reaches it peeq holds no videos row, and asking for its page is a
// 404. An opted-out one can have a row with nothing on it but a Try again the
// server refuses.
export function hasPage(item: PendingItem): boolean {
  return item.summary_status !== "" && readState(item) !== "off";
}

// rowNote is the state as a row mentions it. A finished summary is the normal
// case and gets no mention; neither does one that will never come.
export function rowNote(item: PendingItem): string {
  switch (readState(item)) {
    case "reading":
      return "Summarizing";
    case "waiting":
      return "Waiting for captions";
    case "nocaptions":
      return "No captions";
    case "failed":
      return "Summary failed";
    default:
      return "";
  }
}
