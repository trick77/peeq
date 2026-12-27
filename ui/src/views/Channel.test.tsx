import { describe, it, expect, vi, beforeEach, afterEach } from "vitest";
import { act, render, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { Channel } from "./Channel";
import type { ChannelDetail, PendingItem } from "../api/types";

vi.mock("../api/channels", () => ({
  listChannels: vi.fn(),
  addChannel: vi.fn(),
  updateChannel: vi.fn(),
  subscribeChannel: vi.fn(),
  unsubscribeChannel: vi.fn(),
  deleteChannel: vi.fn(),
  getChannel: vi.fn(),
  scanChannel: vi.fn(),
  refreshChannel: vi.fn(),
  getKeepReadsImpact: vi.fn(),
  getChannelStorage: vi.fn(() => new Promise(() => {})),
  channelAvatarUrl: (id: string) => `/api/channels/${id}/avatar`,
  channelBannerUrl: (id: string) => `/api/channels/${id}/banner`,
}));
vi.mock("../api/videos", () => ({
  listVideos: vi.fn(),
  thumbnailUrl: (id: string) => `/t/${id}`,
  pendingThumbnailUrl: (id: string) => `/p/${id}`,
  setFavorite: vi.fn(),
  setWatched: vi.fn(),
}));
vi.mock("../api/pending", () => ({
  listPending: vi.fn(),
  downloadPending: vi.fn(),
  ignorePending: vi.fn(),
}));
// ArchiveTab pulls getSettings from the barrel ("../../api" from
// views/channel/, i.e. "../api" from here). Left unmocked, the real
// settings.ts module fires a genuine fetch that fails under jsdom, which
// silently exercised only the .catch() fallback — never the success path
// that sets retentionDays from the response.
vi.mock("../api/settings", () => ({ getSettings: vi.fn() }));

import {
  getChannel,
  scanChannel,
  updateChannel,
  deleteChannel,
  refreshChannel,
  getKeepReadsImpact,
} from "../api/channels";
import { listVideos, setFavorite, setWatched } from "../api/videos";
import { listPending, downloadPending, ignorePending } from "../api/pending";
import { getSettings } from "../api/settings";
import { resetSettingsStoreForTests } from "../settingsStore";
import { formatStamp } from "../format";
import type { Settings, Video } from "../api/types";

function settings(overrides: Partial<Settings> = {}): Settings {
  return {
    cookie_status: "valid",
    format_preset: "",
    format_custom: "",
    limit_rate: "",
    throttle_base_seconds: 0,
    retention_days: 14,
    min_free_gb: 0,
    min_video_duration_seconds: 0,
    subtitles_default: false,
    direct_stream_enabled: false,
    ytdlp_ip_family: "",
    ytdlp_version: "",
    youtube_paused: false,
    youtube_pause_reason: "",
    ...overrides,
  };
}

// archiveVideo — a minimal, valid Video row for the Archive tab's grid,
// mirroring Library.test.tsx's baseVideo/categoryVideo helpers.
function archiveVideo(overrides: Partial<Video> = {}): Video {
  return {
    id: "v1",
    url: "https://youtu.be/v1",
    title: "A Test Video",
    channel_id: "UCa",
    channel_name: "Uncanny Expeditions",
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

// sqlUTC formats an instant the way the backend stores one ("2026-07-25
// 06:11:14", UTC, no zone suffix). next_scan_at has to be RELATIVE to now: the
// UI derives "scan queued" from whether that instant has passed, so a hardcoded
// date would silently flip the default state the moment it went stale.
function sqlUTC(offsetMs: number): string {
  return new Date(Date.now() + offsetMs)
    .toISOString()
    .slice(0, 19)
    .replace("T", " ");
}

function detail(overrides: Partial<ChannelDetail> = {}): ChannelDetail {
  return {
    id: "UCa",
    name: "Uncanny Expeditions",
    handle: "@UncannyExpeditions",
    description: "Field documentaries.",
    has_avatar: true,
    has_banner: true,
    subscribers: 7240000,
    verified: true,
    resolved_at: "2026-07-21 06:00:00",
    resolve_ok: true,
    gone: false,
    added: true,
    added_at: "2026-03-14 09:00:00",
    archived_count: 142,
    indexed_count: 0,
    runtime_seconds: 219600,
    disk_bytes: 40802189312,
    newest_published_at: "2026-07-18T00:00:00Z",
    subscribed: true,
    auto_summary: true,
    keep_reads: false,
    autodownload: true,
    format_override: "",
    last_scanned_at: "2026-07-20 08:00:00",
    next_scan_at: sqlUTC(6 * 3600 * 1000), // due in 6h → not queued
    pending_count: 7,
    subcategories: [],
    subcategories_manual: false,
    ...overrides,
  };
}

const pendingItem: PendingItem = {
  video_id: "p1",
  channel_id: "UCa",
  channel_name: "Uncanny Expeditions",
  title: "A new upload",
  duration_seconds: 300,
  url: "https://youtu.be/p1",
  discovered_at: "2026-07-21 09:00:00",
  summary_status: "",
  auto_summary: false,
  summary_gave_up: false,
  has_subtitles: false,
};

describe("Channel", () => {
  beforeEach(() => {
    vi.mocked(getChannel).mockReset();
    vi.mocked(listVideos).mockReset();
    vi.mocked(listPending).mockReset();
    vi.mocked(getChannel).mockResolvedValue(detail());
    vi.mocked(listVideos).mockResolvedValue([]);
    vi.mocked(listPending).mockResolvedValue([]);
    vi.mocked(scanChannel).mockReset();
    vi.mocked(scanChannel).mockResolvedValue({ status: "scheduled" });
    vi.mocked(setFavorite).mockReset();
    vi.mocked(setFavorite).mockResolvedValue(true);
    vi.mocked(setWatched).mockReset();
    vi.mocked(setWatched).mockResolvedValue({
      watched: true,
      state_version: 2,
    });
    vi.mocked(updateChannel).mockReset();
    vi.mocked(getKeepReadsImpact).mockReset();
    vi.mocked(updateChannel).mockResolvedValue({
      id: "UCa",
      autodownload: false,
      format_override: "",
    });
    vi.mocked(deleteChannel).mockReset();
    vi.mocked(deleteChannel).mockResolvedValue(undefined);
    vi.mocked(downloadPending).mockReset();
    vi.mocked(downloadPending).mockResolvedValue(undefined);
    vi.mocked(ignorePending).mockReset();
    vi.mocked(ignorePending).mockResolvedValue(undefined);
    resetSettingsStoreForTests();
    vi.mocked(getSettings).mockReset();
    vi.mocked(getSettings).mockResolvedValue(settings());
  });

  it("shows the channel name and its header stats", async () => {
    const { container } = render(
      <Channel channelId="UCa" onOpenVideo={() => {}} onBack={() => {}} />,
    );
    await screen.findByText("Uncanny Expeditions");
    const stats = container.querySelector(".chan-stats") as HTMLElement;
    expect(within(stats).getByText("142")).toBeInTheDocument();
    expect(within(stats).getByText(/61 h/)).toBeInTheDocument();
    expect(within(stats).getByText(/38(\.\d+)? GB/)).toBeInTheDocument();
  });

  it("counts the Archive and New tabs, and not Settings", async () => {
    render(
      <Channel channelId="UCa" onOpenVideo={() => {}} onBack={() => {}} />,
    );
    await screen.findByText("Uncanny Expeditions");
    const countIn = (name: RegExp) =>
      screen.getByRole("tab", { name }).querySelector(".labelcount");
    expect(countIn(/archive/i)?.textContent).toBe("142");
    expect(countIn(/new/i)?.textContent).toBe("7");
    expect(countIn(/settings/i)).toBeNull();
  });

  it("a channel that has not been added hides the New and Settings tabs", async () => {
    vi.mocked(getChannel).mockResolvedValue(
      detail({ added: false, subscribed: false, pending_count: 0 }),
    );
    render(
      <Channel channelId="UCa" onOpenVideo={() => {}} onBack={() => {}} />,
    );
    await screen.findByText("Uncanny Expeditions");

    expect(screen.getByRole("tab", { name: /archive/i })).toBeInTheDocument();
    expect(screen.queryByRole("tab", { name: /new/i })).toBeNull();
    expect(screen.queryByRole("tab", { name: /settings/i })).toBeNull();
    expect(
      screen.getByRole("button", { name: /add this channel/i }),
    ).toBeInTheDocument();
  });

  it("hands the New tab's queued download on to the shell", async () => {
    const user = userEvent.setup();
    vi.mocked(listPending).mockResolvedValue([
      {
        video_id: "p1",
        channel_id: "UCa",
        channel_name: "Uncanny Expeditions",
        title: "Pending upload",
        duration_seconds: 60,
        url: "https://youtube.com/watch?v=p1",
        published_at: "",
        discovered_at: "2026-07-24 08:00:00",
        summary_status: "",
        auto_summary: false,
        summary_gave_up: false,
        has_subtitles: false,
      },
    ]);
    const onQueued = vi.fn();
    const onPendingChanged = vi.fn();
    render(
      <Channel
        channelId="UCa"
        onOpenVideo={() => {}}
        onBack={() => {}}
        onQueued={onQueued}
        onPendingChanged={onPendingChanged}
      />,
    );
    await screen.findByText("Uncanny Expeditions");
    await user.click(screen.getByRole("tab", { name: /new/i }));
    await screen.findByText("Pending upload");
    await user.click(screen.getByRole("button", { name: /add/i }));
    await waitFor(() => expect(onQueued).toHaveBeenCalledTimes(1));
    expect(onPendingChanged).toHaveBeenCalledTimes(1);
  });

  it("the archive tab loads only this channel's videos", async () => {
    render(
      <Channel channelId="UCa" onOpenVideo={() => {}} onBack={() => {}} />,
    );
    await screen.findByText("Uncanny Expeditions");
    await waitFor(() => {
      expect(listVideos).toHaveBeenCalledWith(
        expect.objectContaining({ channel: "UCa" }),
      );
    });
  });

  it("a blocked scan shows the reason rather than reporting success", async () => {
    const user = userEvent.setup();
    vi.mocked(scanChannel).mockResolvedValue({
      status: "blocked",
      reason:
        "Your YouTube cookie needs refreshing before Peeq can scan this channel.",
    });
    render(
      <Channel channelId="UCa" onOpenVideo={() => {}} onBack={() => {}} />,
    );
    await screen.findByText("Uncanny Expeditions");
    await user.click(screen.getByRole("tab", { name: /new/i }));

    await user.click(await screen.findByRole("button", { name: /scan now/i }));

    expect(
      await screen.findByText(/cookie needs refreshing/i),
    ).toBeInTheDocument();
  });

  it("clicking a card's favorite button on the Archive tab calls setFavorite and updates optimistically", async () => {
    const user = userEvent.setup();
    vi.mocked(listVideos).mockResolvedValue([
      archiveVideo({ id: "v1", favorite: false }),
    ]);

    render(
      <Channel channelId="UCa" onOpenVideo={() => {}} onBack={() => {}} />,
    );
    await screen.findByText("Uncanny Expeditions");
    await screen.findByText("A Test Video");

    const favoriteButton = screen.getByRole("button", {
      name: "Add to favorites",
    });
    await user.click(favoriteButton);

    await waitFor(() => {
      expect(setFavorite).toHaveBeenCalledWith("v1", true);
    });
    expect(
      await screen.findByRole("button", { name: "Remove from favorites" }),
    ).toBeInTheDocument();
  });

  it("toggling auto-add saves it", async () => {
    const user = userEvent.setup();
    render(
      <Channel channelId="UCa" onOpenVideo={() => {}} onBack={() => {}} />,
    );
    await screen.findByText("Uncanny Expeditions");
    await user.click(screen.getByRole("tab", { name: /settings/i }));

    await user.click(
      await screen.findByLabelText(/add new videos automatically/i),
    );

    await waitFor(() => {
      expect(updateChannel).toHaveBeenCalledWith("UCa", {
        autodownload: false,
      });
    });
  });

  it("an error loading the channel is shown instead of a blank page", async () => {
    vi.mocked(getChannel).mockReset();
    vi.mocked(getChannel).mockRejectedValue(
      new Error("failed to load channel"),
    );
    render(
      <Channel channelId="UCa" onOpenVideo={() => {}} onBack={() => {}} />,
    );
    expect(
      await screen.findByText("failed to load channel"),
    ).toBeInTheDocument();
  });

  it("subscribing from the header calls subscribeChannel and reloads", async () => {
    const user = userEvent.setup();
    vi.mocked(getChannel).mockResolvedValue(detail({ subscribed: false }));
    const { subscribeChannel } = await import("../api/channels");
    vi.mocked(subscribeChannel).mockReset();
    vi.mocked(subscribeChannel).mockResolvedValue({ status: "subscribed" });
    render(
      <Channel channelId="UCa" onOpenVideo={() => {}} onBack={() => {}} />,
    );
    await screen.findByText("Uncanny Expeditions");

    await user.click(screen.getByRole("button", { name: /^subscribe$/i }));

    await waitFor(() => expect(subscribeChannel).toHaveBeenCalledWith("UCa"));
    await waitFor(() => expect(getChannel).toHaveBeenCalledTimes(2));
  });

  it("the Add button calls addChannel and reloads the channel as added", async () => {
    const user = userEvent.setup();
    vi.mocked(getChannel).mockResolvedValue(
      detail({ added: false, subscribed: false, pending_count: 0 }),
    );
    const { addChannel } = await import("../api/channels");
    vi.mocked(addChannel).mockReset();
    vi.mocked(addChannel).mockResolvedValue({
      id: "UCa",
      name: "Uncanny Expeditions",
      subscribed: false,
    });
    render(
      <Channel channelId="UCa" onOpenVideo={() => {}} onBack={() => {}} />,
    );
    await screen.findByText("Uncanny Expeditions");

    await user.click(screen.getByRole("button", { name: /add this channel/i }));

    await waitFor(() => {
      expect(addChannel).toHaveBeenCalledWith(
        "https://www.youtube.com/channel/UCa",
        false,
      );
    });
    await waitFor(() => expect(getChannel).toHaveBeenCalledTimes(2));
  });

  it("clicking a card's watched button on the Archive tab calls setWatched and updates optimistically", async () => {
    const user = userEvent.setup();
    vi.mocked(listVideos).mockResolvedValue([
      archiveVideo({ id: "v1", watched: false }),
    ]);

    render(
      <Channel channelId="UCa" onOpenVideo={() => {}} onBack={() => {}} />,
    );
    await screen.findByText("Uncanny Expeditions");
    await screen.findByText("A Test Video");

    await user.click(screen.getByRole("button", { name: "Mark watched" }));

    await waitFor(() => expect(setWatched).toHaveBeenCalledWith("v1", true));
    expect(
      await screen.findByRole("button", { name: "Mark unwatched" }),
    ).toBeInTheDocument();
  });

  it("reverts the optimistic favorite flip on the Archive tab when setFavorite fails", async () => {
    const user = userEvent.setup();
    vi.mocked(listVideos).mockResolvedValue([
      archiveVideo({ id: "v1", favorite: false }),
    ]);
    vi.mocked(setFavorite).mockRejectedValue(new Error("save failed"));

    render(
      <Channel channelId="UCa" onOpenVideo={() => {}} onBack={() => {}} />,
    );
    await screen.findByText("Uncanny Expeditions");
    await screen.findByText("A Test Video");

    await user.click(screen.getByRole("button", { name: "Add to favorites" }));

    // The request rejects synchronously (mockRejectedValue), so by the time
    // we can observe DOM state the optimistic flip has already been reverted
    // — assert the settled state, not the fleeting intermediate one.
    await waitFor(() => {
      expect(
        screen.getByRole("button", { name: "Add to favorites" }),
      ).toBeInTheDocument();
    });
    expect(await screen.findByText("save failed")).toBeInTheDocument();
  });

  it("typing in the Archive tab's search box refetches with the query", async () => {
    const user = userEvent.setup();
    vi.mocked(listVideos).mockResolvedValue([]);
    render(
      <Channel channelId="UCa" onOpenVideo={() => {}} onBack={() => {}} />,
    );
    await screen.findByText("Uncanny Expeditions");

    await user.type(screen.getByLabelText("Search this channel"), "abyss");

    await waitFor(() => {
      expect(listVideos).toHaveBeenCalledWith(
        expect.objectContaining({ channel: "UCa", q: "abyss" }),
      );
    });
    expect(screen.getByText("No videos match.")).toBeInTheDocument();
  });

  it("adding a pending item on the New tab calls downloadPending and removes it from the list", async () => {
    const user = userEvent.setup();
    vi.mocked(listPending).mockResolvedValue([pendingItem]);
    render(
      <Channel channelId="UCa" onOpenVideo={() => {}} onBack={() => {}} />,
    );
    await screen.findByText("Uncanny Expeditions");
    await user.click(screen.getByRole("tab", { name: /new/i }));
    await screen.findByText("A new upload");

    await user.click(screen.getByRole("button", { name: /^add$/i }));

    await waitFor(() => expect(downloadPending).toHaveBeenCalledWith("p1"));
    await waitFor(() =>
      expect(screen.queryByText("A new upload")).not.toBeInTheDocument(),
    );
  });

  it("ignoring a pending item on the New tab calls ignorePending and removes it from the list", async () => {
    const user = userEvent.setup();
    vi.mocked(listPending).mockResolvedValue([pendingItem]);
    render(
      <Channel channelId="UCa" onOpenVideo={() => {}} onBack={() => {}} />,
    );
    await screen.findByText("Uncanny Expeditions");
    await user.click(screen.getByRole("tab", { name: /new/i }));
    await screen.findByText("A new upload");

    await user.click(screen.getByRole("button", { name: /ignore/i }));

    await waitFor(() => expect(ignorePending).toHaveBeenCalledWith("p1"));
    await waitFor(() =>
      expect(screen.queryByText("A new upload")).not.toBeInTheDocument(),
    );
  });

  it("confirming delete in the dialog calls deleteChannel and navigates back", async () => {
    const user = userEvent.setup();
    const onBack = vi.fn();
    render(<Channel channelId="UCa" onOpenVideo={() => {}} onBack={onBack} />);
    await screen.findByText("Uncanny Expeditions");
    await user.click(screen.getByRole("tab", { name: /settings/i }));

    await user.click(
      await screen.findByRole("button", {
        name: /delete channel and its 142 videos/i,
      }),
    );
    const dialog = await screen.findByRole("dialog");
    await user.click(
      within(dialog).getByRole("button", { name: /^delete channel$/i }),
    );

    await waitFor(() => expect(deleteChannel).toHaveBeenCalledWith("UCa"));
    await waitFor(() => expect(onBack).toHaveBeenCalled());
  });

  it("a failed delete shows the error and does not navigate back", async () => {
    const user = userEvent.setup();
    const onBack = vi.fn();
    vi.mocked(deleteChannel).mockRejectedValue(
      new Error("failed to delete channel"),
    );
    render(<Channel channelId="UCa" onOpenVideo={() => {}} onBack={onBack} />);
    await screen.findByText("Uncanny Expeditions");
    await user.click(screen.getByRole("tab", { name: /settings/i }));

    await user.click(
      await screen.findByRole("button", {
        name: /delete channel and its 142 videos/i,
      }),
    );
    const dialog = await screen.findByRole("dialog");
    await user.click(
      within(dialog).getByRole("button", { name: /^delete channel$/i }),
    );

    expect(
      await screen.findByText("failed to delete channel"),
    ).toBeInTheDocument();
    expect(onBack).not.toHaveBeenCalled();
  });

  it("picking a preset for the format override saves its id", async () => {
    const user = userEvent.setup();
    render(
      <Channel channelId="UCa" onOpenVideo={() => {}} onBack={() => {}} />,
    );
    await screen.findByText("Uncanny Expeditions");
    await user.click(screen.getByRole("tab", { name: /settings/i }));
    await user.click(
      await screen.findByRole("button", { name: /format override/i }),
    );
    await user.click(
      screen.getByRole("menuitemradio", { name: /Apple VP9 4K/ }),
    );

    // The id, not the 100-character selector it stands for — the worker
    // resolves it through ytdlp.Presets.
    await waitFor(() => {
      expect(updateChannel).toHaveBeenCalledWith("UCa", {
        format_override: "apple-vp9-4k",
      });
    });
  });

  // A channel configured before the picker existed holds a hand-typed yt-dlp
  // selector. Opening its Settings tab must not quietly rewrite it — that
  // would change what the channel downloads without anyone asking.
  it("shows a legacy raw format override without rewriting it", async () => {
    const user = userEvent.setup();
    vi.mocked(getChannel).mockResolvedValue(
      detail({ format_override: "bestvideo[height<=1440]+bestaudio" }),
    );
    render(
      <Channel channelId="UCa" onOpenVideo={() => {}} onBack={() => {}} />,
    );
    await screen.findByText("Uncanny Expeditions");
    await user.click(screen.getByRole("tab", { name: /settings/i }));

    expect(
      await screen.findByRole("button", {
        name: /bestvideo\[height<=1440\]\+bestaudio/,
      }),
    ).toBeInTheDocument();
    expect(updateChannel).not.toHaveBeenCalled();
  });

  it("turning keep in Search on saves at once, without a dialog", async () => {
    const user = userEvent.setup();
    render(
      <Channel channelId="UCa" onOpenVideo={() => {}} onBack={() => {}} />,
    );
    await screen.findByText("Uncanny Expeditions");
    await user.click(screen.getByRole("tab", { name: /settings/i }));

    const box = await screen.findByLabelText(
      /keep in search after the file is gone/i,
    );
    expect(box).not.toBeChecked();
    await user.click(box);

    expect(updateChannel).toHaveBeenCalledWith("UCa", { keep_reads: true });
    expect(getKeepReadsImpact).not.toHaveBeenCalled();
    expect(screen.queryByRole("dialog")).not.toBeInTheDocument();
  });

  it("turning keep in Search off asks first, with the counts", async () => {
    vi.mocked(getChannel).mockResolvedValue(detail({ keep_reads: true }));
    vi.mocked(getKeepReadsImpact).mockResolvedValue({
      deleted: 37,
      ignored: 112,
      inbox: 4,
    });
    const user = userEvent.setup();
    render(
      <Channel channelId="UCa" onOpenVideo={() => {}} onBack={() => {}} />,
    );
    await screen.findByText("Uncanny Expeditions");
    await user.click(screen.getByRole("tab", { name: /settings/i }));
    await user.click(
      await screen.findByLabelText(/keep in search after the file is gone/i),
    );

    const dialog = await screen.findByRole("dialog");
    expect(dialog).toHaveTextContent(/37 deleted and 112 ignored videos/i);
    expect(dialog).toHaveTextContent(/can't be undone/i);
    expect(updateChannel).not.toHaveBeenCalled();

    await user.click(
      within(dialog).getByRole("button", { name: /remove 149 videos/i }),
    );
    expect(updateChannel).toHaveBeenCalledWith("UCa", { keep_reads: false });
  });

  it("the New tab parks the button at Queued once a check is waiting", async () => {
    // Queued is derived from the server's schedule, not from having just
    // clicked — so a reload (or a second tab) shows the same thing.
    const user = userEvent.setup();
    vi.mocked(getChannel).mockResolvedValue(
      detail({ next_scan_at: sqlUTC(-60 * 1000) }), // due a minute ago
    );
    vi.mocked(listPending).mockResolvedValue([]);
    render(
      <Channel channelId="UCa" onOpenVideo={() => {}} onBack={() => {}} />,
    );
    await screen.findByText("Uncanny Expeditions");

    await user.click(screen.getByRole("tab", { name: /new/i }));

    expect(await screen.findByText(/scan queued/i)).toBeInTheDocument();
    // Still clickable: an overdue schedule also describes a channel the scan
    // loop cannot reach (dead cookie, kill-switch), and disabling would strand
    // the user on "Queued" with no way to learn why.
    const btn = screen.getByRole("button", { name: /queued/i });
    expect(btn).toBeEnabled();
    expect(
      screen.queryByRole("button", { name: /scan now/i }),
    ).not.toBeInTheDocument();
  });

  it("refetches the channel when a scan for it lands over SSE", async () => {
    // "Scan now" is asynchronous: without this the button would sit at Queued
    // until the user reloaded by hand.
    const { rerender } = render(
      <Channel
        channelId="UCa"
        onOpenVideo={() => {}}
        onBack={() => {}}
        live={[]}
      />,
    );
    await screen.findByText("Uncanny Expeditions");
    const before = vi.mocked(getChannel).mock.calls.length;

    rerender(
      <Channel
        channelId="UCa"
        onOpenVideo={() => {}}
        onBack={() => {}}
        live={[
          {
            id: 1,
            at: "2026-07-25 06:12:00",
            kind: "scan",
            outcome: "ok",
            subject_id: "UCa",
            subject: "Uncanny Expeditions",
            summary: "checked on request",
            detail: "nothing new",
          },
        ]}
      />,
    );

    await waitFor(() => {
      expect(vi.mocked(getChannel).mock.calls.length).toBeGreaterThan(before);
    });
  });
});

describe("Channel YouTube metadata", () => {
  beforeEach(() => {
    vi.mocked(getChannel).mockReset();
    vi.mocked(listVideos).mockReset();
    vi.mocked(listPending).mockReset();
    resetSettingsStoreForTests();
    vi.mocked(getSettings).mockReset();
    vi.mocked(listVideos).mockResolvedValue([]);
    vi.mocked(listPending).mockResolvedValue([]);
    vi.mocked(getSettings).mockResolvedValue(settings());
  });

  // The stuck channel: resolved_at is stamped (so peeq will never retry on
  // its own) but the attempt failed, which is why the header has no artwork.
  // Saying "Last metadata refresh <date>" here would be a confident lie.
  it("reports a failed refresh instead of claiming the metadata is current", async () => {
    vi.mocked(getChannel).mockResolvedValue(
      detail({
        description: "",
        has_avatar: false,
        has_banner: false,
        subscribers: undefined,
        verified: false,
        resolve_ok: false,
      }),
    );
    render(
      <Channel channelId="UCa" onOpenVideo={() => {}} onBack={() => {}} />,
    );

    await screen.findByText("Uncanny Expeditions");
    expect(
      screen.getByText(
        `Metadata refresh failed ${formatStamp("2026-07-21 06:00:00")}`,
      ),
    ).toBeInTheDocument();
    expect(
      screen.queryByText(/^Last metadata refresh /),
    ).not.toBeInTheDocument();
    // A stuck metadata refresh does not stop the daily scan, and this is the
    // reading where someone is most likely to fear it has. The scan date stays.
    expect(
      screen.getByText(
        `Last channel scan ${formatStamp("2026-07-20 08:00:00")}`,
      ),
    ).toBeInTheDocument();
    expect(screen.queryByText("Active on YouTube")).not.toBeInTheDocument();
    // An unknown count is a dash, never a number.
    expect(screen.getByText("—")).toBeInTheDocument();
  });

  // The manual Refresh button re-reads metadata on demand — the only way out
  // of the "tried once, failed, never again" dead end for an unsubscribed
  // channel, which the weekly auto-refresh never covers (#106).
  it("re-reads metadata when the Refresh button is clicked", async () => {
    vi.mocked(getChannel).mockResolvedValue(detail({ resolve_ok: false }));
    vi.mocked(refreshChannel).mockResolvedValue({ status: "ok" });
    render(
      <Channel channelId="UCa" onOpenVideo={() => {}} onBack={() => {}} />,
    );

    await screen.findByText("Uncanny Expeditions");
    const before = vi.mocked(getChannel).mock.calls.length;

    await userEvent.click(screen.getByRole("button", { name: /refresh/i }));

    await waitFor(() => expect(refreshChannel).toHaveBeenCalledWith("UCa"));
    // Success triggers a reload — getChannel is called again to repaint.
    await waitFor(() =>
      expect(vi.mocked(getChannel).mock.calls.length).toBeGreaterThan(before),
    );
  });
});

describe("Channel description", () => {
  afterEach(() => vi.unstubAllGlobals());

  // Hiding the rail's labels changes the column's width without a window
  // resize, so the element itself has to be watched.
  it("offers More once its own box gets too narrow", async () => {
    const watched = new Map<Element, () => void>();
    vi.stubGlobal(
      "ResizeObserver",
      class {
        constructor(private readonly notify: () => void) {}
        observe(el: Element) {
          watched.set(el, this.notify);
        }
        unobserve() {}
        disconnect() {}
      },
    );
    vi.mocked(getChannel).mockResolvedValue(detail());
    render(
      <Channel channelId="UCa" onOpenVideo={() => {}} onBack={() => {}} />,
    );
    const desc = await screen.findByText("Field documentaries.");
    expect(screen.queryByRole("button", { name: "More" })).toBeNull();

    Object.defineProperty(desc, "scrollHeight", { value: 120 });
    Object.defineProperty(desc, "clientHeight", { value: 100 });
    act(() => watched.get(desc)?.());
    expect(screen.getByRole("button", { name: "More" })).toBeInTheDocument();
  });
});
