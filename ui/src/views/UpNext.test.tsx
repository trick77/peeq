import { describe, it, expect, vi, beforeEach } from "vitest";
import { render, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { UpNext } from "./UpNext";
import { publishProgress, resetProgressForTests } from "../shell/progressStore";
import type { Job, SummaryJob } from "../api/types";

vi.mock("../api", () => ({
  listUpcoming: vi.fn(),
  listFailedSummaries: vi.fn(),
  retryFailedSummaries: vi.fn(),
  skipScheduledScan: vi.fn(),
  skipScheduledMeta: vi.fn(),
}));

import {
  listFailedSummaries,
  listUpcoming,
  retryFailedSummaries,
  skipScheduledScan,
} from "../api";

function job(overrides: Partial<Job> = {}): Job {
  return {
    job_id: 1,
    video_id: "v1",
    state: "running",
    priority: 0,
    attempts: 0,
    ...overrides,
  } as Job;
}

function summary(overrides: Partial<SummaryJob> = {}): SummaryJob {
  return {
    id: 1,
    video_id: "s1",
    state: "running",
    ...overrides,
  } as SummaryJob;
}

// A scheduled item far enough out to land in a stable bucket.
function soon(minutes: number) {
  return new Date(Date.now() + minutes * 60_000)
    .toISOString()
    .slice(0, 19)
    .replace("T", " ");
}

const noop = () => Promise.resolve();

describe("UpNext", () => {
  beforeEach(() => {
    resetProgressForTests();
    vi.mocked(listUpcoming).mockReset();
    vi.mocked(listUpcoming).mockResolvedValue({ items: [], truncated: 0 });
    vi.mocked(listFailedSummaries).mockReset();
    vi.mocked(listFailedSummaries).mockResolvedValue([]);
    vi.mocked(retryFailedSummaries).mockReset();
    vi.mocked(retryFailedSummaries).mockResolvedValue({ requeued: 0 });
    vi.mocked(skipScheduledScan).mockReset();
  });

  // A stall is a different silence from idle, and saying only "nothing running"
  // would read as healthy while the queue is frozen.
  it("says Peeq is paused, and points at the Resume button that exists", async () => {
    render(
      <UpNext jobs={[]} summaries={[]} onCancel={noop} stalled="youtube" />,
    );
    expect(await screen.findByText(/Peeq is paused/i)).toBeInTheDocument();
    expect(screen.getByText(/resume it above/i)).toBeInTheDocument();
  });

  // Each stall has a different way out, and only the kill-switch has a Resume
  // button.
  it("sends a dead cookie to Settings, not to a Resume button", async () => {
    render(
      <UpNext jobs={[]} summaries={[]} onCancel={noop} stalled="cookie" />,
    );
    expect(
      await screen.findByText(/replace it in settings/i),
    ).toBeInTheDocument();
    expect(screen.queryByText(/resume it above/i)).not.toBeInTheDocument();
  });

  // The download worker stops entirely on a missing cookie, low disk, or the
  // kill-switch. "Reading details" would then be a claim about work nobody is
  // doing.
  it("drops the fetching claim while YouTube work is stopped", () => {
    render(
      <UpNext
        jobs={[job({ job_id: 31, state: "pending", video_id: "abc123" })]}
        summaries={[]}
        onCancel={noop}
        stalled="cookie"
      />,
    );
    const row = screen
      .getByText("Waiting to read details")
      .closest(".ag-row") as HTMLElement;
    expect(row.querySelector(".ag-subject")).not.toHaveClass("pending");
    expect(
      within(row).getByRole("link", { name: "youtu.be/abc123" }),
    ).toBeInTheDocument();
  });

  it("puts a running download under Now, with its bar and its eta", async () => {
    publishProgress({ job_id: 9, percent: 62, speed: "8MiB/s", eta: "00:41" });
    render(
      <UpNext
        jobs={[job({ job_id: 9, title: "A Long Video", channel_name: "Chan" })]}
        summaries={[]}
        onCancel={noop}
      />,
    );
    expect(screen.getByText("Now")).toBeInTheDocument();
    const row = screen
      .getByText("A Long Video")
      .closest(".ag-row") as HTMLElement;
    expect(within(row).getByText("Downloading")).toBeInTheDocument();
    expect(row.querySelector(".ag-clock")?.textContent).toBe("00:41");
    expect(row.textContent).toContain("62%");
    expect(row.querySelector(".un-bar > i")).toHaveStyle({ width: "62%" });
  });

  it("cancels a download by its job id", async () => {
    const user = userEvent.setup();
    const onCancel = vi.fn().mockResolvedValue(undefined);
    render(
      <UpNext
        jobs={[job({ job_id: 7, title: "Cancelme" })]}
        summaries={[]}
        onCancel={onCancel}
      />,
    );
    await user.click(screen.getByRole("button", { name: /cancel/i }));
    expect(onCancel).toHaveBeenCalledWith(7);
  });

  it("shows a summary's step, with no actions", () => {
    render(
      <UpNext
        jobs={[]}
        summaries={[summary({ id: 3, video_id: "s3", title: "Being done" })]}
        summaryPhaseByVideoId={{ s3: "embedding" }}
        onCancel={noop}
      />,
    );
    const row = screen
      .getByText("Being done")
      .closest(".ag-row") as HTMLElement;
    expect(within(row).getByText("Embedding")).toBeInTheDocument();
    expect(row.querySelector(".ag-when")?.textContent).toBe("step 5 of 5");
    // The summarize lane offers no cancel — summaries run unattended.
    expect(within(row).queryByRole("button")).toBeNull();
  });

  it("groups the timed schedule by how far off it is", async () => {
    vi.mocked(listUpcoming).mockResolvedValue({
      items: [
        {
          kind: "scan",
          approx: false,
          at: soon(20),
          subject: "Veritasium",
          summary: "channel scan",
        },
        {
          kind: "channel_meta",
          approx: false,
          at: soon(300),
          subject: "Kurzgesagt",
          summary: "metadata refresh",
        },
      ],
      truncated: 0,
    });
    render(<UpNext jobs={[]} summaries={[]} onCancel={noop} />);
    expect(await screen.findByText("Within the hour")).toBeInTheDocument();
    expect(screen.getByText("Later today")).toBeInTheDocument();
    expect(screen.getByText("Veritasium")).toBeInTheDocument();
    expect(screen.getByText("Kurzgesagt")).toBeInTheDocument();
  });

  // App's 3-second poll hands down a fresh array every tick while either lane
  // has work. Keying the refetch on array identity would hit
  // /api/activity/upcoming every 3 seconds for the whole length of a download,
  // for a projection that only moves when a job changes state.
  it("does not refetch when an unchanged job set arrives as a new array", async () => {
    const { rerender } = render(
      <UpNext jobs={[job({ job_id: 1 })]} summaries={[]} onCancel={noop} />,
    );
    await waitFor(() => expect(listUpcoming).toHaveBeenCalledTimes(1));
    // Same job, same state — a new array object, as the poll produces.
    rerender(
      <UpNext jobs={[job({ job_id: 1 })]} summaries={[]} onCancel={noop} />,
    );
    rerender(
      <UpNext jobs={[job({ job_id: 1 })]} summaries={[]} onCancel={noop} />,
    );
    expect(listUpcoming).toHaveBeenCalledTimes(1);

    // A state transition IS a reason to refetch.
    rerender(
      <UpNext
        jobs={[job({ job_id: 1, state: "pending" })]}
        summaries={[]}
        onCancel={noop}
      />,
    );
    await waitFor(() => expect(listUpcoming).toHaveBeenCalledTimes(2));
  });

  it("opens a queued video in the player from its title", async () => {
    const onOpenVideo = vi.fn();
    const user = userEvent.setup();
    render(
      <UpNext
        jobs={[job({ job_id: 11, video_id: "vid11", title: "Clickable" })]}
        summaries={[]}
        onCancel={noop}
        onOpenVideo={onOpenVideo}
      />,
    );
    await user.click(screen.getByRole("button", { name: "Clickable" }));
    expect(onOpenVideo).toHaveBeenCalledWith("vid11");
  });

  // Everything this page can show is already in memory, so the box filters
  // client-side — across both lanes and the schedule at once.
  it("narrows the lanes and the schedule together with the search", async () => {
    vi.mocked(listUpcoming).mockResolvedValue({
      items: [
        {
          kind: "scan",
          approx: false,
          at: soon(20),
          subject: "Veritasium",
          summary: "channel scan",
        },
      ],
      truncated: 0,
    });
    render(
      <UpNext
        jobs={[
          job({ job_id: 20, title: "Keep me" }),
          job({ job_id: 21, state: "pending", title: "Drop me" }),
        ]}
        summaries={[]}
        onCancel={noop}
        search="keep"
      />,
    );
    await waitFor(() =>
      expect(screen.getByText("Keep me")).toBeInTheDocument(),
    );
    expect(screen.queryByText("Drop me")).not.toBeInTheDocument();
    // The scheduled scan doesn't match either, so its bucket goes with it.
    expect(screen.queryByText("Veritasium")).not.toBeInTheDocument();
    expect(screen.queryByText("Within the hour")).not.toBeInTheDocument();
  });

  it("narrows to one kind, hiding the other lane and the schedule", async () => {
    vi.mocked(listUpcoming).mockResolvedValue({
      items: [
        {
          kind: "scan",
          approx: false,
          at: soon(20),
          subject: "Veritasium",
          summary: "channel scan",
        },
      ],
      truncated: 0,
    });
    const user = userEvent.setup();
    render(
      <UpNext
        jobs={[job({ job_id: 1, title: "A download" })]}
        summaries={[summary({ id: 2, video_id: "s2", title: "A summary" })]}
        onCancel={noop}
      />,
    );
    await screen.findByText("Veritasium");
    await user.click(screen.getByRole("button", { name: /^Downloads\b/ }));
    expect(screen.getByText("A download")).toBeInTheDocument();
    expect(screen.queryByText("A summary")).not.toBeInTheDocument();
    expect(screen.queryByText("Veritasium")).not.toBeInTheDocument();
  });

  describe("skip", () => {
    function scanRow(at = soon(20)) {
      return {
        kind: "scan",
        approx: false,
        at,
        subject_id: "UCx",
        subject: "Veritasium",
        summary: "channel scan",
      };
    }

    it("skips a scheduled scan and refetches the schedule", async () => {
      const user = userEvent.setup();
      vi.mocked(listUpcoming).mockResolvedValue({
        items: [scanRow()],
        truncated: 0,
      });
      vi.mocked(skipScheduledScan).mockResolvedValue({
        status: "skipped",
        at: soon(1500),
        previous_at: "2026-07-26 09:00:00",
      });
      render(<UpNext jobs={[]} summaries={[]} onCancel={noop} />);

      await user.click(await screen.findByRole("button", { name: /^Skip/ }));

      expect(skipScheduledScan).toHaveBeenCalledWith("UCx");
      // The refetch is the part most likely to be silently broken: nothing in
      // the lanes moved, so only the page's own nonce can have triggered it.
      await waitFor(() => expect(listUpcoming).toHaveBeenCalledTimes(2));
    });

    // A skip with no way back is a trap on a row clicked by accident, so the
    // row stays put holding an Undo rather than vanishing.
    it("leaves an undo on the skipped row and restores the exact instant", async () => {
      const user = userEvent.setup();
      vi.mocked(listUpcoming).mockResolvedValue({
        items: [scanRow()],
        truncated: 0,
      });
      vi.mocked(skipScheduledScan).mockResolvedValue({
        status: "skipped",
        at: soon(1500),
        previous_at: "2026-07-26 09:00:00",
      });
      render(<UpNext jobs={[]} summaries={[]} onCancel={noop} />);

      await user.click(await screen.findByRole("button", { name: /^Skip/ }));

      const undo = await screen.findByRole("button", { name: "Undo" });
      expect(screen.getByText("Veritasium")).toBeInTheDocument();

      await user.click(undo);
      // Undo must hand back the instant the skip reported, not an
      // approximation: each channel sits on its own slot in the cycle.
      expect(skipScheduledScan).toHaveBeenLastCalledWith(
        "UCx",
        "2026-07-26 09:00:00",
      );
      await waitFor(() =>
        expect(screen.queryByRole("button", { name: "Undo" })).toBeNull(),
      );
    });

    // A failed skip must not leave an undo behind: nothing moved, so there is
    // nothing to restore.
    it("reports a failed skip and keeps the row actionable", async () => {
      const user = userEvent.setup();
      vi.mocked(listUpcoming).mockResolvedValue({
        items: [scanRow()],
        truncated: 0,
      });
      vi.mocked(skipScheduledScan).mockRejectedValue(new Error("nope"));
      render(<UpNext jobs={[]} summaries={[]} onCancel={noop} />);

      await user.click(await screen.findByRole("button", { name: /^Skip/ }));

      expect(
        await screen.findByText(/Nothing was changed/i),
      ).toBeInTheDocument();
      expect(screen.queryByRole("button", { name: "Undo" })).toBeNull();
      expect(
        await screen.findByRole("button", { name: /^Skip/ }),
      ).toBeInTheDocument();
    });
  });

  // The gave-up section is the only surface these jobs have anywhere: they are
  // gone from the lanes, the boot sweep skips them on purpose, and one that
  // failed after the summary step left its video reading "done" everywhere else.
  describe("summaries that gave up", () => {
    const failed = () =>
      summary({ id: 9, video_id: "gone", state: "failed" }) as SummaryJob;

    it("lists them with the bound that failed", async () => {
      vi.mocked(listFailedSummaries).mockResolvedValue([
        { ...failed(), last_error: "stream idle for 1m30s" },
      ]);
      render(<UpNext jobs={[]} summaries={[]} onCancel={noop} />);

      expect(await screen.findByText("Gave up")).toBeInTheDocument();
      expect(screen.getByText("stream idle for 1m30s")).toBeInTheDocument();
    });

    it("retries every one of them, then re-reads what is left", async () => {
      vi.mocked(listFailedSummaries).mockResolvedValue([failed()]);
      render(<UpNext jobs={[]} summaries={[]} onCancel={noop} />);
      await screen.findByText("Gave up");
      // The retry empties the section: the rows moved back to the queue.
      vi.mocked(listFailedSummaries).mockResolvedValue([]);

      await userEvent.click(screen.getByRole("button", { name: "Retry all" }));

      await waitFor(() => expect(retryFailedSummaries).toHaveBeenCalled());
      await waitFor(() => expect(screen.queryByText("Gave up")).toBeNull());
    });
  });
});
