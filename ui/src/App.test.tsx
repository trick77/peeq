import { describe, it, expect, vi, beforeEach, afterEach } from "vitest";
import {
  render,
  screen,
  waitFor,
  fireEvent,
  within,
  act,
} from "@testing-library/react";
import { App } from "./App";
import { stubWidth } from "./test/matchMedia";
import {
  downloadsStatus,
  resumeYoutube,
  listDownloads,
  getMe,
  countPending,
  listSummaries,
  cancelDownload,
  cookieHealth,
  streamDownloads,
  listVideos,
  getPlaybackState,
} from "./api";
import { addDownload } from "./api/downloads";
import { searchVideos } from "./api/search";
// The Inbox reads its own module, not the barrel — the two listPending mocks
// are separate, and this is the one the rendered view actually calls.
import { listPending as listPendingApi } from "./api/pending";
import { getVideo } from "./api/videos";
import { notifyAuthExpired } from "./api/http";
import type { Job, PendingItem, User, Video } from "./api/types";

// An inbox video: discovered, summarised, but with no file yet. Its page is
// /video/<id> just like a downloaded video's.
const inboxItem: PendingItem = {
  video_id: "p1",
  channel_id: "c1",
  channel_name: "Channel One",
  title: "A video worth reading about",
  duration_seconds: 610,
  url: "https://youtube.com/watch?v=p1",
  published_at: "2026-07-28",
  discovered_at: "2026-07-29 09:00:00",
  summary_status: "done",
  auto_summary: true,
  summary_gave_up: false,
  has_subtitles: true,
};

// The barrel mock covers everything App loads on mount, plus the Library view's
// own imports so the library path renders without crashing. getPlaybackState is
// the server-side "now playing" pointer App uses as the rail's fallback; it
// defaults to empty here, which is the "nothing playing" case.
vi.mock("./api", async () => (await import("./test/apiMock")).apiMock());

const mockVideo = vi.hoisted<Video>(() => ({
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
}));

vi.mock("./api/videos", () => ({
  getVideo: vi.fn().mockResolvedValue(mockVideo),
  setFavorite: vi.fn(),
  setWatched: vi.fn(),
  setResume: vi.fn().mockResolvedValue(42),
  deleteVideo: vi.fn(),
  redownload: vi.fn(),
  listVideos: vi.fn().mockResolvedValue([]),
  getVideoCounts: vi.fn().mockResolvedValue({ filters: {}, categories: {} }),
  streamUrl: (id: string) => `/api/videos/${id}/stream`,
  thumbnailUrl: (id: string) => `/api/videos/${id}/thumbnail`,
  // The Inbox row's poster. Only reached once a test puts an item in the
  // inbox — until then listPending resolves empty and no card renders.
  pendingThumbnailUrl: (id: string) => `/api/pending/${id}/thumbnail`,
  // The player's Search index card side-loads this. Resolved with an empty
  // index so no card renders and nothing here has to know about it.
  getVideoEmbeddings: vi
    .fn()
    .mockResolvedValue({ chunks: 0, tokens: 0, kinds: [] }),
}));

vi.mock("./api/search", () => ({
  subtitlesUrl: (id: string) => `/api/videos/${id}/subtitles`,
  reprocess: vi.fn(),
  searchVideos: vi.fn().mockResolvedValue([]),
}));

vi.mock("./api/downloads", async (importOriginal) => ({
  ...(await importOriginal<typeof import("./api/downloads")>()),
  addDownload: vi.fn(),
}));

vi.mock("./api/channels", () => ({
  addChannel: vi.fn(),
  listChannels: vi.fn().mockResolvedValue([]),
  updateChannel: vi.fn(),
  subscribeChannel: vi.fn(),
  unsubscribeChannel: vi.fn(),
  deleteChannel: vi.fn(),
  getChannel: vi.fn(),
  scanChannel: vi.fn(),
  listAutoUnsubscribedChannels: vi.fn().mockResolvedValue([]),
  dismissDormantChannel: vi.fn(),
  resubscribeChannel: vi.fn(),
  channelAvatarUrl: (id: string) => `/api/channels/${id}/avatar`,
  channelBannerUrl: (id: string) => `/api/channels/${id}/banner`,
}));

vi.mock("./api/pending", () => ({
  listPending: vi.fn().mockResolvedValue([]),
  countPending: vi.fn().mockResolvedValue(0),
  downloadPending: vi.fn(),
  ignorePending: vi.fn(),
}));

