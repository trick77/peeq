import { resetSettingsStoreForTests } from "../settingsStore";
import { describe, it, expect, vi, beforeEach, afterEach } from "vitest";
import {
  render,
  screen,
  waitFor,
  fireEvent,
  within,
} from "@testing-library/react";
import { Player } from "./Player";
import type { Video } from "../api/types";
import { stubWidth } from "../test/matchMedia";
import { ApiError } from "../api/http";

const mockVideo: Video = {
  id: "v1",
  url: "https://youtu.be/v1",
  title: "The Trillion Dollar Equation",
  channel_id: "chan1",
  channel_name: "Veritasium",
  duration_seconds: 1684,
  has_thumbnail: false,
  has_media: true,
  availability: "available",
  status: "downloaded",
  watched: false,
  resume_position_seconds: 42,
  state_version: 1,
  favorite: false,
  summary: "",
  chapters: [],
  key_points: [],
  summary_status: "pending",
  indexed: true,
  audio_language: "",
  has_subtitles: false,
  category: "uncategorized",
};

vi.mock("../api/videos", () => ({
  getVideo: vi.fn(),
  setFavorite: vi.fn().mockResolvedValue(true),
  setWatched: vi.fn().mockResolvedValue(true),
  setCategory: vi.fn().mockResolvedValue("ai"),
  setResume: vi
    .fn()
    .mockResolvedValue({ position: 42, state_version: 1, watched: false }),
  deleteVideo: vi.fn().mockResolvedValue(undefined),
  redownload: vi.fn().mockResolvedValue(undefined),
  streamUrl: (id: string) => `/api/videos/${id}/stream`,
  thumbnailUrl: (id: string) => `/api/videos/${id}/thumbnail`,
  // Needed by UnfetchedVideo, which Player renders for a 'new' video.
  pendingThumbnailUrl: (id: string) => `/api/pending/${id}/thumbnail`,
  createPlaybackGrant: vi.fn(),
  // Resolved by default so the Search index card's side load is harmless in
  // every test that is not about it — an unresolved mock would leave the
  // effect's promise dangling in all of them.
  getVideoEmbeddings: vi.fn().mockResolvedValue({
    model: "text-embedding-3-small",
    dimensions: 1536,
    chunks: 12,
    tokens: 4200,
    kinds: [{ kind: "transcript", count: 12, tokens: 4200 }],
  }),
}));

vi.mock("../api/playback", () => ({
  setPlaybackState: vi.fn().mockResolvedValue({ video_id: "v1" }),
}));

vi.mock("../api/search", () => ({
  subtitlesUrl: (id: string) => `/api/videos/${id}/subtitles`,
  reprocess: vi.fn().mockResolvedValue(undefined),
  fetchCaptions: vi.fn().mockResolvedValue(undefined),
}));

// The Player no longer subscribes to the SSE feed at all: App owns the one
// stream and hands summary events down as a prop. The module is still mocked
// so that importing it cannot reach the network from a test.
vi.mock("../api/downloads", () => ({
  streamDownloads: vi.fn(),
}));

// Player reads the global subtitles preference on mount, so this mock is
// needed by EVERY test in this file, not just the subtitles ones — an
// unmocked getSettings would reject on mount everywhere.
vi.mock("../api/settings", () => ({
  getSettings: vi.fn(),
  updateSettings: vi.fn(),
}));

// The Player side-loads share status on mount; without this mock getShareStatus
// would hit an unmocked fetch. It resolves "not shared" so the Share button and
// chip render in their default state.
vi.mock("../api/share", () => ({
  getShareStatus: vi.fn().mockResolvedValue({ shared: false }),
}));

import {
  getVideo,
  setResume,
  setWatched,
  setFavorite,
  redownload,
  deleteVideo,
  setCategory,
  createPlaybackGrant,
  getVideoEmbeddings,
} from "../api/videos";
import { fetchCaptions, reprocess } from "../api/search";
import { setPlaybackState } from "../api/playback";
import { getSettings, updateSettings } from "../api/settings";
import type { Settings } from "../api/types";
import { resetVideoHostForTests, videoHostNode } from "../videoHost";

function makeVideo(overrides: Partial<Video> = {}): Video {
  return { ...mockVideo, ...overrides };
}

// Player reads subtitles_default and direct_stream_enabled off Settings, but
// the mock returns a whole (cast) object so the shape stays honest. Direct
// playback defaults to off, matching the server default.
function makeSettings(
  subtitlesDefault: boolean,
  directStream = false,
): Settings {
  return {
    subtitles_default: subtitlesDefault,
    direct_stream_enabled: directStream,
  } as Settings;
}

// openMenu opens the Player's ⋮ actions menu so its items (Reprocess,
// Re-download, Download file, Watch on YouTube, Delete…) become queryable —
// they are not in the DOM until the menu is open.
async function openMenu() {
  fireEvent.click(
    await screen.findByRole("button", { name: /video actions/i }),
  );
}

// The settings store is module state: reset it for every describe in this
// file, not just the first.
beforeEach(() => {
  resetSettingsStoreForTests();
});

