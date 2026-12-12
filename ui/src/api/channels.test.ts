import { describe, it, expect, vi, beforeEach } from "vitest";
import {
  addChannel,
  updateChannel,
  refreshChannel,
  channelAvatarUrl,
  skipScheduledScan,
} from "./channels";
import { CookieRequiredError } from "./downloads";

beforeEach(() => {
  vi.restoreAllMocks();
});

describe("channels api", () => {
  it("addChannel posts url + subscribe", async () => {
    const f = vi
      .spyOn(globalThis, "fetch")
      .mockResolvedValue(
        new Response(
          JSON.stringify({ id: "UC1", name: "One", subscribed: true }),
          { status: 201 },
        ),
      );
    await addChannel("https://www.youtube.com/@x", true);
    const [url, init] = f.mock.calls[0];
    expect(url).toContain("/api/channels");
    expect(JSON.parse(init!.body as string)).toEqual({
      url: "https://www.youtube.com/@x",
      subscribe: true,
    });
  });

  it("updateChannel PUTs the patch body to /api/channels/{id}", async () => {
    const f = vi
      .spyOn(globalThis, "fetch")
      .mockResolvedValue(
        new Response(JSON.stringify({ id: "UC1" }), { status: 200 }),
      );
    await updateChannel("UC1", { autodownload: true });
    const [url, init] = f.mock.calls[0];
    expect(url).toBe("/api/channels/UC1");
    expect(init!.method).toBe("PUT");
    expect(JSON.parse(init!.body as string)).toEqual({ autodownload: true });
  });

  it("refreshChannel maps a 409 to CookieRequiredError", async () => {
    vi.spyOn(globalThis, "fetch").mockResolvedValue(
      new Response(JSON.stringify({ error: "cookie required" }), {
        status: 409,
      }),
    );
    await expect(refreshChannel("UC1")).rejects.toBeInstanceOf(
      CookieRequiredError,
    );
  });

  // Versioned artwork is what makes a weekly metadata refresh visible at once.
  it("channelAvatarUrl encodes the id and appends the version", () => {
    expect(channelAvatarUrl("UC 1", "42")).toBe(
      "/api/channels/UC%201/avatar?v=42",
    );
  });

  // A bare skip sends no body at all. `{"at": ""}` would read to the handler as
  // an explicit instant rather than "you pick" — skipping vs pinning.
  it("skipScheduledScan posts no body when no instant is given", async () => {
    const f = vi
      .spyOn(globalThis, "fetch")
      .mockResolvedValue(
        new Response(
          JSON.stringify({ status: "skipped", at: "", previous_at: "" }),
          { status: 200 },
        ),
      );
    await skipScheduledScan("UC1");
    const [url, init] = f.mock.calls[0];
    expect(url).toBe("/api/channels/UC1/skip-scan");
    expect(init!.body).toBeUndefined();
  });
});
