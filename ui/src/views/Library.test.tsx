import { resetSettingsStoreForTests } from "../settingsStore";
import { describe, it, expect, vi, beforeEach, afterEach } from "vitest";
import { render, screen, fireEvent, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { VideoCard } from "../components/VideoCard";
import type { Video, VideoCounts, VideoFilter } from "../api/types";

// baseVideo is a minimal, valid Video row; each test overrides only the
// fields that drive the lifecycle line being asserted.
function baseVideo(overrides: Partial<Video> = {}): Video {
  return {
    id: "v1",
    url: "https://youtu.be/v1",
    title: "A Test Video",
    channel_id: "chan1",
    channel_name: "Test Channel",
    duration_seconds: 754,
    has_thumbnail: false,
    has_media: true,
    availability: "available",
    status: "downloaded",
    watched: false,
    resume_position_seconds: 0,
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
    ...overrides,
  };
}

const noop = () => {};

describe("VideoCard", () => {
  it("carries the channel and the air date in full words", () => {
    const daysAgo = (n: number) =>
      new Date(Date.now() - n * 86400000).toISOString();
    render(
      <VideoCard
        video={baseVideo({
          downloaded_at: daysAgo(3),
          published_at: daysAgo(90),
        })}
        retentionDays={14}
        onOpen={noop}
        onToggleFavorite={noop}
        onToggleWatched={noop}
      />,
    );
    const text = document.querySelector(".vc-meta")?.textContent;
    expect(text).toBe("Test Channel, 3 months ago");
  });

  it("says nothing under a favorite, and never counts one down", () => {
    render(
      <VideoCard
        video={baseVideo({ favorite: true, watched: true })}
        retentionDays={14}
        onOpen={noop}
        onToggleFavorite={noop}
        onToggleWatched={noop}
      />,
    );
    // Watched AND favorite — the case that proves the favorite branch returns
    // instead of falling through to the expiry countdown below it. A kept
    // video is never swept, so a countdown here would be a lie.
    expect(screen.queryByText(/Expires/)).not.toBeInTheDocument();
    expect(
      screen.getByRole("button", { name: "Remove from favorites" }),
    ).toBeInTheDocument();
  });

  it('renders "Expires in N days" for a watched, non-favorite video', () => {
    const fiveDaysAgo = new Date(
      Date.now() - 5 * 24 * 60 * 60 * 1000,
    ).toISOString();
    render(
      <VideoCard
        video={baseVideo({
          watched: true,
          watched_at: fiveDaysAgo,
          favorite: false,
        })}
        retentionDays={14}
        onOpen={noop}
        onToggleFavorite={noop}
        onToggleWatched={noop}
      />,
    );
    // 14 - 5 = 9 days left.
    expect(screen.getByText(/Expires in 9 days/)).toBeInTheDocument();
  });

  it("calls onOpen with the video id when the thumbnail is clicked", async () => {
    const onOpen = vi.fn();
    render(
      <VideoCard
        video={baseVideo()}
        retentionDays={14}
        onOpen={onOpen}
        onToggleFavorite={noop}
        onToggleWatched={noop}
      />,
    );
    screen.getByRole("button", { name: /Open A Test Video/ }).click();
    expect(onOpen).toHaveBeenCalledWith("v1");
  });

  it('shows "Download failed" + a Re-download button for an errored video and calls onRedownload', () => {
    const onRedownload = vi.fn();
    render(
      <VideoCard
        video={baseVideo({ id: "v1", status: "error" })}
        retentionDays={14}
        onOpen={noop}
        onToggleFavorite={noop}
        onToggleWatched={noop}
        onRedownload={onRedownload}
      />,
    );
    expect(screen.getByText("Download failed")).toBeInTheDocument();
    const btn = screen.getByRole("button", { name: /re-download/i });
    fireEvent.click(btn);
    expect(onRedownload).toHaveBeenCalledWith("v1");
  });

  // A tombstoned video lost its file and nothing else: the poster says so, and
  // the rest of the card reads as on any other video.
  it("marks a tombstoned video Removed and offers it again", () => {
    render(
      <VideoCard
        video={baseVideo({
          status: "tombstoned",
          has_media: false,
          watched: true,
          watched_at: "2026-01-01T00:00:00Z",
        })}
        retentionDays={14}
        onOpen={noop}
        onToggleFavorite={noop}
        onToggleWatched={noop}
        onRedownload={noop}
      />,
    );
    expect(screen.getByText("Removed")).toBeInTheDocument();
    // Nothing is left to expire.
    expect(screen.queryByText(/Expires/)).not.toBeInTheDocument();
    expect(
      screen.getByRole("button", { name: /re-download/i }),
    ).toBeInTheDocument();
  });

  it("dims a watched video only where the list mixes both", () => {
    const card = (dimWatched: boolean, watched: boolean) =>
      render(
        <VideoCard
          video={baseVideo({ watched })}
          retentionDays={14}
          dimWatched={dimWatched}
          onOpen={noop}
          onToggleFavorite={noop}
          onToggleWatched={noop}
        />,
      ).container.querySelector(".seen");
    expect(card(true, true)).not.toBeNull();
    expect(card(true, false)).toBeNull();
    expect(card(false, true)).toBeNull();
  });

  it("does not open the video when a control inside the card is clicked", () => {
    // Given: a card with a channel link and a watched toggle.
    const onOpen = vi.fn();
    const onOpenChannel = vi.fn();
    const onToggleWatched = vi.fn();
    render(
      <VideoCard
        video={baseVideo()}
        retentionDays={14}
        onOpen={onOpen}
        onToggleFavorite={noop}
        onToggleWatched={onToggleWatched}
        onOpenChannel={onOpenChannel}
      />,
    );

    // When: the channel link and the watched toggle are clicked.
    fireEvent.click(screen.getByRole("button", { name: "Test Channel" }));
    fireEvent.click(screen.getByRole("button", { name: "Mark watched" }));

    // Then: each control did its own job and neither navigated to the player.
    expect(onOpenChannel).toHaveBeenCalledWith("chan1");
    expect(onToggleWatched).toHaveBeenCalledWith("v1");
    expect(onOpen).not.toHaveBeenCalled();
  });
});

// Library view: category chip row + filtering. Mocks the "../api" barrel
// the same way App.test.tsx does, since Library.tsx imports from it
// directly (listVideos, getSettings, listDownloads, streamDownloads,
// setFavorite, setWatched, redownload).
vi.mock("../api", () => ({
  listVideos: vi.fn(),
  getVideoCounts: vi.fn(),
  getSettings: vi.fn().mockResolvedValue({ retention_days: 14 }),
  listDownloads: vi.fn().mockResolvedValue([]),
  streamDownloads: vi.fn().mockImplementation(() => new Promise(() => {})),
  setFavorite: vi.fn(),
  setWatched: vi.fn(),
  redownload: vi.fn(),
}));

import { Library } from "./Library";
import { listVideos, getVideoCounts, setFavorite, setWatched } from "../api";

// countsOf is what the server would answer for this library: the chip row
// computed from a list of rows with videos.Store.List's filter semantics. The
// tests hand the same fixtures to it that they hand to listVideos, so the
// numbers on the chips and the rows in the grid come from one source.
const CHIP_FILTERS: VideoFilter[] = [
  "all",
  "unwatched",
  "in_progress",
  "watched",
  "favorites",
];
function inChip(v: Video, f: VideoFilter): boolean {
  switch (f) {
    case "unwatched":
      return (
        v.status === "downloaded" &&
        !v.watched &&
        v.resume_position_seconds === 0
      );
    case "in_progress":
      return (
        v.status === "downloaded" && !v.watched && v.resume_position_seconds > 0
      );
    case "watched":
      return v.watched && v.status !== "tombstoned";
    case "favorites":
      return v.favorite;
    default:
      return true;
  }
}
function countsOf(rows: Video[]): VideoCounts {
  const filters = {} as VideoCounts["filters"];
  const categories = {} as VideoCounts["categories"];
  for (const f of CHIP_FILTERS) {
    const hits = rows.filter((v) => inChip(v, f));
    filters[f] = hits.length;
    categories[f] = {};
    for (const v of hits) {
      categories[f][v.category] = (categories[f][v.category] ?? 0) + 1;
    }
  }
  return { filters, categories };
}

const categoryVideo = baseVideo;

describe("Library", () => {
  beforeEach(() => {
    resetSettingsStoreForTests();
    vi.mocked(listVideos).mockReset();
    // An empty chip row by default; a test that reads a number, or clicks a
    // category chip (which only exists while its count is above zero), hands
    // getVideoCounts the same fixtures it hands listVideos.
    vi.mocked(getVideoCounts).mockReset();
    vi.mocked(getVideoCounts).mockResolvedValue(countsOf([]));
  });

  afterEach(() => {
    vi.useRealTimers();
    vi.unstubAllGlobals();
  });

  // Two effects write the counts: the query's own, and the one that refires when
  // a download finishes — and the second carries whatever query was in the box at
  // the time. Without an epoch of their own, its late response repaints every
  // chip with the older query's numbers, and unlike the grid the counts have
  // nothing to correct them until the query changes again.
  it("ignores a queue-triggered count response the search has moved past", async () => {
    const deferred: Array<(c: VideoCounts) => void> = [];
    // Only the counts are held open; the grid's fetch resolves straight away
    // so the page renders.
    vi.mocked(getVideoCounts).mockImplementation(
      () => new Promise<VideoCounts>((resolve) => deferred.push(resolve)),
    );
    vi.mocked(listVideos).mockResolvedValue([
      categoryVideo({ id: "v1", title: "a video" }),
    ]);

    const { rerender } = render(
      <Library
        onOpenVideo={() => {}}
        search="kub"
        onSearchChange={() => {}}
        queueSignal="job-1"
      />,
    );
    await screen.findByText("a video");

    // A download finishes while "kub" is in the box: a second count fetch goes
    // out carrying that query.
    rerender(
      <Library
        onOpenVideo={() => {}}
        search="kub"
        onSearchChange={() => {}}
        queueSignal="job-1,job-2"
      />,
    );
    // Then the user finishes typing, which claims the counts for the new query.
    rerender(
      <Library
        onOpenVideo={() => {}}
        search="kubernetes"
        onSearchChange={() => {}}
        queueSignal="job-1,job-2"
      />,
    );
    await waitFor(() => expect(deferred.length).toBe(3));

    // The newest query answers first, then the queue's older one arrives late.
    deferred[2](
      countsOf([
        categoryVideo({ id: "a", title: "kubernetes one" }),
        categoryVideo({ id: "b", title: "kubernetes two" }),
      ]),
    );
    deferred[1](
      countsOf([
        categoryVideo({ id: "c" }),
        categoryVideo({ id: "d" }),
        categoryVideo({ id: "e" }),
        categoryVideo({ id: "f" }),
      ]),
    );

    // The chips still report the query the user is actually looking at.
    expect(
      await screen.findByRole("button", { name: "All 2" }),
    ).toBeInTheDocument();
  });

  // A chip's number answers "how many would I see if I clicked this", so with a
  // query in the search box it has to be scoped to that query too.
  it("scopes the chip counts to the search query", async () => {
    const library = [
      categoryVideo({ id: "v1", title: "matching video" }),
      categoryVideo({ id: "v2", title: "other video" }),
      categoryVideo({ id: "v3", title: "another one" }),
    ];
    const matching = (q?: string) =>
      q ? library.filter((v) => v.title.includes(q)) : library;
    vi.mocked(listVideos).mockImplementation((opts) =>
      Promise.resolve(matching(opts?.q)),
    );
    vi.mocked(getVideoCounts).mockImplementation((opts) =>
      Promise.resolve(countsOf(matching(opts?.q))),
    );
    render(
      <Library
        onOpenVideo={() => {}}
        search="matching"
        onSearchChange={() => {}}
      />,
    );
    await screen.findByText("matching video");

    await waitFor(() => {
      expect(getVideoCounts).toHaveBeenCalledWith(
        expect.objectContaining({ q: "matching" }),
      );
    });
    expect(
      await screen.findByRole("button", { name: "All 1" }),
    ).toBeInTheDocument();
    expect(
      screen.getByRole("option", { name: "Uncategorized (1)" }),
    ).toBeInTheDocument();
  });

  it("defaults to the Unwatched chip and fetches with the unwatched filter", async () => {
    vi.mocked(listVideos).mockResolvedValue([
      categoryVideo({ id: "v1", title: "fresh video", watched: false }),
    ]);
    render(
      <Library onOpenVideo={() => {}} search="" onSearchChange={() => {}} />,
    );
    await screen.findByText("fresh video");

    expect(screen.getByRole("button", { name: /Unwatched/ })).toHaveAttribute(
      "aria-pressed",
      "true",
    );
    await waitFor(() => {
      expect(listVideos).toHaveBeenCalledWith(
        expect.objectContaining({ filter: "unwatched" }),
      );
    });
  });

  it("drops a card from the Unwatched grid the moment it is marked watched", async () => {
    const v = categoryVideo({
      id: "v1",
      title: "unwatched vid",
      watched: false,
    });
    vi.mocked(listVideos).mockResolvedValue([v]);
    vi.mocked(setWatched).mockResolvedValue({
      watched: true,
      state_version: 2,
    });
    render(
      <Library onOpenVideo={() => {}} search="" onSearchChange={() => {}} />,
    );
    await screen.findByText("unwatched vid");

    fireEvent.click(screen.getByRole("button", { name: /Unwatched/ }));
    await waitFor(() =>
      expect(listVideos).toHaveBeenCalledWith(
        expect.objectContaining({ filter: "unwatched" }),
      ),
    );

    // Optimistic mark-watched: the card no longer matches the Unwatched filter,
    // so it must leave the grid at once (not linger until the next refetch).
    fireEvent.click(screen.getByRole("button", { name: "Mark watched" }));
    await waitFor(() => expect(setWatched).toHaveBeenCalledWith("v1", true));
    await waitFor(() =>
      expect(screen.queryByText("unwatched vid")).not.toBeInTheDocument(),
    );
  });

  it("filters by category", async () => {
    const aiVideo = categoryVideo({
      id: "v1",
      title: "ai video title",
      category: "ai",
    });
    const newsVideo = categoryVideo({
      id: "v2",
      title: "news video title",
      category: "news",
    });

    vi.mocked(listVideos).mockImplementation(async (opts) => {
      if (opts?.category === "ai") return [aiVideo];
      return [aiVideo, newsVideo];
    });
    vi.mocked(getVideoCounts).mockResolvedValue(countsOf([aiVideo, newsVideo]));

    render(
      <Library onOpenVideo={() => {}} search="" onSearchChange={() => {}} />,
    );

    expect(await screen.findByText("news video title")).toBeInTheDocument();

    await userEvent.selectOptions(
      screen.getByLabelText("Category"),
      await screen.findByRole("option", { name: "AI (1)" }),
    );

    await waitFor(() => {
      expect(screen.queryByText(/news video title/i)).not.toBeInTheDocument();
    });
    expect(screen.getByText("ai video title")).toBeInTheDocument();
  });

  it("keeps the selected category when a finishing download refreshes the list", async () => {
    // Given: a category filter is active. A video joins the library the moment
    // its download completes, and App signals that by handing down a changed
    // queueSignal — Library no longer runs its own queue poll.
    const aiVideo = categoryVideo({
      id: "v1",
      title: "ai video title",
      category: "ai",
    });
    vi.mocked(listVideos).mockResolvedValue([aiVideo]);
    vi.mocked(getVideoCounts).mockResolvedValue(countsOf([aiVideo]));

    const { rerender } = render(
      <Library
        onOpenVideo={() => {}}
        search=""
        onSearchChange={() => {}}
        queueSignal="7"
      />,
    );
    await userEvent.selectOptions(
      screen.getByLabelText("Category"),
      await screen.findByRole("option", { name: "AI (1)" }),
    );
    await waitFor(() => {
      expect(listVideos).toHaveBeenCalledWith(
        expect.objectContaining({ filter: "unwatched", category: "ai" }),
      );
    });
    vi.mocked(listVideos).mockClear();

    // When: the last download finishes.
    rerender(
      <Library
        onOpenVideo={() => {}}
        search=""
        onSearchChange={() => {}}
        queueSignal=""
      />,
    );

    // Then: the refresh still carries the category, not just the status — the
    // bug this pins is a refresh that silently resets the user's filter.
    await waitFor(() => {
      expect(listVideos).toHaveBeenCalledWith(
        expect.objectContaining({ filter: "unwatched", category: "ai" }),
      );
    });
  });

  it("refetches with the query when the search prop changes", async () => {
    vi.mocked(listVideos).mockResolvedValue([]);
    const { rerender } = render(
      <Library onOpenVideo={() => {}} search="" onSearchChange={() => {}} />,
    );
    await screen.findByLabelText(/sort/i);

    rerender(
      <Library
        onOpenVideo={() => {}}
        search="abyss"
        onSearchChange={() => {}}
      />,
    );

    await waitFor(() => {
      expect(listVideos).toHaveBeenCalledWith(
        expect.objectContaining({ q: "abyss" }),
      );
    });
  });

  // The grid opens on import date, not air date: what it is asked on arrival is
  // "what came in last?". Pinned here — first fetch AND the select's own value —
  // because this default has been argued both ways before and would otherwise
  // drift back silently.
  it("opens on import date, newest first", async () => {
    vi.mocked(listVideos).mockResolvedValue([]);
    render(
      <Library onOpenVideo={() => {}} search="" onSearchChange={() => {}} />,
    );
    await screen.findByLabelText(/sort/i);

    expect((screen.getByLabelText(/sort/i) as HTMLSelectElement).value).toBe(
      "added_newest",
    );
    await waitFor(() => {
      expect(listVideos).toHaveBeenCalledWith(
        expect.objectContaining({ sort: "added_newest" }),
      );
    });
  });

  it("choosing a sort option refetches with that sort", async () => {
    vi.mocked(listVideos).mockResolvedValue([]);
    const user = userEvent.setup();
    render(
      <Library onOpenVideo={() => {}} search="" onSearchChange={() => {}} />,
    );
    await screen.findByLabelText(/sort/i);

    await user.selectOptions(screen.getByLabelText(/sort/i), "longest");

    await waitFor(() => {
      expect(listVideos).toHaveBeenCalledWith(
        expect.objectContaining({ sort: "longest" }),
      );
    });
  });

  it("clicking favorite calls setFavorite and updates optimistically", async () => {
    const v = categoryVideo({ id: "v1", favorite: false });
    vi.mocked(listVideos).mockResolvedValue([v]);
    vi.mocked(setFavorite).mockResolvedValue(true);
    render(
      <Library onOpenVideo={() => {}} search="" onSearchChange={() => {}} />,
    );
    await screen.findByText("A Test Video");

    fireEvent.click(screen.getByRole("button", { name: "Add to favorites" }));

    await waitFor(() => expect(setFavorite).toHaveBeenCalledWith("v1", true));
    expect(
      await screen.findByRole("button", { name: "Remove from favorites" }),
    ).toBeInTheDocument();
  });

  it("reverts the optimistic favorite flip when setFavorite fails", async () => {
    const v = categoryVideo({ id: "v1", favorite: false });
    vi.mocked(listVideos).mockResolvedValue([v]);
    vi.mocked(setFavorite).mockRejectedValue(new Error("network down"));
    render(
      <Library onOpenVideo={() => {}} search="" onSearchChange={() => {}} />,
    );
    await screen.findByText("A Test Video");

    fireEvent.click(screen.getByRole("button", { name: "Add to favorites" }));

    // Optimistic update fires immediately.
    expect(
      await screen.findByRole("button", { name: "Remove from favorites" }),
    ).toBeInTheDocument();

    // Then reverts once the request rejects.
    await waitFor(() => {
      expect(
        screen.getByRole("button", { name: "Add to favorites" }),
      ).toBeInTheDocument();
    });
  });

  it("reverts the optimistic watched flip when setWatched fails", async () => {
    const v = categoryVideo({ id: "v1", watched: false });
    vi.mocked(listVideos).mockResolvedValue([v]);
    vi.mocked(setWatched).mockRejectedValue(new Error("network down"));
    render(
      <Library onOpenVideo={() => {}} search="" onSearchChange={() => {}} />,
    );
    // All filter so the optimistic flip is observable in place rather than
    // dropping the card out of the Unwatched grid.
    fireEvent.click(await screen.findByRole("button", { name: /^All \d/ }));
    await screen.findByText("A Test Video");

    fireEvent.click(screen.getByRole("button", { name: "Mark watched" }));

    // The optimistic flip lands synchronously with the click and the
    // rejection reverts it on the next macrotask, so this has to be a plain
    // query rather than a findBy: awaiting first lets the rollback win.
    expect(
      screen.getByRole("button", { name: "Mark unwatched" }),
    ).toBeInTheDocument();

    await waitFor(() => {
      expect(
        screen.getByRole("button", { name: "Mark watched" }),
      ).toBeInTheDocument();
    });
    // And it says why. A card that flips and flips back with no explanation
    // reads as a broken button.
    expect(screen.getByText("network down")).toBeInTheDocument();
  });

  it("clears the resume bar when a video is marked watched", async () => {
    // 40% in and unwatched: the card starts with a resume bar. Marking it
    // watched must drop the stored position — the API answers with the watched
    // flag alone, so a Library that forgot to zero it locally would show the
    // bar again the moment the card is un-watched.
    const v = categoryVideo({
      id: "v1",
      watched: false,
      duration_seconds: 100,
      resume_position_seconds: 40,
      state_version: 1,
    });
    vi.mocked(listVideos).mockResolvedValue([v]);
    vi.mocked(setWatched).mockResolvedValue({
      watched: true,
      state_version: 2,
    });
    render(
      <Library onOpenVideo={() => {}} search="" onSearchChange={() => {}} />,
    );
    fireEvent.click(await screen.findByRole("button", { name: /^All \d/ }));
    await screen.findByText("A Test Video");

    expect(document.querySelector(".resume")).not.toBeNull();

    fireEvent.click(screen.getByRole("button", { name: "Mark watched" }));
    await waitFor(() => expect(setWatched).toHaveBeenCalledWith("v1", true));
    await waitFor(() => expect(document.querySelector(".resume")).toBeNull());
    expect(document.querySelector(".grid .vcard")).not.toBeNull();

    // And the position is gone: un-watching brings the card back with no bar.
    vi.mocked(setWatched).mockResolvedValue({
      watched: false,
      state_version: 2,
    });
    fireEvent.click(screen.getByRole("button", { name: "Mark unwatched" }));
    await waitFor(() => expect(setWatched).toHaveBeenCalledWith("v1", false));
    expect(document.querySelector(".resume")).toBeNull();
  });

  // The regression this guards is silent and total on an idle queue. Re-download
  // flips the video to 'queued', which the ready-only list excludes, so the card
  // leaves the grid the instant it is clicked. If App is not told, the rail keeps
  // saying the queue is empty and the click reads as "I deleted my video".
  it("tells App the queue changed on re-download, before the card disappears", async () => {
    const errored = categoryVideo({ id: "v1", status: "error" });
    const { redownload } = await import("../api");
    vi.mocked(redownload).mockResolvedValue(undefined);
    vi.mocked(listVideos).mockResolvedValue([errored]);
    const onQueued = vi.fn();

    render(
      <Library
        onOpenVideo={() => {}}
        search=""
        onSearchChange={() => {}}
        onQueued={onQueued}
      />,
    );
    fireEvent.click(await screen.findByRole("button", { name: /^All \d/ }));
    await screen.findByText("Download failed");
    fireEvent.click(screen.getByRole("button", { name: /re-download/i }));

    await waitFor(() => expect(onQueued).toHaveBeenCalled());
  });

  // The completion signal is the identity of the in-flight jobs, not a count:
  // one job finishing as another is enqueued keeps the count at 1, but the id
  // set changes, and the finished video must still appear.
  it("refetches when the in-flight job set changes even if its size does not", async () => {
    const before = categoryVideo({ id: "a", title: "first video" });
    const after = categoryVideo({ id: "b", title: "second video" });
    let phase = 0;
    vi.mocked(listVideos).mockImplementation(async () =>
      phase === 0 ? [before] : [after],
    );

    const { rerender } = render(
      <Library
        onOpenVideo={() => {}}
        search=""
        onSearchChange={() => {}}
        queueSignal="5"
      />,
    );
    await screen.findByText("first video");

    phase = 1;
    rerender(
      <Library
        onOpenVideo={() => {}}
        search=""
        onSearchChange={() => {}}
        queueSignal="6"
      />,
    );

    await screen.findByText("second video");
  });

  describe("the videos that were started", () => {
    const started = (n: number) =>
      Array.from({ length: n }, (_, i) =>
        categoryVideo({
          id: `s${i}`,
          title: `started ${i}`,
          duration_seconds: 1200,
          resume_position_seconds: 600,
          category: "music",
        }),
      );
    const serve = (rows: Video[]) => {
      vi.mocked(listVideos).mockImplementation(async (opts) =>
        rows.filter((v) => inChip(v, opts?.filter ?? "all")),
      );
      vi.mocked(getVideoCounts).mockResolvedValue(countsOf(rows));
    };

    it("lead the Unwatched list and open where they stopped", async () => {
      serve([...started(1), categoryVideo({ id: "f", title: "fresh one" })]);
      const onOpenVideo = vi.fn();
      render(
        <Library
          onOpenVideo={onOpenVideo}
          search=""
          onSearchChange={() => {}}
        />,
      );
      fireEvent.click(
        await screen.findByRole("button", {
          name: /started 0.*Continue, 10 min left/,
        }),
      );
      expect(onOpenVideo).toHaveBeenCalledWith("s0");
      // Their category is on offer though no unwatched video has it.
      expect(
        await screen.findByRole("option", { name: "Music (1)" }),
      ).toBeInTheDocument();

      fireEvent.click(screen.getByRole("button", { name: /^Watched/ }));
      expect(
        screen.queryByRole("region", { name: "Continue watching" }),
      ).toBeNull();
    });

    it("count as a match for a search", async () => {
      serve(started(1));
      render(
        <Library
          onOpenVideo={() => {}}
          search="started"
          onSearchChange={() => {}}
        />,
      );
      expect(await screen.findByText("started 0")).toBeInTheDocument();
      expect(screen.queryByText("No videos match.")).toBeNull();
    });

    it("fold, and unfold on request", async () => {
      serve(started(8));
      render(
        <Library onOpenVideo={() => {}} search="" onSearchChange={() => {}} />,
      );
      await screen.findByText("started 5");
      expect(screen.queryByText("started 6")).toBeNull();
      fireEvent.click(screen.getByRole("button", { name: "Show all 8" }));
      expect(screen.getByText("started 7")).toBeInTheDocument();
      expect(document.querySelector(".contgrid.folded")).toBeNull();
      fireEvent.click(screen.getByRole("button", { name: "Show fewer" }));
      expect(screen.queryByText("started 6")).toBeNull();
    });
  });

  it("reports typing in the search box to its owner", async () => {
    vi.mocked(listVideos).mockResolvedValue([]);
    const user = userEvent.setup();
    const onSearchChange = vi.fn();
    render(
      <Library
        onOpenVideo={() => {}}
        search=""
        onSearchChange={onSearchChange}
      />,
    );
    await screen.findByRole("searchbox", { name: "Search titles" });

    await user.type(
      screen.getByRole("searchbox", { name: "Search titles" }),
      "v",
    );

    expect(onSearchChange).toHaveBeenCalledWith("v");
  });
});
