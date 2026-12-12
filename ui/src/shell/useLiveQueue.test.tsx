import { describe, it, expect, vi, beforeEach } from "vitest";
import { renderHook, act, waitFor } from "@testing-library/react";
import { useLiveQueue } from "./useLiveQueue";
import {
  listDownloads,
  listSummaries,
  countPending,
  cookieHealth,
  downloadsStatus,
  cancelDownload,
  streamDownloads,
} from "../api";
import { getYtdlpVersion } from "../api/ytdlp";
import type { SSEEvent } from "../api/stream";
import type { Job, SummaryJob } from "../api/types";
import { useProgressByJobId, resetProgressForTests } from "./progressStore";

vi.mock("../api", () => ({
  listDownloads: vi.fn(),
  listSummaries: vi.fn(),
  countPending: vi.fn(),
  cookieHealth: vi.fn(),
  downloadsStatus: vi.fn(),
  cancelDownload: vi.fn(),
  streamDownloads: vi.fn(),
}));
vi.mock("../api/ytdlp", () => ({ getYtdlpVersion: vi.fn() }));

const job = (id: number, state: Job["state"] = "pending"): Job =>
  ({
    job_id: id,
    video_id: `v${id}`,
    title: `Video ${id}`,
    channel_name: "",
    state,
    priority: 0,
  }) as Job;

const healthy = {
  paused: false,
  low_disk: false,
  youtube_paused: false,
  youtube_pause_reason: "",
};

// A promise the test settles by hand, to hold a list reply in flight.
function deferred<T>() {
  let resolve!: (v: T) => void;
  const promise = new Promise<T>((r) => (resolve = r));
  return { promise, resolve };
}

// The stream handler the hook registered, so a test can push frames in.
let pushFrame: ((e: SSEEvent) => void) | null = null;

beforeEach(() => {
  resetProgressForTests();
  vi.mocked(listDownloads).mockReset().mockResolvedValue([]);
  vi.mocked(listSummaries).mockReset().mockResolvedValue([]);
  vi.mocked(countPending).mockReset().mockResolvedValue(0);
  vi.mocked(cookieHealth)
    .mockReset()
    .mockResolvedValue({ status: "valid", present: true });
  vi.mocked(downloadsStatus).mockReset().mockResolvedValue(healthy);
  vi.mocked(cancelDownload).mockReset().mockResolvedValue(undefined);
  vi.mocked(getYtdlpVersion)
    .mockReset()
    .mockResolvedValue({ installed: "1", latest: "1" } as never);
  pushFrame = null;
  vi.mocked(streamDownloads)
    .mockReset()
    .mockImplementation((onEvent, _signal, onOpen) => {
      pushFrame = onEvent;
      onOpen?.();
      return new Promise(() => {});
    });
});

