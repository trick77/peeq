import { describe, it, expect, vi, beforeEach } from "vitest";
import { render, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import type { ComponentProps } from "react";
import { Activity } from "./Activity";
import { publishProgress, resetProgressForTests } from "../shell/progressStore";
import type {
  ActivityEvent,
  Job,
  SummaryJob,
  UpcomingItem,
} from "../api/types";

vi.mock("../api", () => ({
  listActivity: vi.fn(),
  listUpcoming: vi.fn(),
  listFailedSummaries: vi.fn(),
  retryFailedSummaries: vi.fn(),
  skipScheduledScan: vi.fn(),
  skipScheduledMeta: vi.fn(),
}));

import {
  listActivity,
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
  };
}

function summary(overrides: Partial<SummaryJob> = {}): SummaryJob {
  return { id: 1, video_id: "s1", state: "running", ...overrides };
}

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

function soon(minutes: number) {
  return new Date(Date.now() + minutes * 60_000)
    .toISOString()
    .slice(0, 19)
    .replace("T", " ");
}

function scan(subject: string, minutes = 20): UpcomingItem {
  return {
    kind: "scan",
    approx: false,
    at: soon(minutes),
    subject_id: `UC${subject}`,
    subject,
    summary: "channel scan",
  };
}

function log(events: ActivityEvent[], hasMore = false) {
  return { events, has_more: hasMore, retained_max: 2000 };
}

function show(props: Partial<ComponentProps<typeof Activity>> = {}) {
  const all = {
    jobs: [],
    summaries: [],
    live: [],
    onCancel: () => Promise.resolve(),
    ...props,
  };
  const view = render(<Activity {...all} />);
  return {
    ...view,
    update: (next: Partial<ComponentProps<typeof Activity>>) =>
      view.rerender(<Activity {...all} {...next} />),
  };
}

function rowOf(text: string): HTMLElement {
  return screen.getByText(text).closest("li") as HTMLElement;
}

const LOAD_MORE = /^Load \d+ more$/;

beforeEach(() => {
  resetProgressForTests();
  vi.mocked(listActivity).mockReset().mockResolvedValue(log([]));
  vi.mocked(listUpcoming)
    .mockReset()
    .mockResolvedValue({ items: [], truncated: 0 });
  vi.mocked(listFailedSummaries).mockReset().mockResolvedValue([]);
  vi.mocked(retryFailedSummaries).mockReset().mockResolvedValue({
    requeued: 0,
  });
  vi.mocked(skipScheduledScan).mockReset();
});

describe("Activity, what runs now", () => {
  it("shows a running download with its progress in words", async () => {
    publishProgress({ job_id: 9, percent: 46, speed: "8MiB/s", eta: "00:41" });
    show({ jobs: [job({ job_id: 9, title: "A Long Video" })] });
    expect(screen.getByText("A Long Video")).toBeInTheDocument();
    expect(
      screen.getByText("Downloading 46%, about 1 min left"),
    ).toBeInTheDocument();
    expect(document.querySelector(".livetrack i")).toHaveStyle({
      width: "46%",
    });
    await screen.findByText(/The log fills in/);
  });

  it("says what a download without progress is waiting on", async () => {
    show({
      jobs: [
        job({ title: "Known" }),
        job({ job_id: 2, video_id: "abc123", title: "" }),
      ],
    });
    expect(screen.getByText("Contacting YouTube")).toBeInTheDocument();
    expect(screen.getByText(/Starting the download/)).toBeInTheDocument();
    expect(
      screen.getByRole("link", { name: "youtu.be/abc123" }),
    ).toBeInTheDocument();
    await screen.findByText(/The log fills in/);
  });

  it.each([
    ["embedding", "Embedding, step 5 of 5"],
    ["done", "Done"],
    ["error", "Failed"],
    ["no_transcript", "No transcript"],
    [undefined, "Summarizing, step 1 of 5"],
  ])("words a summary in phase %s", async (phase, want) => {
    show({
      summaries: [summary({ title: "Being read" })],
      summaryPhaseByVideoId: phase ? { s1: phase } : {},
    });
    const card = screen
      .getByText("Being read")
      .closest(".livecard") as HTMLElement;
    expect(within(card).getByText(want)).toBeInTheDocument();
    // Summaries run unattended.
    expect(within(card).queryByRole("button", { name: "Cancel" })).toBeNull();
    await screen.findByText(/The log fills in/);
  });

  it("cancels by job id, and says so when that fails", async () => {
    const user = userEvent.setup();
    const onCancel = vi.fn().mockRejectedValue(new Error("gone"));
    show({ jobs: [job({ job_id: 7, title: "Cancelme" })], onCancel });
    await user.click(screen.getByRole("button", { name: "Cancel" }));
    expect(onCancel).toHaveBeenCalledWith(7);
    expect(
      await screen.findByText("Couldn’t cancel that download. gone"),
    ).toBeInTheDocument();
  });
});