// This environment's global localStorage is node's experimental one, which has
// no clear() and is not the browser object App talks to. A tiny map stands in
// for it, which also keeps one test's choice out of the next. Seeds the rail
// width an older version stored, the only key a test needs already set.
function stubStorage(seed?: string) {
  const map = new Map<string, string>();
  if (seed !== undefined) map.set("peeq.rail.collapsed", seed);
  Object.defineProperty(window, "localStorage", {
    configurable: true,
    value: {
      getItem: (k: string) => map.get(k) ?? null,
      setItem: (k: string, v: string) => void map.set(k, v),
      removeItem: (k: string) => void map.delete(k),
    },
  });
  return map;
}

// Reset the URL before every test in this file. useRoute() derives the
// initial view from window.location.pathname, and jsdom persists location
// across tests in a file — without this, the deep-link tests below (which
// enter at /video/<id>, /bogus, …) would leak their path into later
// describes that assume they start at "/". A root-level hook applies to
// every describe regardless of textual position.
afterEach(() => vi.unstubAllGlobals());
beforeEach(() => {
  window.history.replaceState(null, "", "/");
  // A fresh browser for every case. App now writes a "was signed in" hint on
  // each successful session check, and a hint left behind by the previous test
  // would change what the next one paints while the check is in flight — the
  // sign-in card, or nothing at all. Node's global localStorage has no clear(),
  // so a map stands in for it.
  stubStorage();
  // Empty the inbox for the same reason. This is the module the rendered Inbox
  // actually calls, and a mockResolvedValue outlives clearAllMocks (which drops
  // call history, not implementations) — so without this, the one test that
  // seeds an item would leave it in every later test's inbox.
  vi.mocked(listPendingApi).mockResolvedValue([]);
  // And restore the downloaded video, for the same reason: the one test that
  // makes getVideo answer with a fileless one would otherwise leave every later
  // test rendering the no-file page instead of a player.
  vi.mocked(getVideo).mockResolvedValue(mockVideo);
});

// The dock only starts its 3s poll once `jobs` already holds an active
// entry, so adding the first video to an empty dock used to leave it
// invisible until a manual reload: App passed Add a no-op onQueued, and
// the SSE progress handler can't help when the job is queued but not yet
// downloading. This asserts the add itself refreshes the queue.
describe("App dock bootstrap", () => {
  beforeEach(() => {
    // testing-library truncates its failure DOM dump at 7000 chars by
    // default, which cuts off the rail's lower nav groups and makes a
    // CI-only failure here impossible to diagnose from the log.
    process.env.DEBUG_PRINT_LIMIT = "100000";
    vi.clearAllMocks();
    // Restate every mock this test depends on rather than inheriting
    // whatever an earlier describe left behind — the paused-banner tests
    // above overwrite downloadsStatus, and clearAllMocks only drops call
    // history, not implementations.
    vi.mocked(getMe).mockResolvedValue({ sub: "u1", email: "a@b.c" } as User);
    vi.mocked(downloadsStatus).mockResolvedValue({
      paused: false,
      low_disk: false,
      youtube_paused: false,
      youtube_pause_reason: "",
    });
    vi.mocked(countPending).mockResolvedValue(0);
    vi.mocked(cookieHealth).mockResolvedValue({
      status: "valid",
      present: true,
    });
    vi.mocked(streamDownloads).mockReturnValue(new Promise<void>(() => {}));
  });

  it("refreshes the download queue after the Add view queues a video", async () => {
    vi.mocked(listDownloads).mockResolvedValue([]);
    vi.mocked(addDownload).mockResolvedValue({
      job_id: 7,
      video_id: "vynCRZwkWhE",
      title: "Queued video",
      channel_name: "Some channel",
      state: "pending",
      priority: 10,
    } as Job);

    render(<App />);

    // Wait for the authed shell before touching the rail: on a slow runner
    // the initial getMe() has not resolved yet.
    await screen.findByRole("button", { name: /Activity/ });
    fireEvent.click(
      screen.getByRole("button", { name: "Add a video or channel" }),
    );

    // Once queued, Activity must show the video without a reload — this is the
    // state that used to be terminal (the add seeds the poll). The rail count
    // deliberately stays dark: it lights for RUNNING work, and this job is
    // still only pending, so the page is what has to prove the refresh.
    vi.mocked(listDownloads).mockResolvedValue([
      {
        job_id: 7,
        video_id: "vynCRZwkWhE",
        title: "Queued video",
        state: "pending",
        priority: 10,
      } as Job,
    ]);

    const urlField = screen.getByLabelText("Video or channel URL");
    fireEvent.change(urlField, {
      target: { value: "https://www.youtube.com/watch?v=vynCRZwkWhE&t=68s" },
    });
    fireEvent.click(within(urlField.closest("form")!).getByRole("button"));

    fireEvent.click(screen.getByRole("button", { name: /Activity/ }));
    await waitFor(() => {
      expect(screen.getByText("Queued video")).toBeInTheDocument();
    });
  });
});

