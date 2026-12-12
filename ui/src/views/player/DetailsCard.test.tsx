import { describe, it, expect, vi } from "vitest";
import { render, screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { DetailsCard } from "./DetailsCard";
import type { Video, VideoEmbeddings } from "../../api/types";

function stats(overrides: Partial<VideoEmbeddings> = {}): VideoEmbeddings {
  return {
    model: "text-embedding-3-small",
    dimensions: 1536,
    chunks: 68,
    tokens: 38412,
    kinds: [
      { kind: "transcript", count: 54, tokens: 34000 },
      { kind: "chapter", count: 13, tokens: 4112 },
      { kind: "summary", count: 1, tokens: 300 },
    ],
    ...overrides,
  };
}

// A fully populated video: probed, downloaded after migration 0012, watched.
// The near-empty case gets its own test — it is the one most of a real library
// hits, since nothing backfills the YouTube columns onto older rows.
function baseVideo(overrides: Partial<Video> = {}): Video {
  return {
    id: "dQw4w9WgXcQ",
    url: "https://www.youtube.com/watch?v=dQw4w9WgXcQ",
    title: "The Man Who Broke Maths",
    channel_id: "UC1",
    channel_name: "Veritasium",
    duration_seconds: 2052,
    has_thumbnail: true,
    has_media: true,
    filesize_bytes: 432013312,
    media_container: "mp4",
    video_codec: "h264",
    video_height: 1080,
    audio_codec: "aac",
    availability: "available",
    status: "downloaded",
    watched: true,
    watched_at: "2026-08-06T10:00:00Z",
    resume_position_seconds: 0,
    state_version: 1,
    favorite: false,
    downloaded_at: "2026-08-01T10:00:00Z",
    summary: "",
    chapters: [],
    key_points: [],
    summary_status: "done",
    indexed: true,
    audio_language: "en",
    has_subtitles: true,
    category: "science",
    ...overrides,
  };
}

function open(video: Video, s: VideoEmbeddings | null = null) {
  return render(
    <DetailsCard video={video} stats={s} open onToggle={() => {}} />,
  );
}

describe("DetailsCard", () => {
  describe("collapsed", () => {
    it("shows the label and a glance line, and none of the rows", () => {
      render(
        <DetailsCard
          video={baseVideo()}
          stats={stats()}
          open={false}
          onToggle={() => {}}
        />,
      );

      expect(screen.getByText("Details")).toBeInTheDocument();
      expect(screen.getByText("34:12 · 412 MB · 1080p")).toBeInTheDocument();
      // The whole point of the redesign: nothing but the line at rest.
      expect(screen.queryByText("Container")).not.toBeInTheDocument();
      expect(screen.queryByText("Video ID")).not.toBeInTheDocument();
      expect(screen.getByRole("button", { name: /Details/ })).toHaveAttribute(
        "aria-expanded",
        "false",
      );
    });

    // The control is visible and operable at rest — it never hides behind a
    // hover, and it is a real button, so it is reachable by keyboard.
    it("toggles when clicked", async () => {
      const onToggle = vi.fn();
      render(
        <DetailsCard
          video={baseVideo()}
          stats={null}
          open={false}
          onToggle={onToggle}
        />,
      );

      await userEvent.click(screen.getByRole("button", { name: /Details/ }));

      expect(onToggle).toHaveBeenCalledTimes(1);
    });
  });

  describe("expanded", () => {
    it("reports the file as ffprobe measured it", () => {
      open(baseVideo());

      expect(screen.getByText("File")).toBeInTheDocument();
      expect(screen.getByText("34:12")).toBeInTheDocument();
      expect(screen.getByText("412 MB")).toBeInTheDocument();
      expect(screen.getByText("MP4")).toBeInTheDocument();
      expect(screen.getByText("1080p H.264")).toBeInTheDocument();
      expect(screen.getByText("AAC")).toBeInTheDocument();
      expect(screen.getByText("English")).toBeInTheDocument();
    });

    it("names every chunk kind and the model that wrote them", () => {
      open(baseVideo(), stats());

      expect(screen.getByText("Search index")).toBeInTheDocument();
      expect(screen.getByText("Transcript")).toBeInTheDocument();
      expect(screen.getByText("Chapters")).toBeInTheDocument();
      expect(screen.getByText("54")).toBeInTheDocument();
      // Grouped digits, and grouped the same way in every locale: the number
      // formatter is pinned, so a de-CH runner must not see 38’412.
      expect(screen.getByText("38,412")).toBeInTheDocument();
      expect(screen.getByText("text-embedding-3-small")).toBeInTheDocument();
      expect(screen.getByText("1536 dimensions")).toBeInTheDocument();
    });

    // The case most of a real library hits: never probed, and downloaded
    // before the migration that added YouTube's own columns. Every missing row
    // goes, and a group with nothing left goes with it — no bare heading.
    it("drops empty rows, and a group left with none of them", () => {
      open(
        baseVideo({
          filesize_bytes: undefined,
          media_container: "",
          video_codec: "",
          video_height: 0,
          audio_codec: "",
          audio_language: "",
          watched: false,
          watched_at: undefined,
          downloaded_at: undefined,
          yt_categories: [],
          yt_tags: [],
        }),
        null,
      );

      // What survives: length, the Subtitles bool, and the id.
      expect(screen.getByText("34:12")).toBeInTheDocument();
      expect(screen.getByText("Subtitles")).toBeInTheDocument();
      expect(screen.getByText("dQw4w9WgXcQ")).toBeInTheDocument();
      // What does not.
      expect(screen.queryByText("Size")).not.toBeInTheDocument();
      expect(screen.queryByText("Container")).not.toBeInTheDocument();
      expect(screen.queryByText("Average bitrate")).not.toBeInTheDocument();
      expect(screen.queryByText("Added")).not.toBeInTheDocument();
      expect(screen.queryByText("Watched")).not.toBeInTheDocument();
      expect(screen.queryByText("YouTube category")).not.toBeInTheDocument();
      // Source still has the id, so it stays; the index group is the one that
      // has nothing at all.
      expect(screen.getByText("Source")).toBeInTheDocument();
      expect(screen.queryByText("Search index")).not.toBeInTheDocument();
    });
  });

  describe("analysis spend", () => {
    it("reports what the analysis spent, with the cached share called out", () => {
      open(
        baseVideo({
          chat_prompt_tokens: 96142,
          chat_cached_tokens: 11008,
          chat_completion_tokens: 7431,
        }),
      );

      expect(screen.getByText("Analysis")).toBeInTheDocument();
      expect(screen.getByText("96,142")).toBeInTheDocument();
      expect(screen.getByText("7,431")).toBeInTheDocument();
      // A SUBSET of the tokens above, so it reads as a share rather than as an
      // addition.
      expect(screen.getByText("11,008 cached")).toBeInTheDocument();
    });

    // Every video analysed before the backend started recording this. It must
    // show nothing at all — a group of zeros would claim nothing was spent.
    it("drops the whole group on a video with no accounting", () => {
      open(baseVideo());

      expect(screen.queryByText("Analysis")).not.toBeInTheDocument();
      expect(screen.queryByText("Tokens in")).not.toBeInTheDocument();
    });
  });
});
