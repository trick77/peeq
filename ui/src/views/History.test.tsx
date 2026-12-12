import { describe, it, expect, vi, beforeEach } from "vitest";
import { render, screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { History } from "./History";
import type { ActivityEvent } from "../api/types";

vi.mock("../api", () => ({
  listActivity: vi.fn(),
}));

import { listActivity } from "../api";

function ev(overrides: Partial<ActivityEvent> = {}): ActivityEvent {
  return {
    id: 1,
    at: "2026-07-23 12:00:00",
    kind: "download",
    outcome: "ok",
    subject: "A clip",
    summary: "downloaded",
    ...overrides,
  };
}

// Anchored so it cannot match the "Downloads" filter chip, which contains "load".
const LOAD_MORE = /^Load \d+ more$/;

describe("History", () => {
  beforeEach(() => {
    vi.mocked(listActivity).mockReset();
    vi.mocked(listActivity).mockResolvedValue({
      events: [ev()],
      has_more: false,
      retained_max: 2000,
    });
  });

  it("live-appends a new event by id without a reload", async () => {
    const { rerender } = render(<History live={[]} />);
    await screen.findByText("A clip");
    rerender(<History live={[ev({ id: 99, subject: "Fresh one" })]} />);
    expect(await screen.findByText("Fresh one")).toBeInTheDocument();
    // The first fetch's row is still there — live events prepend, never replace.
    expect(screen.getByText("A clip")).toBeInTheDocument();
  });

  it("does not double a live event that the fetch also returned", async () => {
    render(<History live={[ev({ id: 1 })]} />);
    await waitFor(() => expect(screen.getAllByText("A clip")).toHaveLength(1));
  });

  // Keyset, not offset: paging back from the oldest id on screen means a live
  // event arriving mid-read can't shift the window and duplicate a row.
  it("pages back from the oldest row it holds", async () => {
    vi.mocked(listActivity).mockResolvedValueOnce({
      events: [ev({ id: 9, subject: "Newest" })],
      has_more: true,
      retained_max: 2000,
    });
    vi.mocked(listActivity).mockResolvedValueOnce({
      events: [ev({ id: 4, subject: "Older" })],
      has_more: false,
      retained_max: 2000,
    });
    const user = userEvent.setup();
    render(<History live={[]} />);
    await screen.findByText("Newest");
    await user.click(screen.getByRole("button", { name: LOAD_MORE }));
    expect(await screen.findByText("Older")).toBeInTheDocument();
    // Paged from the oldest id held, not from an offset.
    expect(vi.mocked(listActivity).mock.calls[1][0]).toBe(9);
    // Nothing older left, so the control retires rather than fetching nothing.
    expect(screen.queryByRole("button", { name: LOAD_MORE })).toBeNull();
    // The first page is still on screen — pages append, never replace.
    expect(screen.getByText("Newest")).toBeInTheDocument();
  });

  it("problems-only keeps failures and warnings, drops the healthy rows", async () => {
    vi.mocked(listActivity).mockResolvedValue({
      events: [
        ev({ id: 1, subject: "Fine one", outcome: "ok" }),
        ev({ id: 2, subject: "Broken one", outcome: "fail" }),
        ev({ id: 3, subject: "Iffy one", outcome: "warn" }),
      ],
      has_more: false,
      retained_max: 2000,
    });
    const user = userEvent.setup();
    render(<History live={[]} />);
    await screen.findByText("Fine one");
    await user.click(screen.getByRole("button", { name: /^Problems only\b/ }));
    expect(screen.queryByText("Fine one")).not.toBeInTheDocument();
    expect(screen.getByText("Broken one")).toBeInTheDocument();
    expect(screen.getByText("Iffy one")).toBeInTheDocument();
  });

  // Reads a chip's count off its own button, so the number is asserted where the
  // user reads it rather than by index into the row.
  function countOn(label: string): number {
    const chip = screen.getByRole("button", {
      name: new RegExp(`^${label}\\b`),
    });
    return Number(chip.querySelector(".n")?.textContent);
  }

  it("numbers every chip from the rows on the page", async () => {
    // Given: three kinds in the log, one of them a failure.
    vi.mocked(listActivity).mockResolvedValue({
      events: [
        ev({ id: 5, kind: "download", subject: "One" }),
        ev({ id: 4, kind: "download", outcome: "fail", subject: "Two" }),
        ev({ id: 3, kind: "scan", subject: "Three" }),
        ev({ id: 2, kind: "summary", subject: "Four" }),
      ],
      has_more: false,
      retained_max: 2000,
    });

    // When
    render(<History live={[]} />);
    await screen.findByText("Four");

    // Then: each chip counts what clicking it would show. "Problems only"
    // cuts across kinds, so the failed download is counted twice on purpose;
    // "All" is the row total, not the sum of the chips.
    expect(countOn("All")).toBe(4);
    expect(countOn("Downloads")).toBe(2);
    expect(countOn("Scans")).toBe(1);
    expect(countOn("Summaries")).toBe(1);
    expect(countOn("Cleanup")).toBe(0);
    expect(countOn("Problems only")).toBe(1);
  });

  it("links a channel-kind subject to its page", async () => {
    vi.mocked(listActivity).mockResolvedValue({
      events: [
        ev({ id: 5, kind: "scan", subject: "Veritasium", subject_id: "UCx" }),
      ],
      has_more: false,
      retained_max: 2000,
    });
    const onOpenChannel = vi.fn();
    const user = userEvent.setup();
    render(<History live={[]} onOpenChannel={onOpenChannel} />);
    await user.click(await screen.findByRole("button", { name: "Veritasium" }));
    expect(onOpenChannel).toHaveBeenCalledWith("UCx");
  });

  it("opens a downloaded video in the player from its name", async () => {
    vi.mocked(listActivity).mockResolvedValue({
      events: [ev({ id: 30, kind: "download", subject_id: "vid30" })],
      has_more: false,
      retained_max: 2000,
    });
    const onOpenVideo = vi.fn();
    const user = userEvent.setup();
    render(<History live={[]} onOpenVideo={onOpenVideo} />);
    await user.click(await screen.findByRole("button", { name: "A clip" }));
    expect(onOpenVideo).toHaveBeenCalledWith("vid30");
  });

  it("surfaces a load failure instead of an empty page", async () => {
    vi.mocked(listActivity).mockRejectedValue(new Error("boom"));
    render(<History live={[]} />);
    expect(await screen.findByText("boom")).toBeInTheDocument();
  });

  // A transient failure paging backwards used to render in place of the whole
  // page, throwing away the log already on screen.
  it("keeps the loaded log when paging backwards fails", async () => {
    vi.mocked(listActivity).mockResolvedValueOnce({
      events: [ev({ id: 9, subject: "Already here" })],
      has_more: true,
      retained_max: 2000,
    });
    vi.mocked(listActivity).mockRejectedValueOnce(new Error("network down"));
    const user = userEvent.setup();
    render(<History live={[]} />);
    await screen.findByText("Already here");
    await user.click(screen.getByRole("button", { name: LOAD_MORE }));
    expect(await screen.findByText("network down")).toBeInTheDocument();
    // The rows that did load are still there, and so is the retry.
    expect(screen.getByText("Already here")).toBeInTheDocument();
    expect(screen.getByRole("button", { name: LOAD_MORE })).toBeInTheDocument();
  });

  // The log is paginated, so the box has to be a SERVER query — a client filter
  // would search only the rows already paged in and answer "nothing" for
  // something the log plainly contains.
  describe("search", () => {
    it("sends the query to the server, debounced", async () => {
      const { rerender } = render(<History live={[]} search="" />);
      await screen.findByText("A clip");
      expect(listActivity).toHaveBeenLastCalledWith(undefined, 20, undefined);

      rerender(<History live={[]} search="veritasium" />);
      await waitFor(() =>
        expect(listActivity).toHaveBeenLastCalledWith(
          undefined,
          20,
          "veritasium",
        ),
      );
    });

    it("carries the query into the next page back", async () => {
      vi.mocked(listActivity).mockResolvedValue({
        events: [ev({ id: 40, subject: "A clip" })],
        has_more: true,
        retained_max: 2000,
      });
      const user = userEvent.setup();
      render(<History live={[]} search="clip" />);
      await screen.findByText("A clip");
      await waitFor(() =>
        expect(listActivity).toHaveBeenLastCalledWith(undefined, 20, "clip"),
      );
      await user.click(screen.getByRole("button", { name: LOAD_MORE }));
      expect(listActivity).toHaveBeenLastCalledWith(40, 20, "clip");
    });

    // A changed query REPLACES the rows. Keeping the previous query's — which
    // include every older page it had scrolled to — prepends them above the
    // fresh newest page, so old rows sit on top of new ones and a day the log
    // already had gets a second separator further down.
    it("drops the previous query's rows instead of stacking them on top", async () => {
      const user = userEvent.setup();
      // The filtered query: one old row, with more behind it.
      vi.mocked(listActivity).mockResolvedValue({
        events: [ev({ id: 4, at: "2026-07-20 09:00:00", subject: "Old clip" })],
        has_more: true,
        retained_max: 2000,
      });
      const { rerender } = render(<History live={[]} search="clip" />);
      await screen.findByText("Old clip");
      vi.mocked(listActivity).mockResolvedValue({
        events: [
          ev({ id: 3, at: "2026-07-20 08:00:00", subject: "Older clip" }),
        ],
        has_more: false,
        retained_max: 2000,
      });
      await user.click(screen.getByRole("button", { name: LOAD_MORE }));
      await screen.findByText("Older clip");

      // Box cleared: the newest page is a later day's rows, and the two old
      // ones are not part of this query's answer.
      vi.mocked(listActivity).mockResolvedValue({
        events: [ev({ id: 9, at: "2026-07-23 12:00:00", subject: "New one" })],
        has_more: true,
        retained_max: 2000,
      });
      rerender(<History live={[]} search="" />);
      await screen.findByText("New one");
      await waitFor(() => expect(screen.queryByText("Old clip")).toBeNull());
      expect(screen.queryByText("Older clip")).toBeNull();
      // One row, so one day separator — never a stale day above the newest.
      expect(document.querySelectorAll(".ag-daysep").length).toBe(1);
    });
  });
});