describe("Player", () => {
  beforeEach(() => {
    Object.defineProperty(navigator, "clipboard", {
      value: { writeText: vi.fn().mockResolvedValue(undefined) },
      configurable: true,
    });
    vi.mocked(getVideo).mockReset();
    // mockReset, not mockClear, for the same reason setWatched uses it below:
    // the stale-version tests queue a mockRejectedValueOnce, and one that its
    // own test never consumed would otherwise detonate in the next test that
    // pings. The default resolution is restored right after.
    vi.mocked(setResume).mockReset();
    vi.mocked(setResume).mockResolvedValue({
      position: 42,
      state_version: 1,
      watched: false,
    });
    vi.mocked(reprocess).mockClear();
    vi.mocked(fetchCaptions).mockClear();
    vi.mocked(setPlaybackState).mockClear();
    vi.mocked(redownload).mockClear();
    vi.mocked(deleteVideo).mockClear();
    // mockReset, not mockClear: these carry per-test queued outcomes
    // (mockRejectedValueOnce). A queued rejection that its own test never
    // consumed would otherwise detonate in the next test that toggles, and
    // cumulative call counts make `toHaveBeenCalled()` gates pass on a
    // previous test's click.
    vi.mocked(setWatched).mockReset();
    vi.mocked(setWatched).mockResolvedValue({
      watched: true,
      state_version: 2,
    });
    vi.mocked(setFavorite).mockReset();
    vi.mocked(setFavorite).mockResolvedValue(true);
    vi.mocked(setCategory).mockReset();
    vi.mocked(setCategory).mockResolvedValue("ai");
    vi.mocked(getVideo).mockResolvedValue(mockVideo);
    resetSettingsStoreForTests();
    vi.mocked(getSettings).mockReset();
    vi.mocked(getSettings).mockResolvedValue(makeSettings(false));
    vi.mocked(updateSettings).mockReset();
    vi.mocked(updateSettings).mockResolvedValue(makeSettings(false));
    vi.unstubAllGlobals();
    sessionStorage.clear();
    // Room for the outline beside the video.
    stubWidth(1440);
  });

  describe("stage poster", () => {
    it("posters the video with its thumbnail when one was downloaded", async () => {
      vi.mocked(getVideo).mockResolvedValue(makeVideo({ has_thumbnail: true }));
      render(<Player videoId="v1" onDeleted={() => {}} />);

      const el = await waitFor(() => {
        const v = document.querySelector("video");
        if (!v) throw new Error("video element not mounted yet");
        return v;
      });

      expect(el).toHaveAttribute("poster", "/api/videos/v1/thumbnail");
      // A real thumbnail means no gradient fallback — the poster covers it.
      expect(el.className).toBe("");
    });

    // A tombstoned video keeps its whole page — title, summary, chapters,
    // transcript — and loses only the file. So the stage loses the transport
    // controls (a <video> pointed at reclaimed media can only fail) while the
    // transcript the kept .vtt still backs stays on offer.
    it("replaces the stage with a note when the file is gone, keeping the transcript", async () => {
      vi.mocked(getVideo).mockResolvedValue(
        makeVideo({
          status: "tombstoned",
          has_media: false,
          has_subtitles: true,
          has_thumbnail: true,
        }),
      );
      render(<Player videoId="v1" onDeleted={() => {}} />);
      await screen.findByRole("heading", { level: 1 });

      expect(document.querySelector("video")).toBeNull();
      expect(document.querySelector(".stage-gone")).not.toBeNull();
      expect(screen.getByText(/removed to save space/i)).toBeInTheDocument();
      // No scrubber and no captions toggle: both act on a media element that
      // isn't there.
      expect(document.querySelector(".scrub-wrap")).toBeNull();
      expect(
        screen.queryByRole("button", { name: /subtitles/i }),
      ).not.toBeInTheDocument();
      // The transcript is a different thing from playback, and it survived.
      expect(
        screen.getByRole("button", { name: /transcript/i }),
      ).toBeInTheDocument();
    });
  });

  it("flushes the latest position to setResume on unmount", async () => {
    const { unmount } = render(<Player videoId="v1" onDeleted={() => {}} />);

    const videoEl = await waitFor(() => {
      const el = document.querySelector("video");
      if (!el) throw new Error("video element not mounted yet");
      return el;
    });

    // First timeupdate: lastSentRef starts at 0, so this one posts
    // immediately (a real send, not the one under test).
    Object.defineProperty(videoEl, "currentTime", {
      value: 50,
      writable: true,
    });
    fireEvent.timeUpdate(videoEl);
    await waitFor(() => expect(setResume).toHaveBeenCalledWith("v1", 50, 1));
    vi.mocked(setResume).mockClear();

    // Second timeupdate lands inside the RESUME_THROTTLE_MS window, so on
    // its own it would NOT post — this is the progress that would
    // otherwise be silently discarded by unmounting (e.g. clicking back to
    // Library, the common in-SPA exit).
    Object.defineProperty(videoEl, "currentTime", {
      value: 77,
      writable: true,
    });
    fireEvent.timeUpdate(videoEl);
    expect(setResume).not.toHaveBeenCalled();

    unmount();

    await waitFor(() => {
      expect(setResume).toHaveBeenCalledWith("v1", 77, 1);
    });
  });

  it.each([
    { label: "watched", watched: false, name: "Mark watched" },
    { label: "unwatched", watched: true, name: "Mark unwatched" },
  ])(
    "stops playback and rewinds to 0:00 when marking $label",
    async ({ watched, name }) => {
      // Both directions are a deliberate "done with this for now": playback
      // stops and the playhead rewinds to match the position the server has
      // just zeroed. Leaving it playing is what let the old position get
      // written straight back by the next timeupdate.
      vi.mocked(getVideo).mockResolvedValue(
        makeVideo({ watched, duration_seconds: 100 }),
      );
      render(<Player videoId="v1" onDeleted={() => {}} />);

      const videoEl = await waitFor(() => {
        const el = document.querySelector("video");
        if (!el) throw new Error("video element not mounted yet");
        return el;
      });
      const pause = vi.fn();
      videoEl.pause = pause;
      Object.defineProperty(videoEl, "paused", {
        value: false,
        writable: true,
      });
      Object.defineProperty(videoEl, "currentTime", {
        value: 40,
        writable: true,
      });
      fireEvent.timeUpdate(videoEl);
      await waitFor(() => expect(setResume).toHaveBeenCalledWith("v1", 40, 1));
      vi.mocked(setResume).mockClear();

      fireEvent.click(screen.getByRole("button", { name }));

      await waitFor(() =>
        expect(setWatched).toHaveBeenCalledWith("v1", !watched),
      );
      expect(pause).toHaveBeenCalled();
      expect(videoEl.currentTime).toBe(0);
    },
  );

  it("plays through a marked segment and skips only the ad", async () => {
    // The categories outside AUTO_SKIP are drawn on the scrubber but must
    // never be cut: skipping an intro or a non-music section would silently
    // remove video the viewer chose to watch.
    vi.mocked(getVideo).mockResolvedValue(
      makeVideo({
        duration_seconds: 100,
        sponsorblock_segments: [
          { category: "intro", start_time: 0, end_time: 8 },
          { category: "sponsor", start_time: 10, end_time: 25 },
        ],
      }),
    );
    render(<Player videoId="v1" onDeleted={() => {}} />);

    const videoEl = await waitFor(() => {
      const el = document.querySelector("video");
      if (!el) throw new Error("video element not mounted yet");
      return el;
    });

    // Inside the intro: the playhead stays put and nothing is announced.
    Object.defineProperty(videoEl, "currentTime", { value: 3, writable: true });
    fireEvent.timeUpdate(videoEl);
    expect(videoEl.currentTime).toBe(3);
    expect(screen.queryByText(/Skipped/)).not.toBeInTheDocument();

    // Inside the sponsor read: skipped, as before.
    videoEl.currentTime = 12;
    fireEvent.timeUpdate(videoEl);
    expect(videoEl.currentTime).toBe(25);
    expect(await screen.findByText(/Skipped ad/)).toBeInTheDocument();
  });

  it("rolls the favorite back when the write fails", async () => {
    vi.mocked(getVideo).mockResolvedValue(makeVideo({ favorite: false }));
    vi.mocked(setFavorite).mockRejectedValueOnce(new Error("network down"));
    render(<Player videoId="v1" onDeleted={() => {}} />);
    await screen.findByText("Keep forever");

    fireEvent.click(screen.getByRole("button", { name: /Keep forever/ }));

    await waitFor(() =>
      expect(screen.getByText("Keep forever")).toBeInTheDocument(),
    );
    expect(setFavorite).toHaveBeenCalledWith("v1", true);
  });

  it("restores the playhead and resumes playback when the toggle fails", async () => {
    vi.mocked(getVideo).mockResolvedValue(
      makeVideo({ watched: false, duration_seconds: 100 }),
    );
    vi.mocked(setWatched).mockRejectedValueOnce(new Error("network down"));
    render(<Player videoId="v1" onDeleted={() => {}} />);

    const videoEl = await waitFor(() => {
      const el = document.querySelector("video");
      if (!el) throw new Error("video element not mounted yet");
      return el;
    });
    videoEl.pause = vi.fn();
    const play = vi.fn();
    videoEl.play = play;
    // Playing at the moment of the click — that is what the rollback has to
    // put back, and jsdom's default (paused: true) would skip the branch.
    Object.defineProperty(videoEl, "paused", { value: false, writable: true });
    Object.defineProperty(videoEl, "currentTime", {
      value: 40,
      writable: true,
    });
    fireEvent.timeUpdate(videoEl);

    fireEvent.click(screen.getByRole("button", { name: "Mark watched" }));

    // A failed request must leave the player where it found it, not parked at
    // 0:00 with the pre-toggle state restored around it.
    await waitFor(() => {
      expect(
        screen.getByRole("button", { name: "Mark watched" }),
      ).toBeInTheDocument();
      expect(videoEl.currentTime).toBe(40);
    });
    expect(play).toHaveBeenCalled();
    // And it says so, rather than reading as a button that did nothing.
    expect(screen.getByText("Couldn't mark watched.")).toBeInTheDocument();
  });

  it("does not re-post the old position after the video is un-watched", async () => {
    // The regression this guards: un-watching clears resume_position_seconds
    // server-side, but the Player's own flush effect would then re-POST the
    // pre-toggle playhead on unmount, restoring what the server just cleared
    // — and at 95 of 100 seconds that re-crosses the 90% auto-watched
    // threshold, silently undoing the un-watch.
    vi.mocked(getVideo).mockResolvedValue(
      makeVideo({ watched: true, duration_seconds: 100 }),
    );
    const { unmount } = render(<Player videoId="v1" onDeleted={() => {}} />);

    const videoEl = await waitFor(() => {
      const el = document.querySelector("video");
      if (!el) throw new Error("video element not mounted yet");
      return el;
    });
    Object.defineProperty(videoEl, "currentTime", {
      value: 95,
      writable: true,
    });
    fireEvent.timeUpdate(videoEl);
    await waitFor(() => expect(setResume).toHaveBeenCalledWith("v1", 95, 1));
    vi.mocked(setResume).mockClear();

    fireEvent.click(screen.getByRole("button", { name: "Mark unwatched" }));
    await waitFor(() => expect(setWatched).toHaveBeenCalledWith("v1", false));

    unmount();

    await new Promise((resolve) => setTimeout(resolve, 0));
    expect(setResume).not.toHaveBeenCalled();
  });

  it("does not clobber the stored resume with 0 when unmounted before any position is observed", async () => {
    const { unmount } = render(<Player videoId="v1" onDeleted={() => {}} />);

    // Wait for the video element to mount, but never fire loadedMetadata
    // or timeupdate — this is the quick-exit window where the playhead's
    // real position (mockVideo.resume_position_seconds = 42, already
    // stored server-side) is not yet known client-side.
    await waitFor(() => {
      const el = document.querySelector("video");
      if (!el) throw new Error("video element not mounted yet");
      return el;
    });

    unmount();

    // Give any queued microtasks a chance to run, then confirm the
    // unmount flush stayed silent instead of posting a spurious 0.
    await new Promise((resolve) => setTimeout(resolve, 0));
    expect(setResume).not.toHaveBeenCalled();
  });

  it("sets video.currentTime from resume_position_seconds once metadata loads", async () => {
    render(<Player videoId="v1" onDeleted={() => {}} />);

    const videoEl = await waitFor(() => {
      const el = document.querySelector("video");
      if (!el) throw new Error("video element not mounted yet");
      return el;
    });

    fireEvent.loadedMetadata(videoEl);

    expect(videoEl.currentTime).toBeCloseTo(42, 0);
  });

  it("seeks to seekTo instead of resume_position_seconds when set (Task 18 jump-to-moment)", async () => {
    render(<Player videoId="v1" seekTo={560} onDeleted={() => {}} />);

    const videoEl = await waitFor(() => {
      const el = document.querySelector("video");
      if (!el) throw new Error("video element not mounted yet");
      return el;
    });

    fireEvent.loadedMetadata(videoEl);

    expect(videoEl.currentTime).toBeCloseTo(560, 0);
  });

  // Landing on a moment is not watching it. The server auto-marks a video
  // watched the moment a resume ping arrives past 90%, so a jump into the last
  // stretch used to file a video as seen because the reader peeked at it.
  describe("a jumped-to moment", () => {
    async function jumpTo(seekTo: number) {
      const view = render(
        <Player videoId="v1" seekTo={seekTo} onDeleted={() => {}} />,
      );
      const videoEl = await waitFor(() => {
        const el = document.querySelector("video");
        if (!el) throw new Error("video element not mounted yet");
        return el;
      });
      fireEvent.loadedMetadata(videoEl);
      return { ...view, videoEl };
    }

    function at(videoEl: HTMLVideoElement, t: number) {
      Object.defineProperty(videoEl, "currentTime", {
        value: t,
        writable: true,
      });
      fireEvent.timeUpdate(videoEl);
    }

    it("writes no position until the video has played on from it", async () => {
      const { videoEl } = await jumpTo(900);

      at(videoEl, 902);
      at(videoEl, 908);
      expect(setResume).not.toHaveBeenCalled();
    });

    it("resumes writing once the jump has been played through", async () => {
      const { videoEl } = await jumpTo(900);

      at(videoEl, 905);
      expect(setResume).not.toHaveBeenCalled();

      at(videoEl, 916);
      await waitFor(() => expect(setResume).toHaveBeenCalledWith("v1", 916, 1));
    });
  });

  // The docked video: its metadata loaded long ago, so the seek has to be
  // applied when it arrives.
  it("applies a seekTo that arrives after the video has loaded", async () => {
    const onSeekConsumed = vi.fn();
    const { rerender } = render(
      <Player
        videoId="v1"
        onSeekConsumed={onSeekConsumed}
        onDeleted={() => {}}
      />,
    );
    const videoEl = await waitFor(() => {
      const el = document.querySelector("video");
      if (!el) throw new Error("video element not mounted yet");
      return el;
    });
    fireEvent.loadedMetadata(videoEl);
    expect(onSeekConsumed).not.toHaveBeenCalled();

    rerender(
      <Player
        videoId="v1"
        seekTo={560}
        onSeekConsumed={onSeekConsumed}
        onDeleted={() => {}}
      />,
    );

    expect(videoEl.currentTime).toBeCloseTo(560, 0);
    expect(onSeekConsumed).toHaveBeenCalledTimes(1);
  });

  it("calls onSeekConsumed exactly once right after applying seekTo", async () => {
    const onSeekConsumed = vi.fn();
    render(
      <Player
        videoId="v1"
        seekTo={560}
        onSeekConsumed={onSeekConsumed}
        onDeleted={() => {}}
      />,
    );

    const videoEl = await waitFor(() => {
      const el = document.querySelector("video");
      if (!el) throw new Error("video element not mounted yet");
      return el;
    });

    fireEvent.loadedMetadata(videoEl);

    expect(videoEl.currentTime).toBeCloseTo(560, 0);
    expect(onSeekConsumed).toHaveBeenCalledTimes(1);

    // A second loadedmetadata on the same mount must not re-apply or
    // re-consume — handleLoadedMetadata's resumeAppliedRef guard already
    // makes this a no-op regardless of seekTo.
    fireEvent.loadedMetadata(videoEl);
    expect(onSeekConsumed).toHaveBeenCalledTimes(1);
  });

  it("flushes the previous video's last position when switching to another", async () => {
    const { rerender } = render(<Player videoId="v1" onDeleted={() => {}} />);
    const videoEl = await waitFor(() => {
      const el = document.querySelector("video");
      if (!el) throw new Error("video element not mounted yet");
      return el;
    });
    Object.defineProperty(videoEl, "currentTime", {
      value: 50,
      writable: true,
    });
    fireEvent.timeUpdate(videoEl);
    await waitFor(() => expect(setResume).toHaveBeenCalledWith("v1", 50, 1));
    vi.mocked(setResume).mockClear();
    // Inside the throttle window: only a flush can carry this one out.
    Object.defineProperty(videoEl, "currentTime", {
      value: 77,
      writable: true,
    });
    fireEvent.timeUpdate(videoEl);
    expect(setResume).not.toHaveBeenCalled();

    vi.mocked(getVideo).mockResolvedValue(makeVideo({ id: "v2" }));
    rerender(<Player videoId="v2" onDeleted={() => {}} />);

    await waitFor(() => expect(setResume).toHaveBeenCalledWith("v1", 77, 1));
    // …and nothing for v2, which has not played yet.
    expect(setResume).toHaveBeenCalledTimes(1);
  });

  it("keeps echoing the version the resume response returned, not the one it loaded", async () => {
    // The self-409 guard: crossing 90% auto-marks watched server-side, which
    // bumps state_version. A Player that kept echoing what getVideo gave it
    // would 409 against its own threshold crossing on the very next ping.
    vi.mocked(setResume).mockReset();
    vi.mocked(setResume).mockResolvedValue({
      position: 95,
      state_version: 9,
      watched: true,
    });
    const { unmount } = render(<Player videoId="v1" onDeleted={() => {}} />);

    const videoEl = await waitFor(() => {
      const el = document.querySelector("video");
      if (!el) throw new Error("video element not mounted yet");
      return el;
    });
    Object.defineProperty(videoEl, "currentTime", {
      value: 95,
      writable: true,
    });

    fireEvent.timeUpdate(videoEl);
    // The first ping echoes what getVideo reported.
    await waitFor(() => expect(setResume).toHaveBeenCalledWith("v1", 95, 1));

    // The throttle only lets one ping through per RESUME_THROTTLE_MS, so the
    // unmount flush is what carries the second one — and it must carry the
    // version the response handed back.
    unmount();
    await waitFor(() => expect(setResume).toHaveBeenCalledWith("v1", 95, 9));
  });

  it("flips the button to Mark unwatched when a ping crosses the auto-watch line", async () => {
    // The server auto-marks watched at 90% inside this Player's own ping, so no
    // 409 ever announces it. The button used to go on saying "Mark watched" on a
    // video the server already had down as watched, and pressing it re-sent
    // watched:true instead of un-watching.
    vi.mocked(setResume).mockReset();
    vi.mocked(setResume).mockResolvedValue({
      position: 95,
      state_version: 9,
      watched: true,
    });
    render(<Player videoId="v1" onDeleted={() => {}} />);

    const videoEl = await waitFor(() => {
      const el = document.querySelector("video");
      if (!el) throw new Error("video element not mounted yet");
      return el;
    });
    await screen.findByRole("button", { name: "Mark watched" });

    Object.defineProperty(videoEl, "currentTime", {
      value: 95,
      writable: true,
    });
    fireEvent.timeUpdate(videoEl);

    const btn = await screen.findByRole("button", { name: "Mark unwatched" });
    expect(btn).toHaveAttribute("aria-pressed", "true");
  });

  it("lets an un-watch beat a ping that was already in flight", async () => {
    // The inverse of the bug above: the auto-mark flips the button, the user
    // presses it to un-watch, and the ping that was in the air still carries
    // watched:true. Adopting it would flip the label back under their hand.
    vi.mocked(setResume).mockReset();
    let landPing: (() => void) | undefined;
    vi.mocked(setResume).mockImplementation(
      () =>
        new Promise((resolve) => {
          landPing = () =>
            resolve({ position: 95, state_version: 9, watched: true });
        }),
    );
    render(<Player videoId="v1" onDeleted={() => {}} />);

    const videoEl = await waitFor(() => {
      const el = document.querySelector("video");
      if (!el) throw new Error("video element not mounted yet");
      return el;
    });
    Object.defineProperty(videoEl, "currentTime", {
      value: 95,
      writable: true,
    });
    fireEvent.timeUpdate(videoEl);
    await waitFor(() => expect(setResume).toHaveBeenCalled());

    // Marked watched by hand while that ping is still unanswered, then undone.
    const btn = await screen.findByRole("button", { name: "Mark watched" });
    fireEvent.click(btn);
    await screen.findByRole("button", { name: "Mark unwatched" });
    fireEvent.click(screen.getByRole("button", { name: "Mark unwatched" }));
    await screen.findByRole("button", { name: "Mark watched" });

    landPing?.();
    await waitFor(() => expect(setWatched).toHaveBeenCalledTimes(2));
    expect(screen.getByRole("button", { name: "Mark watched" })).toBeTruthy();
  });

  it("pauses, rewinds and says so when a resume ping is refused as stale", async () => {
    // Issue #97 from this client's side: the video was marked watched
    // somewhere this Player never saw, so its position was refused with a 409.
    vi.mocked(getVideo).mockResolvedValue(makeVideo({ duration_seconds: 100 }));
    vi.mocked(setResume).mockReset();
    vi.mocked(setResume).mockRejectedValue(
      new ApiError(409, "video state changed on another device"),
    );
    render(<Player videoId="v1" onDeleted={() => {}} />);

    const videoEl = await waitFor(() => {
      const el = document.querySelector("video");
      if (!el) throw new Error("video element not mounted yet");
      return el;
    });
    const pause = vi.fn();
    videoEl.pause = pause;
    Object.defineProperty(videoEl, "currentTime", {
      value: 40,
      writable: true,
    });

    // The refetch that follows the 409 reports the state this Player missed.
    vi.mocked(getVideo).mockResolvedValue(
      makeVideo({
        watched: true,
        resume_position_seconds: 0,
        state_version: 5,
      }),
    );
    fireEvent.timeUpdate(videoEl);

    // Same pause-and-rewind the local toggle does — anything else keeps
    // pushing the old position at a row that was deliberately zeroed.
    await waitFor(() => expect(pause).toHaveBeenCalled());
    expect(videoEl.currentTime).toBe(0);
    expect(
      await screen.findByText("Marked watched on another device."),
    ).toBeInTheDocument();
    // And the label reflects the adopted state, not the stale local copy.
    expect(
      screen.getByRole("button", { name: "Mark unwatched" }),
    ).toBeInTheDocument();
  });

  it("records the open video as now playing, server-side", async () => {
    render(<Player videoId="v1" onDeleted={() => {}} />);

    // waitFor, not a bare expect after a findBy: React 19 defers passive
    // effects to a macrotask, so a rendered player does NOT mean the effect
    // that writes the pointer has run yet.
    await waitFor(() => expect(setPlaybackState).toHaveBeenCalledWith("v1"));
    // Once per video opened — not on every resume ping.
    expect(setPlaybackState).toHaveBeenCalledTimes(1);
  });

  it("does not record a video with no file as now playing", async () => {
    // The pointer is one row the read side joins with status='downloaded', so
    // writing a tombstoned video into it does not move the rail there — it
    // empties the rail. Opening a swept video to read its transcript must not
    // cost the pointer to whatever was actually being watched.
    vi.mocked(getVideo).mockResolvedValue(
      makeVideo({ status: "tombstoned", has_media: false }),
    );
    render(<Player videoId="v1" onDeleted={() => {}} />);
    await screen.findByRole("heading", { level: 1 });
    await new Promise((resolve) => setTimeout(resolve, 0));
    expect(setPlaybackState).not.toHaveBeenCalled();
  });

  it("flips the watched styling optimistically when toggled", async () => {
    vi.mocked(getVideo).mockResolvedValue(makeVideo({ watched: false }));
    render(<Player videoId="v1" onDeleted={() => {}} />);

    const button = await screen.findByRole("button", { name: "Mark watched" });
    expect(button).toHaveAttribute("aria-pressed", "false");

    fireEvent.click(button);

    const flipped = await screen.findByRole("button", {
      name: "Mark unwatched",
    });
    expect(flipped).toHaveAttribute("aria-pressed", "true");
  });

  it("the ⋮ menu's download item carries the download=1 filename flag", async () => {
    render(<Player videoId="v1" onDeleted={() => {}} />);
    await openMenu();
    const link = await screen.findByRole("menuitem", {
      name: /download file/i,
    });
    // download=1 is what makes the server attach a Content-Disposition with
    // the real filename — a plain `download` attribute cannot, since the UI
    // never learns the file's extension.
    expect(link).toHaveAttribute("href", "/api/videos/v1/stream?download=1");
  });

  it("opens the share popover from the ⋮ menu, surviving the click that opened it", async () => {
    render(<Player videoId="v1" onDeleted={() => {}} />);
    await openMenu();
    // A real pointer press fires mousedown before click; the popover's
    // outside-click handler must not read the ⋮ it hangs off as "outside".
    const item = await screen.findByRole("menuitem", { name: /share/i });
    fireEvent.mouseDown(item);
    fireEvent.click(item);
    expect(
      await screen.findByRole("dialog", { name: /share this video/i }),
    ).toBeInTheDocument();
  });

  describe("delete confirmation", () => {
    it("the ⋮ Delete… item opens a confirm dialog and does not delete yet", async () => {
      render(<Player videoId="v1" onDeleted={() => {}} />);
      await openMenu();
      fireEvent.click(await screen.findByRole("menuitem", { name: /delete/i }));
      // The modal is up; nothing deleted until it is confirmed.
      expect(await screen.findByText(/can’t be undone/i)).toBeInTheDocument();
      expect(deleteVideo).not.toHaveBeenCalled();
    });

    it("deletes when the confirm dialog is confirmed", async () => {
      const onDeleted = vi.fn();
      render(<Player videoId="v1" onDeleted={onDeleted} />);
      await openMenu();
      fireEvent.click(await screen.findByRole("menuitem", { name: /delete/i }));
      // The dialog's confirm button (its label is "Delete", not "Delete…").
      const confirm = await screen.findByRole("button", { name: /^delete$/i });
      fireEvent.click(confirm);
      await waitFor(() => expect(deleteVideo).toHaveBeenCalledWith("v1"));
      await waitFor(() => expect(onDeleted).toHaveBeenCalled());
    });

    it("toasts when the delete fails, closes the dialog and keeps the video", async () => {
      vi.mocked(deleteVideo).mockRejectedValueOnce(new Error("delete boom"));
      const onDeleted = vi.fn();
      render(<Player videoId="v1" onDeleted={onDeleted} />);
      await openMenu();
      fireEvent.click(await screen.findByRole("menuitem", { name: /delete/i }));
      fireEvent.click(await screen.findByRole("button", { name: /^delete$/i }));
      expect(
        await screen.findByText("Couldn't delete the video."),
      ).toBeInTheDocument();
      expect(onDeleted).not.toHaveBeenCalled();
      expect(document.querySelector("video")).not.toBeNull();
      await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());
      expect(screen.queryByText(/delete boom/i)).toBeNull();
    });
  });

  it("renders the summary paragraphs when summary_status is done", async () => {
    vi.mocked(getVideo).mockResolvedValue(
      makeVideo({
        summary_status: "done",
        summary: "Prose one.\n\nProse two.",
      }),
    );
    render(<Player videoId="v1" onDeleted={() => {}} />);
    expect(await screen.findByText("Prose one.")).toBeInTheDocument();
    expect(screen.getByText("Prose two.")).toBeInTheDocument();
  });

  // The caption-less copy splits on has_subtitles, and the event that starts a
  // run IS the moment the captions landed — so patching summary_status alone
  // would leave an open inbox page saying "waiting for captions" through the
  // entire summarization, healing only on the "done" refetch. A non-final
  // event on a page that believes there are no captions refetches instead.
  it("refetches when a run starts on a page that saw no captions", async () => {
    vi.mocked(getVideo)
      .mockResolvedValueOnce(
        makeVideo({
          id: "v1",
          status: "new",
          summary_status: "pending",
          has_subtitles: false,
        }),
      )
      .mockResolvedValueOnce(
        makeVideo({
          id: "v1",
          status: "new",
          summary_status: "running",
          has_subtitles: true,
        }),
      );
    const { rerender } = render(<Player videoId="v1" onDeleted={() => {}} />);
    expect(
      await screen.findByText(/Waiting for YouTube to publish captions/i),
    ).toBeInTheDocument();

    rerender(
      <Player
        videoId="v1"
        onDeleted={() => {}}
        summaryEvent={{ videoId: "v1", status: "running" }}
      />,
    );

    expect(
      await screen.findByText(/Summarizing this video/i),
    ).toBeInTheDocument();
    expect(
      screen.queryByText(/Waiting for YouTube to publish captions/i),
    ).toBeNull();
  });

  describe("Reprocess menu item", () => {
    it("shows on error status and calls reprocess", async () => {
      vi.mocked(getVideo).mockResolvedValue(
        makeVideo({ summary_status: "error", has_subtitles: true }),
      );
      render(<Player videoId="v1" onDeleted={() => {}} />);
      await openMenu();
      const item = await screen.findByRole("menuitem", {
        name: /Reprocess video/i,
      });
      fireEvent.click(item);
      await waitFor(() => expect(reprocess).toHaveBeenCalledWith("v1"));
    });

    it("flips the summary panel to pending on success", async () => {
      vi.mocked(getVideo).mockResolvedValue(
        makeVideo({
          summary_status: "done",
          summary: "Prose one.",
          has_subtitles: true,
        }),
      );
      render(<Player videoId="v1" onDeleted={() => {}} />);
      expect(await screen.findByText("Prose one.")).toBeInTheDocument();
      await openMenu();
      fireEvent.click(
        await screen.findByRole("menuitem", { name: /Reprocess video/i }),
      );
      await waitFor(() => expect(reprocess).toHaveBeenCalledWith("v1"));
      // Optimistic local update: the panel reflects the pending state the
      // endpoint just wrote, without waiting for the summary SSE.
      expect(await screen.findByText(/Summarizing/i)).toBeInTheDocument();
      expect(screen.queryByText("Prose one.")).toBeNull();
    });

    it("toasts when the reprocess request fails, and keeps the video playing", async () => {
      vi.mocked(getVideo).mockResolvedValue(
        makeVideo({ summary_status: "error", has_subtitles: true }),
      );
      vi.mocked(reprocess).mockRejectedValueOnce(new Error("reprocess boom"));
      render(<Player videoId="v1" onDeleted={() => {}} />);
      await openMenu();
      fireEvent.click(
        await screen.findByRole("menuitem", { name: /Reprocess video/i }),
      );
      expect(
        await screen.findByText("Couldn't reprocess the video."),
      ).toBeInTheDocument();
      // The failure is a notice over the stage, not a page replacement: the
      // <video> is still there and the menu can be opened again.
      expect(document.querySelector("video")).not.toBeNull();
      expect(screen.queryByText(/reprocess boom/i)).toBeNull();
    });
  });

  it("fetches captions from the ⋮ menu for a library video without a transcript", async () => {
    vi.mocked(getVideo).mockResolvedValue(
      makeVideo({
        summary_status: "no_transcript",
        has_subtitles: false,
        downloaded_at: "2026-11-01 10:00:00",
      }),
    );
    render(<Player videoId="v1" onDeleted={() => {}} />);
    await openMenu();
    fireEvent.click(
      await screen.findByRole("menuitem", { name: /Fetch captions/i }),
    );
    await waitFor(() => expect(fetchCaptions).toHaveBeenCalledWith("v1"));
    expect(await screen.findByText("Fetching captions")).toBeInTheDocument();
  });

  it("clicking a chapter seeks the video to its timestamp", async () => {
    vi.mocked(getVideo).mockResolvedValue(
      makeVideo({ chapters: [{ ts: 108, title: "Frame", source: "yt-dlp" }] }),
    );
    render(<Player videoId="v1" onDeleted={() => {}} />);
    const chapterBtn = await screen.findByRole("button", { name: /Frame/ });
    const vid = document.querySelector("video") as HTMLVideoElement;
    const seekSpy = vi.spyOn(vid, "currentTime", "set");
    fireEvent.click(chapterBtn);
    expect(seekSpy).toHaveBeenCalledWith(108);
  });

  describe("outline", () => {
    const structured = (over: Partial<Video> = {}) =>
      makeVideo({
        summary_status: "done",
        summary: "Prose.",
        chapters: [
          { ts: 0, title: "Crossing", source: "llm" },
          { ts: 100, title: "Low water", source: "llm" },
        ],
        key_points: [{ ts: 120, text: "It stops the ferry." }],
        ...over,
      });

    const playTo = (seconds: number) => {
      const vid = document.querySelector("video") as HTMLVideoElement;
      vid.currentTime = seconds;
      fireEvent.timeUpdate(vid);
    };
    const marked = () =>
      [...document.querySelectorAll(".outrow[aria-current]")].map(
        (el) => el.lastElementChild!.textContent,
      );

    it("marks the row reached last, chapter or highlight", async () => {
      vi.mocked(getVideo).mockResolvedValue(
        structured({ resume_position_seconds: 0 }),
      );
      render(<Player videoId="v1" onDeleted={() => {}} />);
      await screen.findByRole("button", { name: /Low water/ });
      expect(marked()).toEqual(["Crossing"]);
      playTo(110);
      expect(marked()).toEqual(["Low water"]);
      playTo(130);
      expect(marked()).toEqual(["It stops the ferry."]);
    });

    it("marks the highlight clicked, also at its chapter's own time", async () => {
      vi.mocked(getVideo).mockResolvedValue(
        structured({
          key_points: [
            { ts: 100, text: "The tide turns." },
            { ts: 120, text: "It stops the ferry." },
          ],
        }),
      );
      render(<Player videoId="v1" onDeleted={() => {}} />);
      fireEvent.click(await screen.findByRole("button", { name: /It stops/ }));
      expect(marked()).toEqual(["It stops the ferry."]);
      fireEvent.click(screen.getByRole("button", { name: /The tide/ }));
      expect(marked()).toEqual(["The tide turns."]);
      fireEvent.click(screen.getByRole("button", { name: /Low water/ }));
      expect(marked()).toEqual(["Low water"]);
    });

    it("forgets the clicked row with the video", async () => {
      vi.mocked(getVideo).mockImplementation(async (id) =>
        structured({
          id,
          resume_position_seconds: 0,
          key_points: [{ ts: 100, text: `The tide turns in ${id}.` }],
        }),
      );
      const { rerender } = render(<Player videoId="v1" onDeleted={() => {}} />);
      fireEvent.click(await screen.findByRole("button", { name: /in v1/ }));
      expect(marked()).toEqual(["The tide turns in v1."]);
      rerender(<Player videoId="v2" onDeleted={() => {}} />);
      await screen.findByRole("button", { name: /in v2/ });
      playTo(100);
      expect(marked()).toEqual(["Low water"]);
    });

    it("walks through the highlights of a video without chapters", async () => {
      vi.mocked(getVideo).mockResolvedValue(
        structured({
          resume_position_seconds: 0,
          chapters: [],
          key_points: [
            { ts: 20, text: "It leaves." },
            { ts: 120, text: "It stops the ferry." },
          ],
        }),
      );
      render(<Player videoId="v1" onDeleted={() => {}} />);
      await screen.findByRole("button", { name: /It leaves/ });
      expect(marked()).toEqual([]);
      playTo(20);
      expect(marked()).toEqual(["It leaves."]);
      playTo(130);
      expect(marked()).toEqual(["It stops the ferry."]);
    });

    it("is a tab where there is no room beside the video", async () => {
      stubWidth(1000);
      vi.mocked(getVideo).mockResolvedValue(structured());
      render(<Player videoId="v1" onDeleted={() => {}} />);
      const tab = await screen.findByRole("button", { name: "Outline" });
      expect(screen.queryByText("It stops the ferry.")).toBeNull();
      fireEvent.click(tab);
      expect(
        screen.getByRole("button", { name: /It stops the ferry/ }),
      ).toBeInTheDocument();
    });

    // A button with no video to move could only do nothing.
    it("is plain text once the file is gone", async () => {
      vi.mocked(getVideo).mockResolvedValue(
        structured({ status: "tombstoned", has_media: false }),
      );
      render(<Player videoId="v1" onDeleted={() => {}} />);
      expect(await screen.findByText("Low water")).toBeInTheDocument();
      expect(screen.queryByRole("button", { name: /Low water/ })).toBeNull();
      expect(marked()).toEqual([]);
    });
  });

  it("starts the next video on its summary", async () => {
    vi.mocked(getVideo).mockImplementation(async (id) => makeVideo({ id }));
    const { rerender } = render(<Player videoId="v1" onDeleted={() => {}} />);
    fireEvent.click(await screen.findByRole("button", { name: "Details" }));
    expect(screen.getByText("Video ID")).toBeInTheDocument();
    rerender(<Player videoId="v2" onDeleted={() => {}} />);
    expect(await screen.findByText("Summarizing")).toBeInTheDocument();
    expect(screen.queryByText("Video ID")).toBeNull();
  });

  it("toggles the CC track mode between hidden and showing", async () => {
    // jsdom never populates HTMLMediaElement.textTracks from a <track> child,
    // so the mode flip is exercised against a stubbed TextTrackList.
    //
    // The stub is installed on the prototype BEFORE render (not on the instance
    // after it), and we wait for the "captions off on load" effect to have run
    // before clicking. Otherwise that passive effect can still be pending when
    // the click fires — React 19 defers passive effects to a macrotask — and
    // would revert the track to "hidden" after the handler set "showing",
    // failing intermittently under CI's slower workers (issue #53). The
    // "disabled" sentinel starts as a value only that effect clears, so the
    // wait proves the effect actually ran.
    vi.mocked(getVideo).mockResolvedValue(makeVideo({ has_subtitles: true }));
    const fakeTrack = { mode: "disabled" } as unknown as TextTrack;
    const ttSpy = vi
      .spyOn(HTMLMediaElement.prototype, "textTracks", "get")
      .mockReturnValue([fakeTrack] as unknown as TextTrackList);
    try {
      render(<Player videoId="v1" onDeleted={() => {}} />);
      const ccBtn = await screen.findByRole("button", {
        name: /^Subtitles (on|off)$/,
      });
      await waitFor(() => expect(fakeTrack.mode).toBe("hidden"));

      fireEvent.click(ccBtn);
      expect(fakeTrack.mode).toBe("showing");
      fireEvent.click(ccBtn);
      expect(fakeTrack.mode).toBe("hidden");
    } finally {
      ttSpy.mockRestore();
    }
  });

  // iPadOS 27 (public beta 1) Safari refuses to load the media at all when a
  // <track> child is present during resource selection — the player just sits
  // on the poster. See tubearchivist/tubearchivist#1196.
  it("mounts the subtitle track only after loadedmetadata", async () => {
    vi.mocked(getVideo).mockResolvedValue(makeVideo({ has_subtitles: true }));
    render(<Player videoId="v1" onDeleted={() => {}} />);
    await screen.findByRole("button", { name: /^Subtitles (on|off)$/ });
    expect(document.querySelector("video track")).toBeNull();

    fireEvent.loadedMetadata(
      document.querySelector("video") as HTMLVideoElement,
    );
    await waitFor(() =>
      expect(document.querySelector("video track")).not.toBeNull(),
    );
  });

  it("writes the flipped value back as the global default when toggled", async () => {
    vi.mocked(getVideo).mockResolvedValue(makeVideo({ has_subtitles: true }));
    const fakeTrack = { mode: "disabled" } as unknown as TextTrack;
    const ttSpy = vi
      .spyOn(HTMLMediaElement.prototype, "textTracks", "get")
      .mockReturnValue([fakeTrack] as unknown as TextTrackList);
    try {
      render(<Player videoId="v1" onDeleted={() => {}} />);
      const ccBtn = await screen.findByRole("button", {
        name: /^Subtitles (on|off)$/,
      });
      await waitFor(() => expect(fakeTrack.mode).toBe("hidden"));

      fireEvent.click(ccBtn);
      expect(updateSettings).toHaveBeenCalledWith({ subtitles_default: true });

      // The toggle updates the preference the apply-effect depends on, so
      // this is also the regression guard for that effect snapping the
      // track back to the default mid-video.
      await waitFor(() => expect(fakeTrack.mode).toBe("showing"));

      fireEvent.click(ccBtn);
      expect(updateSettings).toHaveBeenCalledWith({ subtitles_default: false });
    } finally {
      ttSpy.mockRestore();
    }
  });

  it("fetches and shows the transcript, seeking on cue click, once expanded", async () => {
    vi.mocked(getVideo).mockResolvedValue(makeVideo({ has_subtitles: true }));
    const vtt =
      "WEBVTT\n\n00:00:05.000 --> 00:00:08.000\nHello there\n\n00:00:10.000 --> 00:00:12.000\nBattery life is great\n";
    vi.stubGlobal(
      "fetch",
      vi.fn().mockResolvedValue({ ok: true, text: () => Promise.resolve(vtt) }),
    );
    render(<Player videoId="v1" onDeleted={() => {}} />);
    const toggle = await screen.findByRole("button", { name: /Transcript/i });
    fireEvent.click(toggle);
    expect(
      await screen.findByText(/Battery life is great/i),
    ).toBeInTheDocument();

    const vid = document.querySelector("video") as HTMLVideoElement;
    const seekSpy = vi.spyOn(vid, "currentTime", "set");

    // The words are not a control — reading a line must not move the video.
    fireEvent.click(screen.getByText(/Battery life is great/i));
    expect(seekSpy).not.toHaveBeenCalled();

    // The timestamp is.
    fireEvent.click(screen.getByRole("button", { name: /Play from 0:10/ }));
    expect(seekSpy).toHaveBeenCalledWith(10);
  });

  // The event arrives as a prop now: App owns the session's one SSE stream and
  // hands summary events down, rather than this page opening a second
  // connection to hear what App had already decoded.
  it("updates live when a summary event arrives for the open video", async () => {
    vi.mocked(getVideo)
      .mockResolvedValueOnce(
        makeVideo({ id: "v1", summary_status: "running", has_subtitles: true }),
      )
      .mockResolvedValueOnce(
        makeVideo({
          id: "v1",
          summary_status: "done",
          summary: "Fresh summary.",
        }),
      );
    const { rerender } = render(<Player videoId="v1" onDeleted={() => {}} />);
    expect(await screen.findByText(/summarizing/i)).toBeInTheDocument();

    rerender(
      <Player
        videoId="v1"
        onDeleted={() => {}}
        summaryEvent={{ videoId: "v1", status: "done" }}
      />,
    );

    expect(await screen.findByText(/fresh summary/i)).toBeInTheDocument();
  });

  it("offers Re-download on the stage of a reclaimed video", async () => {
    vi.mocked(getVideo).mockResolvedValue(
      makeVideo({ id: "v1", status: "tombstoned", has_media: false }),
    );
    vi.mocked(redownload).mockResolvedValue(undefined);
    render(<Player videoId="v1" onDeleted={() => {}} />);

    const stage = await waitFor(() => {
      const el = document.querySelector(".stage-gone");
      if (!el) throw new Error("stage not rendered yet");
      return el as HTMLElement;
    });
    fireEvent.click(
      within(stage).getByRole("button", { name: /re-download/i }),
    );

    await waitFor(() => expect(redownload).toHaveBeenCalledWith("v1"));
  });

  it("renders the channel name as a clickable link when onOpenChannel is provided", async () => {
    const onOpenChannel = vi.fn();
    render(
      <Player
        videoId="v1"
        onDeleted={() => {}}
        onOpenChannel={onOpenChannel}
      />,
    );
    const link = await screen.findByRole("button", { name: "Veritasium" });
    fireEvent.click(link);
    expect(onOpenChannel).toHaveBeenCalledWith("chan1");
  });

  it("writes a picked category and shows it at once", async () => {
    vi.mocked(getVideo).mockResolvedValue(makeVideo({ category: "gaming" }));
    render(<Player videoId="v1" onDeleted={() => {}} />);

    const pill = await screen.findByRole("button", {
      name: /Category: Gaming/,
    });
    fireEvent.click(pill);
    fireEvent.click(screen.getByRole("menuitemradio", { name: /^AI$/ }));

    expect(setCategory).toHaveBeenCalledWith("v1", "ai");
    await screen.findByRole("button", {
      name: /Category: AI/,
    });
  });

  // Optimistic, so a failed write must put the old category back rather than
  // leave the pill showing a choice the server never accepted.
  it("rolls the pill back when the category write fails", async () => {
    vi.mocked(getVideo).mockResolvedValue(makeVideo({ category: "gaming" }));
    vi.mocked(setCategory).mockRejectedValueOnce(new Error("nope"));
    render(<Player videoId="v1" onDeleted={() => {}} />);

    fireEvent.click(
      await screen.findByRole("button", { name: /Category: Gaming/ }),
    );
    fireEvent.click(screen.getByRole("menuitemradio", { name: /^AI$/ }));

    await screen.findByRole("button", { name: /Category: Gaming/ });
  });

  describe("direct playback (AirPlay)", () => {
    // findVideoSrc waits for the <video> to carry a src. It starts without one
    // — the element mounts before the preference is known — so "has a src" is
    // the real signal here, not "is mounted".
    async function findVideoSrc(): Promise<string> {
      return waitFor(() => {
        const v = document.querySelector("video");
        const src = v?.getAttribute("src");
        if (!src) throw new Error("video has no src yet");
        return src;
      });
    }

    it("plays the session-gated stream when direct playback is off", async () => {
      vi.mocked(getVideo).mockResolvedValue(makeVideo());
      vi.mocked(getSettings).mockResolvedValue(makeSettings(false, false));
      render(<Player videoId="v1" onDeleted={() => {}} />);

      expect(await findVideoSrc()).toBe("/api/videos/v1/stream");
      expect(createPlaybackGrant).not.toHaveBeenCalled();
    });

    // An AirPlay receiver fetches the src itself with no session cookie, so
    // with the setting on the src has to be the grant URL before playback ever
    // starts — Safari's AirPlay button is inside the native controls and can't
    // be intercepted at click time.
    it("plays a minted grant URL when direct playback is on", async () => {
      vi.mocked(getVideo).mockResolvedValue(makeVideo());
      vi.mocked(getSettings).mockResolvedValue(makeSettings(false, true));
      vi.mocked(createPlaybackGrant).mockResolvedValue({
        url: "/api/p/tok123/stream",
        expires_at: "2026-07-29 10:00:00",
      });
      render(<Player videoId="v1" onDeleted={() => {}} />);

      expect(await findVideoSrc()).toBe("/api/p/tok123/stream");
      expect(createPlaybackGrant).toHaveBeenCalledWith("v1");
    });

    // A failed mint must not cost the user playback — the worst case is that
    // AirPlay doesn't work, which is where they were before turning it on.
    it("falls back to the session stream when minting fails", async () => {
      vi.mocked(getVideo).mockResolvedValue(makeVideo());
      vi.mocked(getSettings).mockResolvedValue(makeSettings(false, true));
      vi.mocked(createPlaybackGrant).mockRejectedValue(new Error("nope"));
      render(<Player videoId="v1" onDeleted={() => {}} />);

      expect(await findVideoSrc()).toBe("/api/videos/v1/stream");
    });

    // Switching videos must never leave the new video's <video> carrying the
    // previous video's URL, however briefly: the old media is warm in the cache
    // and its loadedmetadata would fire against the new video's state, setting
    // resumeAppliedRef and costing the new video its resume position.
    it("never carries the previous video's grant URL while minting the next", async () => {
      const first = makeVideo({ id: "v1", title: "First Video" });
      const second = makeVideo({ id: "v2", title: "A Different Video" });
      vi.mocked(getVideo).mockImplementation(async (id: string) =>
        id === "v1" ? first : second,
      );
      vi.mocked(getSettings).mockResolvedValue(makeSettings(false, true));
      vi.mocked(createPlaybackGrant)
        .mockResolvedValueOnce({
          url: "/api/p/tok-v1/stream",
          expires_at: "2026-07-29 10:00:00",
        })
        // v2's mint never settles, holding the swap window wide open.
        .mockReturnValueOnce(new Promise(() => {}));

      const { rerender } = render(<Player videoId="v1" onDeleted={() => {}} />);
      expect(await findVideoSrc()).toBe("/api/p/tok-v1/stream");

      // Sampling the DOM after the swap has settled would prove nothing — the
      // stale src only exists between the commit that mounts v2's element and
      // the effect that would replace it. A MutationObserver runs as a
      // microtask, so it sees every intermediate state that a browser's media
      // loader would also act on.
      const seen: (string | null)[] = [];
      const obs = new MutationObserver(() => {
        const el = document.querySelector("video");
        if (el) seen.push(el.getAttribute("src"));
      });
      obs.observe(document.body, {
        childList: true,
        subtree: true,
        attributes: true,
        attributeFilter: ["src"],
      });

      rerender(<Player videoId="v2" onDeleted={() => {}} />);
      await screen.findByText("A Different Video");
      obs.disconnect();

      expect(seen).not.toContain("/api/p/tok-v1/stream");
      expect(document.querySelector("video")?.getAttribute("src")).toBeNull();
    });
  });

  // The sleep timer drains a millisecond budget by wall-clock deltas taken on
  // `timeupdate`, so these tests need no fake timers at all — a stubbed
  // Date.now plus dispatched timeupdate events reproduce playback exactly,
  // and nothing here can leak fake timers into the tests that follow.
  describe("sleep timer", () => {
    let now = 1_700_000_000_000;
    // mountPlayer stubs Date.now, and nothing in the suite restores spies for
    // it: without this the stub outlives the describe and every test that runs
    // after it sees a frozen clock.
    let nowSpy: { mockRestore: () => void } | null = null;

    afterEach(() => {
      nowSpy?.mockRestore();
      nowSpy = null;
    });

    // Simulates `ms` of continuous playback: timeupdate fires ~4x/sec in a
    // real browser, and the drain clamps any single gap to SLEEP_MAX_TICK_MS,
    // so the clock has to move in steps no larger than that clamp.
    function play(el: HTMLVideoElement, ms: number) {
      let left = ms;
      while (left > 0) {
        const step = Math.min(2000, left);
        now += step;
        fireEvent.timeUpdate(el);
        left -= step;
      }
    }

    async function mountPlayer() {
      now = 1_700_000_000_000;
      nowSpy = vi.spyOn(Date, "now").mockImplementation(() => now);
      render(<Player videoId="v1" onDeleted={() => {}} />);
      const el = await waitFor(() => {
        const found = document.querySelector("video");
        if (!found) throw new Error("video element not mounted yet");
        return found;
      });
      // jsdom has no playback engine; pause() is the assertion target.
      const pause = vi.fn();
      el.pause = pause;
      Object.defineProperty(el, "currentTime", { value: 120, writable: true });
      return { el, pause };
    }

    async function arm(minutes: number) {
      fireEvent.click(await screen.findByRole("button", { name: /sleep/i }));
      fireEvent.click(
        screen.getByRole("menuitemradio", { name: `${minutes} minutes` }),
      );
    }

    it("counts down as the video plays", async () => {
      const { el } = await mountPlayer();
      await arm(5);

      play(el, 60_000);

      expect(document.querySelector(".sleepleft")?.textContent).toBe("4:00");
    });

    it("pauses the video, stores the position and disarms when the budget runs out", async () => {
      const { el, pause } = await mountPlayer();
      vi.mocked(setResume).mockClear();
      await arm(5);

      play(el, 5 * 60_000);

      expect(pause).toHaveBeenCalledTimes(1);
      // The pause point is flushed rather than waiting out the resume
      // throttle whose next tick is never coming.
      expect(setResume).toHaveBeenCalledWith("v1", 120, 1);
      // Back to its resting label, so the pill invites a fresh timer.
      expect(
        screen.getByRole("button", { name: /sleep timer off/i }),
      ).toBeInTheDocument();
    });
  });
});