describe("Activity, what comes next", () => {
  it("lists queued work and opens it in the player", async () => {
    const user = userEvent.setup();
    const onOpenVideo = vi.fn();
    const onCancel = vi.fn().mockResolvedValue(undefined);
    show({
      jobs: [
        job({
          job_id: 11,
          state: "pending",
          title: "Waiting film",
          channel_name: "Chan",
        }),
      ],
      summaries: [summary({ state: "pending", title: "Waiting read" })],
      onOpenVideo,
      onCancel,
    });
    expect(within(rowOf("Waiting film")).getByText("Chan")).toBeInTheDocument();
    expect(rowOf("Waiting read")).toHaveTextContent("queued");
    await user.click(screen.getByRole("button", { name: "Waiting film" }));
    expect(onOpenVideo).toHaveBeenCalledWith("v1");
    await user.click(screen.getByRole("button", { name: "Cancel" }));
    expect(onCancel).toHaveBeenCalledWith(11);
  });

  // The download worker stops entirely on a missing cookie, low disk or the
  // kill switch. "Reading details" would claim work nobody is doing.
  it("drops the fetching claim while YouTube work is stopped", async () => {
    show({
      jobs: [job({ state: "pending", video_id: "abc123" })],
      stalled: "cookie",
    });
    expect(screen.getByText("Waiting to read details")).not.toHaveClass(
      "pending",
    );
    await screen.findByText(/The log fills in/);
  });

  it("folds the scans into one line and opens them on request", async () => {
    vi.mocked(listUpcoming).mockResolvedValue({
      items: [scan("Veritasium", 20), scan("Kurzgesagt", 75)],
      truncated: 3,
    });
    const user = userEvent.setup();
    show();
    expect(
      await screen.findByText("2 channel scans, Veritasium first"),
    ).toBeInTheDocument();
    expect(screen.queryByText("Kurzgesagt")).toBeNull();
    expect(screen.getByText("3 more scheduled.")).toBeInTheDocument();

    await user.click(
      screen.getByRole("button", { name: "Show the channel scans" }),
    );
    expect(rowOf("Kurzgesagt")).toHaveTextContent("in 1h");
    await user.click(
      screen.getByRole("button", { name: "Hide the channel scans" }),
    );
    expect(screen.queryByText("Kurzgesagt")).toBeNull();
  });

  it("does not fold a single item, and opens its channel", async () => {
    vi.mocked(listUpcoming).mockResolvedValue({
      items: [scan("Veritasium")],
      truncated: 0,
    });
    const user = userEvent.setup();
    const onOpenChannel = vi.fn();
    show({ onOpenChannel });
    await user.click(await screen.findByRole("button", { name: "Veritasium" }));
    expect(onOpenChannel).toHaveBeenCalledWith("UCVeritasium");
    expect(rowOf("Veritasium")).toHaveTextContent("channel scan");
  });

  it("refetches the schedule when a job changes state, not on every poll", async () => {
    const { update } = show({ jobs: [job()] });
    await waitFor(() => expect(listUpcoming).toHaveBeenCalledTimes(1));
    update({ jobs: [job()] });
    update({ jobs: [job()] });
    expect(listUpcoming).toHaveBeenCalledTimes(1);
    update({ jobs: [job({ state: "pending" })] });
    await waitFor(() => expect(listUpcoming).toHaveBeenCalledTimes(2));
  });

  it("asks again about a run whose instant has passed", async () => {
    // A scan that found nothing moves no job and writes no event: only its
    // next run changes, and the row must not stay at the instant gone by.
    vi.mocked(listUpcoming)
      .mockResolvedValueOnce({ items: [scan("Alpha", -5)], truncated: 0 })
      .mockResolvedValue({ items: [scan("Alpha", 120)], truncated: 0 });
    const { update } = show();
    await waitFor(() => expect(listUpcoming).toHaveBeenCalledTimes(2));
    expect(
      await within(rowOf("Alpha")).findByText("in 2h"),
    ).toBeInTheDocument();
    // Nothing is overdue any more, so a render asks nothing.
    update({});
    expect(listUpcoming).toHaveBeenCalledTimes(2);
  });

  it("keeps the log on screen when the schedule cannot be loaded", async () => {
    vi.mocked(listUpcoming).mockRejectedValue(new Error("boom"));
    vi.mocked(listActivity).mockResolvedValue(log([ev()]));
    show();
    expect(
      await screen.findByText("Couldn’t load the schedule."),
    ).toBeInTheDocument();
    expect(await screen.findByText("A clip")).toBeInTheDocument();
  });

  it.each([
    ["youtube", /resume it above/i],
    ["disk", /free up space/i],
    ["cookie", /replace it in settings/i],
    [undefined, /subscribe to a channel/i],
  ] as const)(
    "explains an idle queue when stalled is %s",
    async (stalled, want) => {
      show({ stalled });
      expect(await screen.findByText(want)).toBeInTheDocument();
    },
  );
});

