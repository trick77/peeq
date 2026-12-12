import { describe, it, expect, vi, beforeEach } from "vitest";
import {
  listVideos,
  setResume,
  redownload,
  thumbnailUrl,
  pendingThumbnailUrl,
} from "./videos";

beforeEach(() => {
  vi.restoreAllMocks();
});

describe("videos api", () => {
  it("listVideos builds its query, omitting category=all", async () => {
    const f = vi
      .spyOn(globalThis, "fetch")
      .mockImplementation(async () => new Response("[]", { status: 200 }));
    await listVideos({ filter: "watched", category: "music" });
    expect(f.mock.calls[0][0]).toBe(
      "/api/videos?filter=watched&category=music",
    );
    await listVideos({ filter: "all", category: "all" });
    expect(f.mock.calls[1][0]).toBe("/api/videos?filter=all");
  });

  // No state_version in the body at all when the caller passes none — the
  // backend reads that as "skip the conflict check".
  it("setResume sends state_version only when given one", async () => {
    const f = vi
      .spyOn(globalThis, "fetch")
      .mockImplementation(
        async () =>
          new Response(
            JSON.stringify({ position: 42, state_version: 3, watched: false }),
            { status: 200 },
          ),
      );
    await setResume("v1", 42);
    expect(JSON.parse(f.mock.calls[0][1]!.body as string)).toEqual({
      position: 42,
    });
    await setResume("v1", 42, 7);
    expect(JSON.parse(f.mock.calls[1][1]!.body as string)).toEqual({
      position: 42,
      state_version: 7,
    });
  });

  // The Player branches on exactly this: status 409 means a watched toggle
  // landed elsewhere and its position was refused (issue #97).
  it("setResume rejects with a 409 ApiError when the version is stale", async () => {
    vi.spyOn(globalThis, "fetch").mockResolvedValue(
      new Response(JSON.stringify({ error: "video state changed" }), {
        status: 409,
      }),
    );
    await expect(setResume("v1", 42, 1)).rejects.toMatchObject({ status: 409 });
  });

  it("redownload resolves on an empty 202 body", async () => {
    vi.spyOn(globalThis, "fetch").mockResolvedValue(
      new Response(null, { status: 202 }),
    );
    await expect(redownload("v1")).resolves.toBeUndefined();
  });

  // The version is what lets the backend serve the poster as immutable.
  it("thumbnailUrl encodes the id and appends the version when given one", () => {
    expect(thumbnailUrl("v 1")).toBe("/api/videos/v%201/thumbnail");
    expect(thumbnailUrl("v1", "1700000000")).toBe(
      "/api/videos/v1/thumbnail?v=1700000000",
    );
    expect(pendingThumbnailUrl("p 1", "42")).toBe(
      "/api/pending/p%201/thumbnail?v=42",
    );
  });
});
