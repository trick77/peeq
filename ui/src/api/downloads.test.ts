import { describe, it, expect, vi, beforeEach } from "vitest";
import {
  addDownload,
  InvalidUrlError,
  pauseYoutube,
  resumeYoutube,
} from "./downloads";

beforeEach(() => {
  vi.restoreAllMocks();
});

describe("downloads api", () => {
  it("addDownload posts the url and fills in attempts: 0", async () => {
    const f = vi.spyOn(globalThis, "fetch").mockResolvedValue(
      new Response(
        JSON.stringify({
          job_id: 1,
          video_id: "v1",
          state: "queued",
          priority: 0,
        }),
        { status: 201 },
      ),
    );
    const job = await addDownload("https://youtu.be/v1");
    const [url, init] = f.mock.calls[0];
    expect(url).toBe("/api/downloads");
    expect(JSON.parse(init!.body as string)).toEqual({
      url: "https://youtu.be/v1",
    });
    expect(job).toMatchObject({ job_id: 1, attempts: 0 });
  });

  it("addDownload throws InvalidUrlError carrying the server's message on a 400", async () => {
    vi.spyOn(globalThis, "fetch").mockResolvedValue(
      new Response(JSON.stringify({ error: "playlists are not supported" }), {
        status: 400,
      }),
    );
    const err = await addDownload("https://youtu.be/playlist").catch(
      (e: unknown) => e,
    );
    expect(err).toBeInstanceOf(InvalidUrlError);
    expect((err as Error).message).toBe("playlists are not supported");
  });

  // The YouTube kill switch: both directions POST and resolve on an empty 202.
  it("pauseYoutube and resumeYoutube POST to the kill-switch endpoints", async () => {
    const f = vi
      .spyOn(globalThis, "fetch")
      .mockImplementation(async () => new Response(null, { status: 202 }));
    await expect(pauseYoutube()).resolves.toBeUndefined();
    await resumeYoutube();
    expect(f.mock.calls.map(([url, init]) => [url, init!.method])).toEqual([
      ["/api/youtube/pause", "POST"],
      ["/api/youtube/resume", "POST"],
    ]);
  });
});