describe("Activity, skipping", () => {
  beforeEach(() => {
    vi.mocked(listUpcoming).mockResolvedValue({
      items: [scan("Veritasium")],
      truncated: 0,
    });
    vi.mocked(skipScheduledScan).mockResolvedValue({
      status: "skipped",
      at: soon(1500),
      previous_at: "2026-07-26 09:00:00",
    });
  });

  it("skips, refetches, and undoes to the exact instant", async () => {
    const user = userEvent.setup();
    show();
    await user.click(await screen.findByRole("button", { name: /^Skip/ }));
    expect(skipScheduledScan).toHaveBeenCalledWith("UCVeritasium");
    await waitFor(() => expect(listUpcoming).toHaveBeenCalledTimes(2));

    await user.click(await screen.findByRole("button", { name: "Undo" }));
    expect(skipScheduledScan).toHaveBeenLastCalledWith(
      "UCVeritasium",
      "2026-07-26 09:00:00",
    );
    expect(
      await screen.findByRole("button", { name: /^Skip/ }),
    ).toBeInTheDocument();
  });

  it("reports a failed skip and offers no undo", async () => {
    vi.mocked(skipScheduledScan).mockRejectedValue(new Error("nope"));
    const user = userEvent.setup();
    show();
    await user.click(await screen.findByRole("button", { name: /^Skip/ }));
    expect(await screen.findByText(/Nothing was changed/)).toBeInTheDocument();
    expect(screen.queryByRole("button", { name: "Undo" })).toBeNull();
  });

  it("keeps the undo when undoing fails", async () => {
    const user = userEvent.setup();
    show();
    await user.click(await screen.findByRole("button", { name: /^Skip/ }));
    const undo = await screen.findByRole("button", { name: "Undo" });
    vi.mocked(skipScheduledScan).mockRejectedValue(new Error("nope"));
    await user.click(undo);
    expect(await screen.findByText(/still skipped/)).toBeInTheDocument();
    expect(screen.getByRole("button", { name: "Undo" })).toBeEnabled();
  });
});

describe("Activity, summaries that gave up", () => {
  const failed = summary({
    id: 9,
    state: "failed",
    title: "Never read",
    last_error: "stream idle for 1m30s",
  });

  it("lists them with the reason and retries them all", async () => {
    vi.mocked(listFailedSummaries).mockResolvedValue([failed]);
    const user = userEvent.setup();
    show();
    expect(await screen.findByText("Gave up")).toBeInTheDocument();
    expect(screen.getByText("stream idle for 1m30s")).toBeInTheDocument();

    vi.mocked(listFailedSummaries).mockResolvedValue([]);
    await user.click(screen.getByRole("button", { name: "Retry all" }));
    expect(retryFailedSummaries).toHaveBeenCalled();
    await waitFor(() => expect(screen.queryByText("Gave up")).toBeNull());
  });

  it("counts them as problems", async () => {
    vi.mocked(listFailedSummaries).mockResolvedValue([failed]);
    vi.mocked(listActivity).mockResolvedValue(
      log([ev({ id: 2, outcome: "fail" }), ev()]),
    );
    show();
    expect(
      await screen.findByRole("button", { name: "Problems 2" }),
    ).toBeInTheDocument();
  });
});