// Deep links: the URL is the source of truth for which page is open (route.ts),
// which is what retired the old nowPlaying sessionStorage reload-restore. A
// cold-loaded /video/<id> reopens the Player; a rail click pushes the matching
// URL; a back/forward re-derives the view from the URL via popstate.
//
// The server-side pointer (getPlaybackState) does not change that rule: it only
// answers what "Now playing" means when the URL carries no video id, and a cold
// "/" still lands on the Library. The last tests in here pin exactly that.
describe("App deep links", () => {
  beforeEach(() => {
    // testing-library truncates its failure DOM dump at 7000 chars, which
    // cuts off the rail's lower nav groups and makes a CI-only failure here
    // impossible to diagnose from the log.
    process.env.DEBUG_PRINT_LIMIT = "100000";
    vi.clearAllMocks();
    // Restate every mock this describe depends on rather than inheriting
    // whatever an earlier describe left behind — the paused-banner tests
    // overwrite downloadsStatus, and clearAllMocks only drops call history,
    // not implementations.
    vi.mocked(getMe).mockResolvedValue({ sub: "u1", email: "a@b.c" } as User);
    vi.mocked(listDownloads).mockResolvedValue([]);
    vi.mocked(downloadsStatus).mockResolvedValue({
      paused: false,
      low_disk: false,
      youtube_paused: false,
      youtube_pause_reason: "",
    });
    vi.mocked(countPending).mockResolvedValue(0);
    vi.mocked(cookieHealth).mockResolvedValue({
      status: "valid",
      present: true,
    });
    vi.mocked(streamDownloads).mockReturnValue(new Promise<void>(() => {}));
    // Default both video sources to empty so a test that overrides one does
    // not leak its fixture into the next (clearAllMocks keeps implementations).
    vi.mocked(listVideos).mockResolvedValue([]);
    vi.mocked(searchVideos).mockResolvedValue([]);
    vi.mocked(getPlaybackState).mockResolvedValue({ video_id: "" });
  });

  // Only the Player view renders a <video>; the SearchBar's "Search titles"
  // box is rendered only on the Library (App renders the bar at all only for
  // library/channels). Use those as unambiguous discriminators — the pages
  // carry no titles, and "Library"/"Now playing" always appear as rail labels.
  it("a cold /video/<id> deep link opens the Player on that video", async () => {
    window.history.replaceState(null, "", "/video/v1");
    render(<App />);
    await waitFor(() => expect(document.querySelector("video")).not.toBeNull());
    // A valid path is preserved verbatim — not rewritten by normalization.
    expect(window.location.pathname).toBe("/video/v1");
  });

  // The now-playing dock's whole lifecycle, at the level it actually lives at.
  // Each of these was a bug report: the dock followed you out of a page you
  // never played, and it followed you out of a video that had finished.
  describe("now-playing dock", () => {
    const dock = () => document.querySelector(".nowdock");
    const leaveToLibrary = async () => {
      fireEvent.click(screen.getByRole("button", { name: "Library" }));
      await screen.findByPlaceholderText("Search titles");
    };

    it("appears once the video has actually played", async () => {
      window.history.replaceState(null, "", "/video/v1");
      render(<App />);
      await waitFor(() =>
        expect(document.querySelector("video")).not.toBeNull(),
      );
      fireEvent.play(document.querySelector("video") as HTMLVideoElement);
      await leaveToLibrary();
      expect(dock()).not.toBeNull();
    });

    // The docked video is already loaded, so no loadedmetadata comes to apply
    // the moment: the click opened the page at the old position.
    it("jumps to a Search moment in the video it is playing", async () => {
      vi.mocked(searchVideos).mockResolvedValue([
        {
          video: mockVideo,
          matches: [
            {
              start_seconds: 560,
              snippet: "the equation itself",
              distance: 0,
              kind: "transcript",
            },
          ],
        },
      ]);
      window.history.replaceState(null, "", "/video/v1");
      render(<App />);
      await waitFor(() =>
        expect(document.querySelector("video")).not.toBeNull(),
      );
      const el = document.querySelector("video") as HTMLVideoElement;
      fireEvent.loadedMetadata(el);
      fireEvent.play(el);
      fireEvent.click(screen.getByRole("button", { name: "Search" }));
      fireEvent.click(await screen.findByRole("button", { name: "Find" }));
      fireEvent.change(screen.getByRole("textbox"), {
        target: { value: "equation" },
      });
      fireEvent.submit(screen.getByRole("search"));

      fireEvent.click(await screen.findByText("the equation itself"));

      await waitFor(() => expect(el.currentTime).toBeCloseTo(560, 0));
      expect(window.location.pathname).toBe("/video/v1");
    });

    it("lets go when the video runs out", async () => {
      window.history.replaceState(null, "", "/video/v1");
      render(<App />);
      await waitFor(() =>
        expect(document.querySelector("video")).not.toBeNull(),
      );
      const el = document.querySelector("video") as HTMLVideoElement;
      fireEvent.play(el);
      fireEvent.ended(el);
      await leaveToLibrary();
      expect(dock()).toBeNull();
    });
  });

  it("clicking a Library video opens the Player and pushes /video/<id>", async () => {
    vi.mocked(listVideos).mockResolvedValue([mockVideo]);
    render(<App />);

    // mockVideo is partially watched (resume > 0), so it sits under "In
    // progress", not the default "Unwatched" filter — switch to All to list it.
    fireEvent.click(await screen.findByRole("button", { name: /^All/ }));
    fireEvent.click(
      await screen.findByRole("button", {
        name: "Open The Trillion Dollar Equation",
      }),
    );

    await waitFor(() => expect(document.querySelector("video")).not.toBeNull());
    expect(window.location.pathname).toBe("/video/v1");
  });

  it("clicking a rail item pushes its URL", async () => {
    render(<App />);
    await screen.findByPlaceholderText("Search titles");

    fireEvent.click(screen.getByRole("button", { name: "Inbox" }));

    expect(await screen.findByText("Inbox is empty")).toBeInTheDocument();
    expect(window.location.pathname).toBe("/inbox");
  });

  it("a cold / stays on the Library even when a video is persisted as now playing", async () => {
    // The anti-hijack rule. The pointer is the rail's fallback, not a redirect:
    // opening peeq must not drop you into a video you happen to be part-way
    // through. This test is what protects that decision.
    vi.mocked(getPlaybackState).mockResolvedValue({ video_id: "v1" });
    render(<App />);
    await screen.findByPlaceholderText("Search titles");
    expect(document.querySelector("video")).toBeNull();
    expect(window.location.pathname).toBe("/");
  });

  it("the rail's Now playing opens the persisted video and pushes /video/<id>", async () => {
    vi.mocked(getPlaybackState).mockResolvedValue({ video_id: "v1" });
    vi.mocked(listVideos).mockResolvedValue([mockVideo]);
    render(<App />);
    await screen.findByPlaceholderText("Search titles");
    // Wait for the pointer to land before clicking: a passive effect having
    // been scheduled is not the same as it having run (React 19 defers them to
    // a macrotask), and clicking too early would test the empty-pointer path.
    await waitFor(() => expect(getPlaybackState).toHaveBeenCalled());

    fireEvent.click(screen.getByRole("button", { name: "Now playing" }));

    await waitFor(() => expect(document.querySelector("video")).not.toBeNull());
    // The URL has to name the video, or a refresh would lose what is on screen.
    expect(window.location.pathname).toBe("/video/v1");
  });

  it("re-reads the pointer on each Now playing click, so a cleared one is not reopened", async () => {
    // The pointer is server state other actions clear: marking the pointed-at
    // video watched from a Library card, or deleting it, clears it server-side.
    // Trusting the copy loaded at bootstrap would have this click reopen a
    // finished video at 0:00 — exactly what the clear rule exists to prevent.
    vi.mocked(getPlaybackState).mockResolvedValue({ video_id: "v1" });
    vi.mocked(listVideos).mockResolvedValue([mockVideo]);
    render(<App />);
    await screen.findByPlaceholderText("Search titles");
    await waitFor(() => expect(getPlaybackState).toHaveBeenCalled());

    // Something else clears it — another tab, or a Library card in this one.
    vi.mocked(getPlaybackState).mockResolvedValue({ video_id: "" });

    fireEvent.click(screen.getByRole("button", { name: "Now playing" }));

    expect(await screen.findByText(/Nothing playing/i)).toBeInTheDocument();
    // And the URL must not claim a video either.
    expect(window.location.pathname).toBe("/video");
  });

  // An inbox video's page shares the Player's URL — /video/<id> is the video's
  // page whether or not a file has arrived yet, deliberately, so that nothing
  // moves once it does (Inbox.tsx). These two pin the shell telling the cases
  // apart anyway: the rail must not announce "Now playing" over a video with no
  // file, and the fileless id must not become what "Now playing" means.
  //
  // Unless a test calls fileless() below, getVideo returns mockVideo for every
  // id, so the page these open is not literally without a file — what is being
  // pinned is the shell's handling of where the page was opened from, which is
  // the signal the fix keys on.
  async function openInboxSummary(items: PendingItem[] = [inboxItem]) {
    // Too narrow for the Inbox to show cards with the text under them, wide enough
    // for the rail: here a row opens the page.
    stubWidth(900);
    vi.mocked(listPendingApi).mockResolvedValue(items);
    render(<App />);
    await screen.findByPlaceholderText("Search titles");
    await waitFor(() => expect(getPlaybackState).toHaveBeenCalled());

    fireEvent.click(screen.getByRole("button", { name: /^Inbox/ }));
    fireEvent.click(
      await screen.findByRole("button", {
        name: /A video worth reading about/,
      }),
    );
    await waitFor(() => expect(window.location.pathname).toBe("/video/p1"));
  }

  it("keeps the rail on Inbox while an inbox video's summary is open", async () => {
    // The summary page is reached from the Inbox and nowhere else, so leaving
    // Inbox lit says where you are. Lighting "Now playing" instead said both
    // where you weren't and something untrue — there is no file to play.
    await openInboxSummary();

    expect(screen.getByRole("button", { name: /^Inbox/ })).toHaveAttribute(
      "aria-current",
      "page",
    );
    expect(
      screen.getByRole("button", { name: "Now playing" }),
    ).not.toHaveAttribute("aria-current");
  });

  it("does not let a read inbox summary become what Now playing means", async () => {
    // navigate() merges onto the current route, so videoId survives leaving the
    // Player — which is what lets "Now playing" return to your video after a
    // detour. A fileless inbox video landing in that memory used to shadow the
    // real pointer for the rest of the session: read one summary and every
    // later "Now playing" click reopened it instead of the video being watched.
    vi.mocked(getPlaybackState).mockResolvedValue({ video_id: "v1" });
    vi.mocked(listVideos).mockResolvedValue([mockVideo]);
    await openInboxSummary();

    // Leave for any other page, then ask for what is playing.
    fireEvent.click(screen.getByRole("button", { name: "Library" }));
    await screen.findByPlaceholderText("Search titles");
    fireEvent.click(screen.getByRole("button", { name: "Now playing" }));

    await waitFor(() => expect(window.location.pathname).toBe("/video/v1"));
  });

  it("re-derives the view from the URL on back/forward (popstate)", async () => {
    render(<App />);
    await screen.findByPlaceholderText("Search titles");

    // Navigate into Inbox — pushes /inbox.
    fireEvent.click(screen.getByRole("button", { name: "Inbox" }));
    await screen.findByText("Inbox is empty");
    expect(window.location.pathname).toBe("/inbox");

    // Simulate the browser Back button: the URL returns to the previous entry
    // and a popstate fires. jsdom's real history.back() is async and quirky,
    // so drive the listener directly — this is the exact contract useRoute's
    // popstate handler implements (re-parse window.location). Real
    // back/forward is covered by browser verification.
    window.history.replaceState(null, "", "/");
    window.dispatchEvent(new Event("popstate"));

    await screen.findByPlaceholderText("Search titles");
    expect(document.querySelector("video")).toBeNull();
  });
});

