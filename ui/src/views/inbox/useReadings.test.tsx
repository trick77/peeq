import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { act, renderHook } from "@testing-library/react";
import { useReadings } from "./useReadings";
import type { Video } from "../../api/types";

vi.mock("../../api/videos", () => ({ getVideo: vi.fn() }));

import { getVideo } from "../../api/videos";

function video(id: string, summary = `Read summary of ${id}.`): Video {
  return {
    id,
    title: `Video ${id}`,
    summary,
    summary_status: "done",
    has_subtitles: true,
    key_points: [],
  } as unknown as Video;
}

type Deferred<T> = {
  promise: Promise<T>;
  resolve: (value: T) => void;
  reject: (error: Error) => void;
};

function deferred<T>(): Deferred<T> {
  let resolve!: (value: T) => void;
  let reject!: (error: Error) => void;
  const promise = new Promise<T>((res, rej) => {
    resolve = res;
    reject = rej;
  });
  return { promise, resolve, reject };
}

let calls: Deferred<Video>[];

beforeEach(() => {
  calls = [];
  vi.mocked(getVideo)
    .mockReset()
    .mockImplementation(() => {
      const d = deferred<Video>();
      calls.push(d);
      return d.promise;
    });
});
afterEach(() => vi.unstubAllGlobals());