describe("Activity, the log", () => {
  it("prepends live events once, by id", async () => {
    vi.mocked(listActivity).mockResolvedValue(log([ev()]));
    const { update } = show({ live: [ev()] });
    await screen.findByText("A clip");
    update({ live: [ev(), ev({ id: 99, subject: "Fresh one" })] });
    expect(await screen.findByText("Fresh one")).toBeInTheDocument();
    expect(screen.getAllByText("A clip")).toHaveLength(1);
  });

  it("keeps the newest on top when the whole log fits a page", async () => {
    // Collected live while another page was open, oldest first.
    vi.mocked(listActivity).mockResolvedValue(
      log([ev({ id: 3, subject: "Third" }), ev({ id: 2, subject: "Second" })]),
    );
    show({
      live: [
        ev({ id: 1, subject: "First" }),
        ev({ id: 2, subject: "Second" }),
        ev({ id: 3, subject: "Third" }),
      ],
    });
    await waitFor(() =>
      expect(
        screen
          .getAllByText(/^(First|Second|Third)$/)
          .map((el) => el.textContent),
      ).toEqual(["Third", "Second", "First"]),
    );
  });

  it("leaves a live event older than the page to paging back", async () => {
    // The live buffer is not gapless: the stream has no replay, so a restart
    // loses what happened meanwhile. An old live row below the page would
    // become the cursor, and the rows between it and the page never load.
    const stale = ev({ id: 2, subject: "Stale" });
    vi.mocked(listActivity)
      .mockResolvedValueOnce(
        log(
          [ev({ id: 9, subject: "Ninth" }), ev({ id: 8, subject: "Eighth" })],
          true,
        ),
      )
      .mockResolvedValueOnce(log([ev({ id: 5, subject: "Missed" }), stale]));
    const user = userEvent.setup();
    const { update } = show({ live: [stale] });
    await screen.findByText("Eighth");
    await waitFor(() => expect(screen.queryByText("Stale")).toBeNull());
    // The same holds for the live merge once the page is on screen.
    update({ live: [stale, ev({ id: 10, subject: "Tenth" })] });
    await screen.findByText("Tenth");
    expect(screen.queryByText("Stale")).toBeNull();

    await user.click(screen.getByRole("button", { name: LOAD_MORE }));
    await screen.findByText("Missed");
    expect(vi.mocked(listActivity).mock.calls[1][0]).toBe(8);
    expect(
      screen
        .getAllByText(/^(Tenth|Ninth|Eighth|Missed|Stale)$/)
        .map((el) => el.textContent),
    ).toEqual(["Tenth", "Ninth", "Eighth", "Missed", "Stale"]);
  });

  it("names the days", async () => {
    vi.mocked(listActivity).mockResolvedValue(
      log([
        ev({ id: 3, at: soon(0) }),
        ev({ id: 2, at: "2026-07-23 12:00:00" }),
        ev({ id: 1, at: "2026-07-23 11:00:00" }),
      ]),
    );
    show();
    expect(await screen.findByText("Today")).toBeInTheDocument();
    expect(screen.getAllByText(/^Thursday,? 23 July$/)).toHaveLength(1);
  });

  it("shows only what went wrong under Problems", async () => {
    vi.mocked(listActivity).mockResolvedValue(
      log([
        ev({ id: 1, subject: "Fine one" }),
        ev({
          id: 2,
          subject: "Broken one",
          outcome: "fail",
          summary: "download failed",
          detail: "HTTP 403",
        }),
        ev({ id: 3, subject: "Iffy one", outcome: "warn" }),
      ]),
    );
    const user = userEvent.setup();
    show({ jobs: [job({ title: "Running one" })] });
    await screen.findByText("Fine one");
    await user.click(screen.getByRole("button", { name: "Problems 2" }));
    expect(screen.queryByText("Fine one")).toBeNull();
    expect(screen.queryByText("Running one")).toBeNull();
    expect(rowOf("Broken one")).toHaveTextContent("HTTP 403");
    expect(rowOf("Broken one")).toHaveTextContent("Download failed");
    expect(screen.getByText("Iffy one")).toBeInTheDocument();
  });

  // The older problems are only on pages not loaded yet, so "none" has to say
  // how far it looked and leave the way to look further.
  it("says how far it looked when Problems is empty", async () => {
    vi.mocked(listActivity).mockResolvedValue(log([ev()], true));
    const user = userEvent.setup();
    show();
    await screen.findByText("A clip");
    await user.click(screen.getByRole("button", { name: "Problems 0" }));
    expect(
      screen.getByText("No problems in the last 1 entries."),
    ).toBeInTheDocument();
    expect(screen.getByRole("button", { name: LOAD_MORE })).toBeInTheDocument();
  });

  it("pages back from the oldest row it holds", async () => {
    vi.mocked(listActivity)
      .mockResolvedValueOnce(log([ev({ id: 9, subject: "Newest" })], true))
      .mockResolvedValueOnce(log([ev({ id: 4, subject: "Older" })]));
    const user = userEvent.setup();
    show();
    await screen.findByText("Newest");
    await user.click(screen.getByRole("button", { name: LOAD_MORE }));
    expect(await screen.findByText("Older")).toBeInTheDocument();
    expect(vi.mocked(listActivity).mock.calls[1][0]).toBe(9);
    expect(screen.queryByRole("button", { name: LOAD_MORE })).toBeNull();
    expect(screen.getByText("Newest")).toBeInTheDocument();
  });

  it("keeps the loaded log when paging back fails", async () => {
    vi.mocked(listActivity)
      .mockResolvedValueOnce(log([ev({ id: 9, subject: "Here" })], true))
      .mockRejectedValueOnce(new Error("network down"));
    const user = userEvent.setup();
    show();
    await screen.findByText("Here");
    await user.click(screen.getByRole("button", { name: LOAD_MORE }));
    expect(await screen.findByText("network down")).toBeInTheDocument();
    expect(screen.getByText("Here")).toBeInTheDocument();
    expect(screen.getByRole("button", { name: LOAD_MORE })).toBeInTheDocument();
  });

  it("keeps the queue on screen when the log cannot be loaded", async () => {
    vi.mocked(listActivity).mockRejectedValue(new Error("boom"));
    show({ jobs: [job({ title: "Running one" })] });
    expect(await screen.findByText("boom")).toBeInTheDocument();
    expect(screen.getByText("Running one")).toBeInTheDocument();
  });
});