// Task 13: global YouTube-paused banner. youtube_paused takes precedence
// over the healthy default and offers a one-click Resume that calls the
// kill-switch endpoint and refetches status.
describe("App youtube-paused banner", () => {
  it("shows the YouTube-paused banner with a Resume action", async () => {
    vi.mocked(downloadsStatus).mockResolvedValue({
      paused: false,
      low_disk: false,
      youtube_paused: true,
      youtube_pause_reason: "",
    });
    vi.mocked(resumeYoutube).mockResolvedValue(undefined);
    render(<App />);
    const resume = await screen.findByRole("button", { name: /resume/i });
    fireEvent.click(resume);
    await waitFor(() => expect(resumeYoutube).toHaveBeenCalled());
  });
});

// Task 11: the channel page is a detail destination reached only by clicking
// a channel name (like the player is reached from a video card), never a
// rail item — this locks that in as a regression guard.
describe("App routing", () => {
  // Task 11/15: the channel page has no rail entry — it's reached only by
  // clicking a channel-name link. This drives the real flow (Channels list
  // -> click a channel name -> Channel page -> "All channels" back button)
  // to exercise App's openChannel/ViewSwitch wiring end to end, rather than
  // unit-testing those functions directly.
  it("clicking a channel name from Channels opens the Channel page, and the back button returns", async () => {
    const { listChannels, getChannel } = await import("./api/channels");
    vi.mocked(listChannels).mockReset();
    vi.mocked(listChannels).mockResolvedValue([
      {
        id: "UCa",
        name: "Uncanny Expeditions",
        handle: "@UncannyExpeditions",
        subscribed: true,
        autodownload: false,
        auto_summary: true,
        keep_reads: true,
        format_override: "",
        pending_count: 0,
        downloaded_count: 3,
        added: true,
        dormant: false,
      },
    ]);
    vi.mocked(getChannel).mockReset();
    vi.mocked(getChannel).mockResolvedValue({
      id: "UCa",
      name: "Uncanny Expeditions",
      handle: "@UncannyExpeditions",
      description: "",
      has_avatar: false,
      has_banner: false,
      verified: false,
      resolve_ok: true,
      gone: false,
      added: true,
      added_at: "2026-03-14 09:00:00",
      archived_count: 3,
      indexed_count: 0,
      runtime_seconds: 600,
      disk_bytes: 1024,
      newest_published_at: "2026-07-18T00:00:00Z",
      auto_summary: true,
      keep_reads: false,
      subscribed: true,
      autodownload: false,
      format_override: "",
      last_scanned_at: "2026-07-20 08:00:00",
      next_scan_at: "2026-07-20 14:00:00",
      pending_count: 0,
      subcategories: [],
      subcategories_manual: false,
    });

    render(<App />);
    await screen.findByPlaceholderText("Search titles");

    fireEvent.click(screen.getByRole("button", { name: "Channels" }));
    const channelLink = await screen.findByRole("button", {
      name: "Uncanny Expeditions",
    });
    fireEvent.click(channelLink);

    expect(
      await screen.findByRole("button", { name: /all channels/i }),
    ).toBeInTheDocument();
    await waitFor(() => expect(getChannel).toHaveBeenCalledWith("UCa"));

    fireEvent.click(screen.getByRole("button", { name: /all channels/i }));

    await waitFor(() => {
      expect(
        screen.queryByRole("button", { name: /all channels/i }),
      ).toBeNull();
    });
  });
});