describe("useReadings", () => {
  it("dedupes in-flight requests and caches the answer", async () => {
    const { result } = renderHook(() => useReadings());
    act(() => {
      result.current.load("v1");
      result.current.load("v1");
      result.current.prefetch("v1");
    });
    expect(getVideo).toHaveBeenCalledTimes(1);
    expect(getVideo).toHaveBeenCalledWith("v1");
    expect(result.current.get("v1")).toBeUndefined();

    await act(async () => {
      calls[0].resolve(video("v1"));
      await Promise.resolve();
    });
    expect(result.current.get("v1")).toEqual({ video: video("v1") });
    act(() => result.current.prefetch("v1"));
    expect(getVideo).toHaveBeenCalledTimes(1);
  });

  it("prefetches only ids neither cached nor in flight", async () => {
    const { result } = renderHook(() => useReadings());
    act(() => result.current.prefetch("v1"));
    act(() => result.current.prefetch("v1"));
    expect(getVideo).toHaveBeenCalledTimes(1);
    await act(async () => {
      calls[0].resolve(video("v1"));
      await Promise.resolve();
    });
    act(() => result.current.prefetch("v1"));
    expect(getVideo).toHaveBeenCalledTimes(1);
    expect(result.current.get("v1")?.video?.id).toBe("v1");
  });

  it("revalidates a cached video on load and replaces changed text", async () => {
    const { result } = renderHook(() => useReadings());
    act(() => result.current.load("v1"));
    await act(async () => {
      calls[0].resolve(video("v1", "Old text."));
      await Promise.resolve();
    });
    expect(result.current.get("v1")?.video?.summary).toBe("Old text.");

    act(() => result.current.load("v1"));
    expect(getVideo).toHaveBeenCalledTimes(2);
    // The good cached text stays visible while the revalidation is out.
    expect(result.current.get("v1")?.video?.summary).toBe("Old text.");
    await act(async () => {
      calls[1].resolve(video("v1", "New text."));
      await Promise.resolve();
    });
    expect(result.current.get("v1")?.video?.summary).toBe("New text.");
  });

  it("keeps the good text when revalidation fails", async () => {
    const { result } = renderHook(() => useReadings());
    act(() => result.current.load("v1"));
    await act(async () => {
      calls[0].resolve(video("v1"));
      await Promise.resolve();
    });
    act(() => result.current.load("v1"));
    await act(async () => {
      calls[1].reject(new Error("server down"));
      await Promise.resolve();
    });
    expect(result.current.get("v1")).toEqual({ video: video("v1") });
  });

  it("stores an error when a reload of a cached empty summary fails", async () => {
    const { result } = renderHook(() => useReadings());
    act(() => result.current.load("v1"));
    await act(async () => {
      calls[0].resolve(video("v1", "") as Video);
      await Promise.resolve();
    });
    // Make the cached entry a running summary with nothing written yet.
    expect(result.current.get("v1")?.video?.summary).toBe("");

    act(() => result.current.refresh("v1"));
    await act(async () => {
      calls[1].reject(new Error("server down"));
      await Promise.resolve();
    });
    expect(result.current.get("v1")).toEqual({ error: "server down" });
  });

  it("keeps the cached entry identity when revalidation is equal", async () => {
    const { result } = renderHook(() => useReadings());
    act(() => result.current.load("v1"));
    await act(async () => {
      calls[0].resolve(video("v1"));
      await Promise.resolve();
    });
    const first = result.current.get("v1");
    act(() => result.current.refresh("v1"));
    await act(async () => {
      calls[1].resolve(video("v1"));
      await Promise.resolve();
    });
    expect(result.current.get("v1")).toBe(first);
  });

  it("refetches after an in-flight request when a refresh arrives", async () => {
    const { result } = renderHook(() => useReadings());
    act(() => result.current.load("v1"));
    act(() => result.current.refresh("v1"));
    // The plain load's in-flight request is left to settle once.
    expect(getVideo).toHaveBeenCalledTimes(1);

    await act(async () => {
      calls[0].resolve(video("v1", "Old text."));
      await Promise.resolve();
    });
    expect(getVideo).toHaveBeenCalledTimes(2);
    expect(result.current.get("v1")?.video?.summary).toBe("Old text.");

    await act(async () => {
      calls[1].resolve(video("v1", "New text."));
      await Promise.resolve();
    });
    expect(result.current.get("v1")?.video?.summary).toBe("New text.");
  });

  it("drops a response for an id forgotten meanwhile, and keeps the latest", async () => {
    const { result } = renderHook(() => useReadings());
    act(() => result.current.load("v1"));
    act(() => result.current.forget("v1"));
    await act(async () => {
      calls[0].resolve(video("v1", "Stale."));
      await Promise.resolve();
    });
    expect(result.current.get("v1")).toBeUndefined();

    act(() => result.current.load("v1"));
    act(() => result.current.forget("v1"));
    act(() => result.current.load("v1"));
    expect(getVideo).toHaveBeenCalledTimes(3);
    await act(async () => {
      calls[2].resolve(video("v1", "Newest."));
      await Promise.resolve();
    });
    await act(async () => {
      calls[1].resolve(video("v1", "Older."));
      await Promise.resolve();
    });
    expect(result.current.get("v1")?.video?.summary).toBe("Newest.");
  });

  it("prunes entries no longer in the list and drops their pending responses", async () => {
    const { result } = renderHook(() => useReadings());
    act(() => {
      result.current.load("v1");
      result.current.load("v2");
    });
    await act(async () => {
      calls[0].resolve(video("v1"));
      await Promise.resolve();
    });
    act(() => result.current.prune(new Set(["v2"])));
    expect(result.current.get("v1")).toBeUndefined();
    expect(result.current.get("v2")).toBeUndefined();
    await act(async () => {
      calls[1].resolve(video("v2"));
      await Promise.resolve();
    });
    expect(result.current.get("v2")?.video?.id).toBe("v2");
  });

  it("caches errors but lets the next load ask again", async () => {
    const { result } = renderHook(() => useReadings());
    act(() => result.current.load("v1"));
    await act(async () => {
      calls[0].reject(new Error("video is gone"));
      await Promise.resolve();
    });
    expect(result.current.get("v1")).toEqual({ error: "video is gone" });

    act(() => result.current.load("v1"));
    expect(getVideo).toHaveBeenCalledTimes(2);
    // The error entry is replaced by the new load, not shown as fresh.
    expect(result.current.get("v1")).toBeUndefined();
    await act(async () => {
      calls[1].resolve(video("v1"));
      await Promise.resolve();
    });
    expect(result.current.get("v1")).toEqual({ video: video("v1") });
  });

  it("does not update after unmount", async () => {
    const error = vi.spyOn(console, "error").mockImplementation(() => {});
    try {
      const { result, unmount } = renderHook(() => useReadings());
      act(() => result.current.load("v1"));
      unmount();
      await act(async () => {
        calls[0].resolve(video("v1"));
        await Promise.resolve();
      });
      expect(error).not.toHaveBeenCalled();
    } finally {
      error.mockRestore();
    }
  });
});
