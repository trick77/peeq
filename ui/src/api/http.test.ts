import { describe, it, expect, vi, afterEach } from "vitest";
import {
  api,
  AuthExpiredError,
  ApiError,
  onAuthExpired,
  notifyAuthExpired,
} from "./http";

const offs: Array<() => void> = [];
const listen = (fn: () => void) => {
  offs.push(onAuthExpired(fn));
  return fn;
};

afterEach(() => {
  vi.unstubAllGlobals();
  for (const off of offs.splice(0)) off();
});

function respond(status: number, body: unknown = {}) {
  const fetchMock = vi
    .fn()
    .mockResolvedValue(new Response(JSON.stringify(body), { status }));
  vi.stubGlobal("fetch", fetchMock);
  return fetchMock;
}

describe("api http client", () => {
  it("a 401 notifies the auth-expired listener once and rejects", async () => {
    respond(401, { error: "unauthorized" });
    const listener = listen(vi.fn());
    await expect(api.get("/api/videos")).rejects.toBeInstanceOf(
      AuthExpiredError,
    );
    expect(listener).toHaveBeenCalledTimes(1);
  });

  it("other non-2xx throws ApiError with the server message, and does not notify", async () => {
    respond(404, { error: "video not found" });
    const listener = listen(vi.fn());
    const err = await api.get("/api/videos/x").catch((e: unknown) => e);
    expect(err).toBeInstanceOf(ApiError);
    expect(err).toMatchObject({ status: 404, message: "video not found" });
    expect(listener).not.toHaveBeenCalled();
  });

  it("api.post sends a JSON body and the given method", async () => {
    const fetchMock = respond(200, { ok: true });
    await api.post("/api/downloads", { url: "https://example.com" });
    expect(fetchMock).toHaveBeenCalledWith(
      "/api/downloads",
      expect.objectContaining({
        method: "POST",
        headers: { "Content-Type": "application/json" },
        body: JSON.stringify({ url: "https://example.com" }),
      }),
    );
  });

  it("the returned unsubscribe stops notifications", () => {
    const first = vi.fn();
    const off = onAuthExpired(first);
    off();
    notifyAuthExpired();
    expect(first).not.toHaveBeenCalled();
  });
});