// Queue + summaries wiring: App owns both lanes' data. A summary SSE event
// updates the in-flight set (and the live phase) without a reload, and the
// Queue page cancels a download through App's shared handler.
describe("App queue and summaries", () => {
  beforeEach(() => {
    vi.clearAllMocks();
    vi.mocked(getMe).mockResolvedValue({ sub: "u1", email: "a@b.c" } as User);
    vi.mocked(downloadsStatus).mockResolvedValue({
      paused: false,
      low_disk: false,
      youtube_paused: false,
      youtube_pause_reason: "",
    });
    vi.mocked(countPending).mockResolvedValue(0);
    vi.mocked(cookieHealth).mockResolvedValue({
      status: "valid",
      present: true,
    });
    vi.mocked(streamDownloads).mockReturnValue(new Promise<void>(() => {}));
    vi.mocked(listDownloads).mockResolvedValue([]);
    vi.mocked(listSummaries).mockResolvedValue([]);
    vi.mocked(cancelDownload).mockResolvedValue(undefined);
  });

  it("reflects a summary SSE event in the rail and on Activity", async () => {
    // The summarize worker publishes a "summary" phase event on the same SSE
    // stream as download progress; App must route it to the summaries lane.
    vi.mocked(streamDownloads).mockImplementation((onEvent) => {
      onEvent({
        event: "summary",
        data: { video_id: "s1", status: "running", phase: "summarizing" },
      });
      return new Promise<void>(() => {});
    });
    // The event triggers a re-list; return the now-active job.
    vi.mocked(listSummaries).mockResolvedValue([
      {
        id: 1,
        video_id: "s1",
        title: "A clip being summarized",
        channel_name: "Chan",
        state: "running",
      },
    ]);

    render(<App />);
    await screen.findByRole("button", { name: /Library/ });

    // The rail pill picks up the in-flight summary once the re-list settles.
    // A RUNNING summary lights it exactly as a running download would — the
    // gate is "something is moving", not "a download is moving".
    await waitFor(() => {
      expect(
        screen.getByRole("button", { name: /Activity/ }),
      ).toHaveTextContent("1");
    });

    // Activity shows the job with its live phase.
    fireEvent.click(screen.getByRole("button", { name: /Activity/ }));
    expect(
      await screen.findByText("A clip being summarized"),
    ).toBeInTheDocument();
    expect(screen.getByText("Summarizing, step 1 of 5")).toBeInTheDocument();
  });

  it("refreshes the Inbox count when an activity SSE event arrives", async () => {
    // A scan can surface new videos to decide while the user is on another
    // page. Without this refresh the rail keeps the count it loaded at
    // navigation time — and since the rail now greys Inbox out at 0, a stale
    // count claims there is nothing to decide when there is.
    vi.mocked(countPending).mockResolvedValue(0);
    vi.mocked(streamDownloads).mockImplementation((onEvent) => {
      // The next fetch is what the scan surfaced.
      vi.mocked(countPending).mockResolvedValue(2);
      onEvent({
        event: "activity",
        data: { id: 7, at: "2026-07-25 08:00:00", kind: "scan", outcome: "ok" },
      });
      return new Promise<void>(() => {});
    });

    render(<App />);
    await screen.findByRole("button", { name: /Library/ });

    await waitFor(() => {
      expect(screen.getByRole("button", { name: /Inbox/ })).toHaveTextContent(
        "2",
      );
    });
  });

  // Whatever Settings group was open last, the warning leads to the cookie.
  it("leads from the cookie warning to the cookie setting", async () => {
    vi.mocked(cookieHealth).mockResolvedValue({
      status: "stale",
      present: true,
    });
    render(<App />);
    fireEvent.click(await screen.findByRole("button", { name: "Settings" }));
    fireEvent.click(await screen.findByRole("button", { name: "Playback" }));
    fireEvent.click(
      screen.getByRole("button", { name: "YouTube cookie expired" }),
    );
    expect(screen.getByRole("button", { name: "YouTube" })).toHaveAttribute(
      "aria-pressed",
      "true",
    );
  });

  it("cancels a download from Activity", async () => {
    vi.mocked(listDownloads).mockResolvedValue([
      {
        job_id: 5,
        video_id: "v5",
        title: "Downloading clip",
        state: "running",
        priority: 10,
      } as Job,
    ]);

    render(<App />);
    await screen.findByRole("button", { name: /Library/ });

    fireEvent.click(screen.getByRole("button", { name: /Activity/ }));
    const cancel = await screen.findByRole("button", { name: /cancel/i });
    fireEvent.click(cancel);

    await waitFor(() => expect(cancelDownload).toHaveBeenCalledWith(5));
  });
});

