import { describe, it, expect, vi, beforeEach } from "vitest";
import {
  createShare,
  getSharedVideo,
  shareStreamUrl,
  shareThumbnailUrl,
  shareSubtitlesUrl,
} from "./share";

beforeEach(() => {
  vi.restoreAllMocks();
});

describe("share api", () => {
  it("createShare POSTs the chosen ttl", async () => {
    const f = vi.spyOn(globalThis, "fetch").mockResolvedValue(
      new Response(JSON.stringify({ shared: true, token: "t" }), {
        status: 200,
      }),
    );
    const res = await createShare("v1", "7d");
    const [url, init] = f.mock.calls[0];
    expect(url).toBe("/api/videos/v1/share");
    expect(init?.method).toBe("POST");
    expect(JSON.parse(String(init?.body))).toEqual({ ttl: "7d" });
    expect(res.token).toBe("t");
  });

  it("getSharedVideo GETs the public token endpoint, encoding the token", async () => {
    const f = vi
      .spyOn(globalThis, "fetch")
      .mockResolvedValue(
        new Response(JSON.stringify({ title: "Hi" }), { status: 200 }),
      );
    await getSharedVideo("tok/1");
    expect(f.mock.calls[0][0]).toBe("/api/s/tok%2F1");
  });

  it("builds the public media URLs under the token, encoding it", () => {
    expect(shareStreamUrl("a b")).toBe("/api/s/a%20b/stream");
    expect(shareThumbnailUrl("a b")).toBe("/api/s/a%20b/thumbnail");
    expect(shareSubtitlesUrl("a b")).toBe("/api/s/a%20b/subtitles");
    expect(shareThumbnailUrl("tok", "42")).toBe("/api/s/tok/thumbnail?v=42");
  });

  it("getSharedVideo rejects on a dead (404) link", async () => {
    vi.spyOn(globalThis, "fetch").mockResolvedValue(
      new Response("{}", { status: 404 }),
    );
    await expect(getSharedVideo("dead")).rejects.toThrow();
  });
});