// The <video> no longer belongs to this page: it is portalled into the shared
// host so that leaving the player does not stop playback. These cover that
// seam — everything the Player does WITH the element is exercised above and is
// deliberately unchanged by it.
describe("Player video host", () => {
  beforeEach(() => {
    vi.mocked(getVideo).mockReset();
    vi.mocked(getVideo).mockResolvedValue(makeVideo());
    vi.mocked(getSettings).mockResolvedValue(makeSettings(false));
  });
  afterEach(() => {
    resetVideoHostForTests();
  });

  it("renders the video into the shared host, then parks it on the stage", async () => {
    const { container } = render(<Player videoId="v1" onDeleted={() => {}} />);
    await waitFor(() => expect(document.querySelector("video")).toBeTruthy());
    // React renders it into the host, not straight into this page's tree…
    expect(videoHostNode().querySelector("video")).toBeTruthy();
    // …and the host is then parked in the stage's slot, so on the player page
    // the video still sits exactly where it always did. The parking is a later
    // effect than the render, so it gets its own wait.
    await waitFor(() =>
      expect(videoHostNode().parentElement).toBe(
        container.querySelector(".stage-slot"),
      ),
    );
  });

  // The regression this whole change exists to prevent: navigating away used
  // to unmount the element. Now the page merely hides, the element is the same
  // object, and it is still in the document — the two conditions under which
  // the UA leaves playback alone.
  it("keeps the same element when the page is hidden", async () => {
    const { container, rerender } = render(
      <Player videoId="v1" onDeleted={() => {}} />,
    );
    await waitFor(() => expect(document.querySelector("video")).toBeTruthy());
    // Parked on the stage first (a later effect than the render): otherwise
    // the "released" check below would pass on a host that was never parked.
    await waitFor(() =>
      expect(videoHostNode().parentElement).toBe(
        container.querySelector(".stage-slot"),
      ),
    );
    const first = document.querySelector("video");
    rerender(<Player videoId="v1" visible={false} onDeleted={() => {}} />);
    expect(document.querySelector("video")).toBe(first);
    expect(document.body.contains(first)).toBe(true);
    // Released, so the dock can take it.
    expect(videoHostNode().parentElement).not.toBe(
      container.querySelector(".stage-slot"),
    );
  });

  // The dock is gated on this, not on the page being opened: walking into
  // "Now playing", reading the summary and walking out should leave nothing
  // behind. Opening a page is not watching.
  it("reports playback starting, and not merely the page opening", async () => {
    const onPlaybackStarted = vi.fn();
    render(
      <Player
        videoId="v1"
        onDeleted={() => {}}
        onPlaybackStarted={onPlaybackStarted}
      />,
    );
    await waitFor(() => expect(document.querySelector("video")).toBeTruthy());
    // The page has loaded and the element exists — and still nothing is
    // playing, so nothing has been claimed.
    expect(onPlaybackStarted).not.toHaveBeenCalled();

    fireEvent.play(document.querySelector("video") as HTMLVideoElement);
    expect(onPlaybackStarted).toHaveBeenCalledWith("v1");
  });

  // Whether a page has a file is what settles what the page IS. App records
  // where a video was opened from before that is knowable — a search result may
  // be either — and a video with media is one being watched. That is also what
  // keeps two Players from rendering a <video> into the one shared host: the
  // marker goes, and the page is handed to the Player that owns playback.
  it("reports whether the page it opened has a file", async () => {
    const onMediaKnown = vi.fn();
    render(
      <Player videoId="v1" onDeleted={() => {}} onMediaKnown={onMediaKnown} />,
    );
    await waitFor(() => expect(onMediaKnown).toHaveBeenCalledWith("v1", true));

    onMediaKnown.mockClear();
    vi.mocked(getVideo).mockResolvedValue(
      makeVideo({ id: "v2", has_media: false, status: "tombstoned" }),
    );
    render(
      <Player videoId="v2" onDeleted={() => {}} onMediaKnown={onMediaKnown} />,
    );
    await waitFor(() => expect(onMediaKnown).toHaveBeenCalledWith("v2", false));
  });
});

// The Search index group is the Details tab's last, and the only part of it
// that costs a request.
describe("Player search index group", () => {
  beforeEach(() => {
    vi.mocked(getVideo).mockReset();
    vi.mocked(getVideo).mockResolvedValue(makeVideo({ indexed: true }));
    vi.mocked(getSettings).mockReset();
    vi.mocked(getSettings).mockResolvedValue(makeSettings(false));
    vi.mocked(getVideoEmbeddings).mockClear();
  });
  afterEach(() => {
    vi.unstubAllGlobals();
  });

  it("shows what the index holds, once the tab is open", async () => {
    render(<Player videoId="v1" onDeleted={() => {}} />);
    fireEvent.click(await screen.findByRole("button", { name: "Details" }));

    expect(await screen.findByText("Search index")).toBeInTheDocument();
    expect(screen.getByText("Tokens embedded")).toBeInTheDocument();
    expect(getVideoEmbeddings).toHaveBeenCalledWith("v1");
  });
});