// One rail above the breakpoint, the tab bar below it. Browsers that ran an
// older version still hold a stored rail width; it must not change anything.
describe("App navigation", () => {
  function setViewport(mobile: boolean) {
    vi.stubGlobal(
      "matchMedia",
      vi.fn().mockImplementation((query: string) => ({
        matches: mobile,
        media: query,
        addEventListener: vi.fn(),
        removeEventListener: vi.fn(),
      })),
    );
  }

  // Both stubs above are permanent until something puts them back: vitest is
  // configured with neither unstubGlobals nor restoreMocks, so without this a
  // describe appended after this one would render in a permanent phone
  // viewport against a fake storage and fail for a reason nowhere near itself.
  const ownStorage = Object.getOwnPropertyDescriptor(window, "localStorage");
  afterEach(() => {
    vi.unstubAllGlobals();
    if (ownStorage) Object.defineProperty(window, "localStorage", ownStorage);
    else delete (window as unknown as Record<string, unknown>).localStorage;
  });

  it.each(["0", "1"])(
    "draws the one rail whatever an older version stored (%s)",
    async (stored) => {
      setViewport(false);
      const store = stubStorage(stored);
      const { container } = render(<App />);
      await screen.findByRole("button", { name: "Library" });

      expect(container.querySelector(".app-shell")?.className).toBe(
        "app-shell",
      );
      expect(container.querySelector("aside")?.className).toBe("rail");
      expect(
        Array.from(
          container.querySelectorAll(".rail-nav-label"),
          (el) => el.textContent,
        ),
      ).toEqual([
        "Playing",
        "Library",
        "Channels",
        "Search",
        "Inbox",
        "Activity",
        "Settings",
        "Add",
      ]);
      expect(screen.queryByRole("button", { name: /sidebar/i })).toBeNull();
      expect(store.get("peeq.rail.collapsed")).toBe(stored);
    },
  );

  it("starts with the labels this browser hid, and brings them back", async () => {
    setViewport(false);
    const store = stubStorage();
    store.set("peeq.railLabels", "0");
    const { container } = render(<App />);
    const toggle = await screen.findByRole("button", { name: "Rail labels" });
    const shell = container.querySelector(".app-shell");

    expect(shell).toHaveClass("rail-compact");
    expect(container.querySelector(".rail-nav-label")).toBeNull();

    fireEvent.click(toggle);
    expect(shell).not.toHaveClass("rail-compact");
    expect(container.querySelector(".rail-nav-label")).not.toBeNull();
    expect(store.get("peeq.railLabels")).toBe("1");
  });

  it("gives a phone the tab bar in place of the rail", async () => {
    setViewport(true);
    stubStorage().set("peeq.railLabels", "0");
    const { container } = render(<App />);
    await screen.findByRole("button", { name: "More" });

    expect(container.querySelector(".app-shell")?.className).toBe("app-shell");
    expect(screen.queryByRole("button", { name: "Rail labels" })).toBeNull();
    expect(container.querySelector("aside.rail")).toBeNull();
    expect(screen.queryByRole("button", { name: /sidebar/i })).toBeNull();
  });
});