describe("useLiveQueue", () => {
  it("loads both lanes and the status lights once enabled", async () => {
    vi.mocked(listDownloads).mockResolvedValue([job(1), job(2, "running")]);
    const { result } = renderHook(() => useLiveQueue(true));
    await waitFor(() => expect(result.current.jobsLoaded).toBe(true));
    await waitFor(() => expect(result.current.summariesLoaded).toBe(true));
    expect(result.current.jobs).toHaveLength(2);
    expect(result.current.activeDownloads).toBe(2);
    expect(result.current.queueSignal).toBe("1,2");
    await waitFor(() => expect(result.current.cookieStatus).toBe("valid"));
    expect(streamDownloads).toHaveBeenCalledTimes(1);
  });

  it("publishes progress to the store and prunes jobs that have left the queue", async () => {
    vi.mocked(listDownloads).mockResolvedValue([job(7, "running")]);
    const { result } = renderHook(() => ({
      live: useLiveQueue(true),
      progress: useProgressByJobId(),
    }));
    await waitFor(() => expect(result.current.live.jobsLoaded).toBe(true));
    await waitFor(() => expect(pushFrame).not.toBeNull());

    act(() => {
      pushFrame!({
        event: "progress",
        data: { job_id: 7, percent: 40, speed: "1MB/s", eta: "10s" },
      });
    });
    expect(result.current.progress[7]?.percent).toBe(40);

    vi.mocked(listDownloads).mockResolvedValue([]);
    act(() => result.current.live.refreshQueue());
    await waitFor(() => expect(result.current.live.jobs).toHaveLength(0));
    expect(result.current.progress[7]).toBeUndefined();
  });

  it("a progress frame for an unknown job re-lists the queue", async () => {
    const { result } = renderHook(() => useLiveQueue(true));
    await waitFor(() => expect(result.current.jobsLoaded).toBe(true));
    await waitFor(() => expect(pushFrame).not.toBeNull());
    expect(listDownloads).toHaveBeenCalledTimes(1);

    vi.mocked(listDownloads).mockResolvedValue([job(9, "running")]);
    act(() => {
      pushFrame!({
        event: "progress",
        data: { job_id: 9, percent: 1, speed: "", eta: "" },
      });
    });
    await waitFor(() => expect(result.current.jobs).toHaveLength(1));
    expect(listDownloads).toHaveBeenCalledTimes(2);
  });

  it("a summary frame records the phase, forwards the event and re-lists summaries", async () => {
    const { result } = renderHook(() => useLiveQueue(true));
    await waitFor(() => expect(pushFrame).not.toBeNull());
    expect(listSummaries).toHaveBeenCalledTimes(1);

    act(() => {
      pushFrame!({
        event: "summary",
        data: { video_id: "v1", status: "running", phase: "embedding" },
      });
    });
    expect(result.current.summaryPhaseByVideoId.v1).toBe("embedding");
    expect(result.current.summaryEvent).toEqual({
      videoId: "v1",
      status: "running",
    });
    await waitFor(() => expect(listSummaries).toHaveBeenCalledTimes(2));
  });

  // The worker ends a run with an EMPTY phase whatever the outcome. Storing
  // that "" lost the outcome, so a failed run read as finished.
  it.each(["error"])(
    "a final frame with an empty phase records its status (%s)",
    async (status) => {
      vi.mocked(listSummaries).mockResolvedValue([
        { id: 1, video_id: "v1", state: "running" } as SummaryJob,
      ]);
      const { result } = renderHook(() => useLiveQueue(true));
      await waitFor(() => expect(pushFrame).not.toBeNull());

      await waitFor(() => expect(result.current.summariesLoaded).toBe(true));
      const relist = deferred<SummaryJob[]>();
      vi.mocked(listSummaries).mockReturnValueOnce(relist.promise);

      act(() => {
        pushFrame!({
          event: "summary",
          data: { video_id: "v1", status, phase: "" },
        });
      });
      expect(result.current.summaryPhaseByVideoId.v1).toBe(status);
      // The frame's own re-list still lists the job as running: the entry
      // survives it once that reply has landed.
      await act(async () => {
        relist.resolve([
          { id: 1, video_id: "v1", state: "running" } as SummaryJob,
        ]);
        await relist.promise;
      });
      expect(result.current.summaryPhaseByVideoId.v1).toBe(status);
    },
  );

  // A key-points or embedding failure requeues the job with a backoff and sends
  // no frame, so only the re-list can say it stopped running.
  it("a re-list drops the phase of a job that is no longer running", async () => {
    vi.mocked(listSummaries).mockResolvedValue([
      { id: 1, video_id: "v1", state: "running" } as SummaryJob,
    ]);
    const { result } = renderHook(() => useLiveQueue(true));
    await waitFor(() => expect(pushFrame).not.toBeNull());

    act(() => {
      pushFrame!({
        event: "summary",
        data: { video_id: "v1", status: "done", phase: "embedding" },
      });
    });
    await waitFor(() => expect(listSummaries).toHaveBeenCalledTimes(2));
    expect(result.current.summaryPhaseByVideoId.v1).toBe("embedding");

    vi.mocked(listSummaries).mockResolvedValue([
      { id: 1, video_id: "v1", state: "pending" } as SummaryJob,
    ]);
    act(() => result.current.refreshSummaries());
    await waitFor(() =>
      expect(result.current.summaryPhaseByVideoId.v1).toBeUndefined(),
    );
  });

  it("every frame that can change an Inbox card bumps inboxTick", async () => {
    const { result } = renderHook(() => useLiveQueue(true));
    await waitFor(() => expect(pushFrame).not.toBeNull());
    const start = result.current.inboxTick;

    act(() => {
      pushFrame!({ event: "inbox", data: { video_id: "v1" } });
    });
    expect(result.current.inboxTick).toBe(start + 1);
    // Another tab's decision moves the count too.
    await waitFor(() => expect(countPending).toHaveBeenCalledTimes(2));

    act(() => {
      pushFrame!({ event: "activity", data: { id: 1, kind: "scan" } });
    });
    act(() => {
      pushFrame!({
        event: "summary",
        data: { video_id: "v1", status: "done", phase: "" },
      });
    });
    expect(result.current.inboxTick).toBe(start + 3);

    // A phase frame with the same status moves no card.
    act(() => {
      pushFrame!({
        event: "summary",
        data: { video_id: "v1", status: "done", phase: "embedding" },
      });
    });
    expect(result.current.inboxTick).toBe(start + 3);

    // A progress tick says nothing about the Inbox.
    act(() => {
      pushFrame!({
        event: "progress",
        data: { job_id: 1, percent: 1, speed: "", eta: "" },
      });
    });
    expect(result.current.inboxTick).toBe(start + 3);
  });

  it("refreshStatus re-reads every light and resolves once they have landed", async () => {
    const { result } = renderHook(() => useLiveQueue(true));
    await waitFor(() => expect(result.current.cookieStatus).toBe("valid"));
    vi.mocked(cookieHealth).mockResolvedValue({
      status: "stale",
      present: true,
    });
    vi.mocked(downloadsStatus).mockResolvedValue({
      ...healthy,
      youtube_paused: true,
    });
    vi.mocked(getYtdlpVersion).mockResolvedValue({
      installed: "2",
      latest: "2",
    } as never);
    await act(() => result.current.refreshStatus());
    expect(result.current.cookieStatus).toBe("stale");
    expect(result.current.stalled).toBe("youtube");
    expect(result.current.ytdlp).toMatchObject({ installed: "2" });
  });

  it("aborts the stream when disabled again", async () => {
    let seen: AbortSignal | undefined;
    vi.mocked(streamDownloads).mockImplementation((_onEvent, signal) => {
      seen = signal;
      return new Promise(() => {});
    });
    const { rerender } = renderHook(({ on }) => useLiveQueue(on), {
      initialProps: { on: true },
    });
    await waitFor(() => expect(seen).toBeDefined());
    rerender({ on: false });
    expect(seen!.aborted).toBe(true);
  });

  it("re-reads both lanes and the inbox count once a dropped stream is back", async () => {
    vi.useFakeTimers();
    try {
      let connects = 0;
      vi.mocked(streamDownloads).mockImplementation(
        (_onEvent, _signal, onOpen) => {
          connects += 1;
          onOpen?.();
          // First connection drops at once; the second stays open.
          return connects === 1
            ? Promise.resolve()
            : new Promise<void>(() => {});
        },
      );
      renderHook(() => useLiveQueue(true));
      await vi.advanceTimersByTimeAsync(0);
      expect(connects).toBe(1);
      expect(listDownloads).toHaveBeenCalledTimes(1);
      expect(countPending).toHaveBeenCalledTimes(1);
      await vi.advanceTimersByTimeAsync(1000);
      expect(connects).toBe(2);
      expect(listDownloads).toHaveBeenCalledTimes(2);
      expect(listSummaries).toHaveBeenCalledTimes(2);
      expect(countPending).toHaveBeenCalledTimes(2);
    } finally {
      vi.useRealTimers();
    }
  });
});
