import { describe, it, expect, vi, beforeEach } from "vitest";
import { render, screen, fireEvent, waitFor } from "@testing-library/react";
import { NewTab } from "./NewTab";
import type { ChannelDetail, PendingItem } from "../../api/types";

vi.mock("../../api/pending", () => ({
  listPending: vi.fn().mockResolvedValue([]),
  downloadPending: vi.fn(),
  ignorePending: vi.fn(),
}));
vi.mock("../../api/channels", () => ({
  scanChannel: vi.fn(),
}));

import { listPending, downloadPending, ignorePending } from "../../api/pending";

function makePending(overrides: Partial<PendingItem> = {}): PendingItem {
  return {
    video_id: "p1",
    channel_id: "UCa",
    channel_name: "Chan",
    title: "Pending upload",
    duration_seconds: 60,
    url: "https://youtube.com/watch?v=p1",
    published_at: "",
    discovered_at: "2026-07-24 08:00:00",
    summary_status: "",
    auto_summary: false,
    summary_gave_up: false,
    has_subtitles: false,
    ...overrides,
  };
}

function makeDetail(overrides: Partial<ChannelDetail> = {}): ChannelDetail {
  return {
    id: "UC1",
    name: "Veritasium",
    has_avatar: false,
    has_banner: false,
    verified: false,
    resolve_ok: true,
    gone: false,
    added: true,
    archived_count: 0,
    indexed_count: 0,
    runtime_seconds: 0,
    disk_bytes: 0,
    subscribed: true,
    auto_summary: true,
    keep_reads: false,
    autodownload: false,
    pending_count: 0,
    subcategories: [],
    subcategories_manual: false,
    ...overrides,
  };
}

describe("NewTab", () => {
  beforeEach(() => {
    vi.mocked(listPending).mockReset();
    vi.mocked(listPending).mockResolvedValue([]);
    // Reset, not cleared: the callback tests queue a rejection, and one a
    // test never consumed must not detonate in the next test that clicks.
    vi.mocked(downloadPending).mockReset();
    vi.mocked(downloadPending).mockResolvedValue(undefined);
    vi.mocked(ignorePending).mockReset();
    vi.mocked(ignorePending).mockResolvedValue(undefined);
  });

  it("hides Scan now and prompts to subscribe when tracked but not subscribed", async () => {
    // A tracked-but-unsubscribed channel still shows the New tab, but the scan
    // endpoint 400s without a subscription, so Scan now must not be offered.
    render(
      <NewTab
        detail={makeDetail({ subscribed: false })}
        onChanged={() => {}}
      />,
    );
    expect(
      await screen.findByText(/subscribe to this channel/i),
    ).toBeInTheDocument();
    expect(screen.queryByRole("button", { name: /scan now/i })).toBeNull();
  });

  it("loads each poster from peeq's pending endpoint, never from YouTube", async () => {
    // The browser must never contact a YouTube host: the poster comes from
    // /api/pending/{id}/thumbnail, which serves peeq's cached copy.
    vi.mocked(listPending).mockResolvedValue([
      makePending({ video_id: "p1", thumbnail_version: "42" }),
      makePending({ video_id: "p2", title: "Uncached poster" }),
    ]);
    const { container } = render(
      <NewTab detail={makeDetail()} onChanged={() => {}} />,
    );
    await screen.findByText("Uncached poster");
    const srcs = Array.from(container.querySelectorAll("img")).map((img) =>
      img.getAttribute("src"),
    );
    expect(srcs).toEqual([
      "/api/pending/p1/thumbnail?v=42",
      "/api/pending/p2/thumbnail",
    ]);
  });

  // A download queued from here has to reach the shell: Activity and its badge
  // only learn about a queued job from the queue re-list (a job the worker has
  // not started emits no progress), and the rail's Inbox count changes either
  // way. Without these callbacks a job queued while the worker is paused never
  // shows anywhere until something else refreshes the queue.
  describe("shell callbacks", () => {
    function pendingRow() {
      vi.mocked(listPending).mockResolvedValue([makePending()]);
    }

    it("Download tells the shell a job was queued and the inbox changed", async () => {
      pendingRow();
      vi.mocked(downloadPending).mockResolvedValue(undefined);
      const onQueued = vi.fn();
      const onPendingChanged = vi.fn();
      render(
        <NewTab
          detail={makeDetail()}
          onChanged={() => {}}
          onQueued={onQueued}
          onPendingChanged={onPendingChanged}
        />,
      );
      await screen.findByText("Pending upload");
      fireEvent.click(screen.getByRole("button", { name: /add/i }));
      await waitFor(() => expect(downloadPending).toHaveBeenCalledWith("p1"));
      await waitFor(() => expect(onQueued).toHaveBeenCalledTimes(1));
      expect(onPendingChanged).toHaveBeenCalledTimes(1);
    });

    it("a refused download tells the shell nothing", async () => {
      pendingRow();
      vi.mocked(downloadPending).mockRejectedValue(new Error("no cookie"));
      const onQueued = vi.fn();
      const onPendingChanged = vi.fn();
      render(
        <NewTab
          detail={makeDetail()}
          onChanged={() => {}}
          onQueued={onQueued}
          onPendingChanged={onPendingChanged}
        />,
      );
      await screen.findByText("Pending upload");
      fireEvent.click(screen.getByRole("button", { name: /add/i }));
      expect(await screen.findByText(/no cookie/)).toBeInTheDocument();
      expect(onQueued).not.toHaveBeenCalled();
      expect(onPendingChanged).not.toHaveBeenCalled();
    });
  });
});