// The frame between first paint and /api/auth/me answering. It is the only
// thing the returning user ever saw of the sign-in screen, and the whole point
// of the hint is that they stop seeing it.
describe("App session check", () => {
  // getMe left hanging, so the checking frame is the render under test rather
  // than something a resolved promise races past.
  function hangingGetMe() {
    let answer: (u: User | null) => void = () => {};
    vi.mocked(getMe).mockReturnValue(
      new Promise<User | null>((resolve) => {
        answer = resolve;
      }),
    );
    return (u: User | null) => answer(u);
  }

  it("paints nothing while checking a browser that was signed in", async () => {
    stubStorage();
    window.localStorage.setItem("peeq.signedIn", "1");
    const answer = hangingGetMe();
    const { container } = render(<App />);

    expect(container.innerHTML).toBe("");

    // And the app arrives directly, with no sign-in screen in between.
    answer({ sub: "u1", email: "a@b.c" } as User);
    await screen.findByRole("button", { name: /Library/ });
  });

  it("remembers a signed-in check for the next reload", async () => {
    const store = stubStorage();
    vi.mocked(getMe).mockResolvedValue({ sub: "u1", email: "a@b.c" } as User);
    render(<App />);
    await screen.findByRole("button", { name: /Library/ });

    expect(store.get("peeq.signedIn")).toBe("1");
  });
});

