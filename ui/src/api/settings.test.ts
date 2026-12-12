import { describe, it, expect, vi, beforeEach } from "vitest";
import {
  putCookie,
  cookieHealth,
  getAPITokenStatus,
  createAPIToken,
} from "./settings";

beforeEach(() => {
  vi.restoreAllMocks();
});

describe("settings api", () => {
  it("putCookie PUTs the cookie text to /api/settings/cookie", async () => {
    const f = vi
      .spyOn(globalThis, "fetch")
      .mockResolvedValue(new Response(JSON.stringify({}), { status: 200 }));
    await putCookie("SID=abc123");
    const [url, init] = f.mock.calls[0];
    expect(url).toBe("/api/settings/cookie");
    expect(init!.method).toBe("PUT");
    expect(JSON.parse(init!.body as string)).toEqual({ cookie: "SID=abc123" });
  });

  it("cookieHealth and getAPITokenStatus read their own endpoints", async () => {
    const f = vi.spyOn(globalThis, "fetch").mockImplementation(
      async () =>
        new Response(JSON.stringify({ status: "valid", present: true }), {
          status: 200,
        }),
    );
    expect((await cookieHealth()).present).toBe(true);
    await getAPITokenStatus();
    expect(f.mock.calls.map((c) => c[0])).toEqual([
      "/api/cookie/health",
      "/api/settings/token",
    ]);
  });

  it("createAPIToken POSTs to /api/settings/token and returns the plaintext token", async () => {
    const f = vi.spyOn(globalThis, "fetch").mockResolvedValue(
      new Response(
        JSON.stringify({
          token: "secret-token",
          created_at: "2026-07-20T00:00:00Z",
        }),
        { status: 200 },
      ),
    );
    const created = await createAPIToken();
    const [url, init] = f.mock.calls[0];
    expect(url).toBe("/api/settings/token");
    expect(init!.method).toBe("POST");
    expect(created.token).toBe("secret-token");
  });
});