describe("Activity, search", () => {
  it("narrows the queue at once and the log on the server", async () => {
    vi.mocked(listUpcoming).mockResolvedValue({
      items: [scan("Keep this channel"), scan("Another")],
      truncated: 0,
    });
    const jobs = [
      job({ title: "Keep me" }),
      job({ job_id: 2, state: "pending", title: "Drop me" }),
    ];
    const { update } = show({ jobs });
    await screen.findByText(/2 channel scans/);
    expect(listActivity).toHaveBeenLastCalledWith(undefined, 20, undefined);

    update({ jobs, search: "keep" });
    expect(screen.getByText("Keep me")).toBeInTheDocument();
    expect(screen.queryByText("Drop me")).toBeNull();
    // A search opens the fold: the match must be on screen.
    expect(screen.getByText("Keep this channel")).toBeInTheDocument();
    await waitFor(() =>
      expect(listActivity).toHaveBeenLastCalledWith(undefined, 20, "keep"),
    );
  });

  it("replaces the rows of the previous query", async () => {
    vi.mocked(listActivity).mockResolvedValue(
      log([ev({ id: 4, subject: "Old clip" })], true),
    );
    const { update } = show({ search: "clip" });
    await screen.findByText("Old clip");
    vi.mocked(listActivity).mockResolvedValue(
      log([ev({ id: 9, subject: "New one" })]),
    );
    update({ search: "" });
    await screen.findByText("New one");
    expect(screen.queryByText("Old clip")).toBeNull();
  });

  it("names the query when nothing matches", async () => {
    show({ search: "zzz", jobs: [job({ title: "Running one" })] });
    expect(
      await screen.findByText("Nothing matches “zzz”."),
    ).toBeInTheDocument();
  });
});
