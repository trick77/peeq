import { describe, it, expect, vi, beforeEach } from "vitest";
import { streamAnswer, type AnswerEvent } from "./answer";
import { AuthExpiredError } from "./http";

beforeEach(() => {
  vi.restoreAllMocks();
});

function makeStreamResponse(chunks: string[], status = 200): Response {
  const encoder = new TextEncoder();
  const stream = new ReadableStream<Uint8Array>({
    start(controller) {
      for (const chunk of chunks) controller.enqueue(encoder.encode(chunk));
      controller.close();
    },
  });
  return new Response(stream, { status });
}

function frames(...f: string[]) {
  return f.map((x) => x + "\n\n");
}

async function collect(): Promise<AnswerEvent[]> {
  const got: AnswerEvent[] = [];
  await streamAnswer("q", (e) => got.push(e));
  return got;
}

describe("streamAnswer", () => {
  it("narrows progress, sources, tokens, trace and done in order", async () => {
    vi.spyOn(globalThis, "fetch").mockResolvedValue(
      makeStreamResponse(
        frames(
          `event: progress\ndata: {"phase":"retrieving","topic":"bike geometry","counting":true}`,
          `event: sources\ndata: {"sources":[{"n":1,"video_id":"v1","title":"T","start_seconds":5,"kind":"transcript"}]}`,
          `event: token\ndata: {"text":"Yes — "}`,
          `event: trace\ndata: {"stages":[{"key":"answer","ms":4800,"tool":"glm-5.3-flash","kind":"model"}]}`,
          `event: done\ndata: {"reason":"stop"}`,
        ),
      ),
    );
    const got = await collect();
    expect(got.map((e) => e.type)).toEqual([
      "progress",
      "sources",
      "token",
      "trace",
      "done",
    ]);
    expect(got[0]).toMatchObject({ topic: "bike geometry" });
    expect(got[1]).toMatchObject({ sources: [{ n: 1, video_id: "v1" }] });
    expect(got[2]).toMatchObject({ text: "Yes — " });
  });

  // coverage feeds the "Also in your library" tier: a frame that omits it must
  // still parse to an empty list — Search filters it, and filtering undefined
  // throws.
  it("defaults missing sources and coverage to empty lists", async () => {
    vi.spyOn(globalThis, "fetch").mockResolvedValue(
      makeStreamResponse(frames(`event: sources\ndata: {}`)),
    );
    const got = await collect();
    expect(got[0]).toMatchObject({
      type: "sources",
      sources: [],
      coverage: [],
    });
  });

  it("surfaces an error frame without rejecting", async () => {
    vi.spyOn(globalThis, "fetch").mockResolvedValue(
      makeStreamResponse(
        frames(
          `event: error\ndata: {"error":"answer unavailable"}`,
          `event: done\ndata: {"reason":"stop"}`,
        ),
      ),
    );
    const got = await collect();
    expect(got.map((e) => e.type)).toEqual(["error", "done"]);
    expect(got[0]).toMatchObject({ message: "answer unavailable" });
  });

  it("rejects with AuthExpiredError on 401", async () => {
    vi.spyOn(globalThis, "fetch").mockResolvedValue(
      makeStreamResponse([], 401),
    );
    await expect(streamAnswer("q", () => {})).rejects.toBeInstanceOf(
      AuthExpiredError,
    );
  });

  // An empty trace is not worth a render — the panel would show a "How this was
  // answered" disclosure over nothing.
  it("drops a trace frame carrying no stages", async () => {
    vi.spyOn(globalThis, "fetch").mockResolvedValue(
      makeStreamResponse(
        frames(
          `event: trace\ndata: {"stages":[]}`,
          `event: done\ndata: {"reason":"stop"}`,
        ),
      ),
    );
    const got = await collect();
    expect(got.map((e) => e.type)).toEqual(["done"]);
  });
});
