import { describe, it, expect, vi, beforeEach } from "vitest";
import { streamSSE } from "./stream";
import { AuthExpiredError, onAuthExpired } from "./http";

beforeEach(() => {
  vi.restoreAllMocks();
});

// A Response whose body enqueues each chunk as a separate write — letting tests
// control exactly how frames are split across `reader.read()` calls.
function makeStreamResponse(chunks: (string | Uint8Array)[]): Response {
  const encoder = new TextEncoder();
  const stream = new ReadableStream<Uint8Array>({
    start(controller) {
      for (const chunk of chunks) {
        controller.enqueue(
          typeof chunk === "string" ? encoder.encode(chunk) : chunk,
        );
      }
      controller.close();
    },
  });
  return new Response(stream, { status: 200 });
}

async function collect(chunks: (string | Uint8Array)[]) {
  vi.spyOn(globalThis, "fetch").mockResolvedValue(makeStreamResponse(chunks));
  const onEvent = vi.fn();
  await streamSSE("/api/downloads/stream", onEvent);
  return onEvent.mock.calls.map((c) => c[0]);
}

describe("streamSSE", () => {
  it("reassembles a frame split across chunk boundaries", async () => {
    expect(
      await collect(["event: progr", 'ess\ndata: {"job_id":2}', "\n\n"]),
    ).toEqual([{ event: "progress", data: { job_id: 2 } }]);
  });

  it("skips heartbeats and frames with invalid JSON, keeping the next real one", async () => {
    expect(
      await collect([
        ": heartbeat\n\n",
        "event: progress\ndata: {not json\n\n",
        'event: progress\ndata: {"job_id":4}\n\n',
      ]),
    ).toEqual([{ event: "progress", data: { job_id: 4 } }]);
  });

  // "日" encodes to 3 bytes; a cut inside it only decodes if the decoder
  // carries state across reads.
  it("reassembles a multibyte UTF-8 character split across chunk boundaries", async () => {
    const frame = 'event: progress\ndata: {"name":"日"}\n\n';
    const encoder = new TextEncoder();
    const full = encoder.encode(frame);
    const splitAt =
      encoder.encode(frame.slice(0, frame.indexOf("日"))).length + 1;
    expect(
      await collect([full.slice(0, splitAt), full.slice(splitAt)]),
    ).toEqual([{ event: "progress", data: { name: "日" } }]);
  });

  it("a 401 notifies the auth-expired listener and rejects with AuthExpiredError", async () => {
    vi.spyOn(globalThis, "fetch").mockResolvedValue(
      new Response("", { status: 401 }),
    );
    const listener = vi.fn();
    const off = onAuthExpired(listener);
    try {
      await expect(
        streamSSE("/api/downloads/stream", vi.fn()),
      ).rejects.toBeInstanceOf(AuthExpiredError);
      expect(listener).toHaveBeenCalledTimes(1);
    } finally {
      off();
    }
  });
});