describe("App inbox count", () => {
  beforeEach(() => {
    vi.mocked(getMe).mockResolvedValue({ sub: "u1", email: "a@b.c" } as User);
    // A stream that stays open and delivers nothing: an earlier suite's
    // stream fires an activity event on connect, which would count here.
    vi.mocked(streamDownloads).mockReturnValue(new Promise<void>(() => {}));
    // Call counts are the assertion here, so start each test from zero.
    vi.mocked(countPending).mockClear();
  });

  it("is read once on sign-in and not again on every navigation", async () => {
    render(<App />);
    await screen.findByRole("button", { name: /Library/ });
    await waitFor(() => expect(countPending).toHaveBeenCalledTimes(1));

    fireEvent.click(screen.getByRole("button", { name: /Channels/ }));
    fireEvent.click(screen.getByRole("button", { name: /Activity/ }));
    fireEvent.click(screen.getByRole("button", { name: /Library/ }));
    await screen.findByPlaceholderText("Search titles");
    expect(countPending).toHaveBeenCalledTimes(1);
  });
});

describe("App session expiry", () => {
  beforeEach(() => {
    // The session-check suite above leaves getMe rejecting; this one needs a
    // signed-in shell to expire.
    vi.mocked(getMe).mockResolvedValue({ sub: "u1", email: "a@b.c" } as User);
  });

  it("returns to the sign-in card when a request reports the session expired", async () => {
    render(<App />);
    await screen.findByRole("button", { name: /Activity/ });

    act(() => notifyAuthExpired());

    expect(
      await screen.findByRole("link", { name: "Log in" }),
    ).toBeInTheDocument();
    expect(screen.getByRole("alert")).toHaveTextContent(/session expired/i);
    expect(screen.queryByRole("button", { name: /Activity/ })).toBeNull();
  });
});
