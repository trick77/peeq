import { describe, expect, it } from "vitest";
import { buildOutline, chapterAt } from "./chapters";

const ch = (ts: number, title: string) => ({ ts, title, source: "llm" });

describe("buildOutline", () => {
  it("files each highlight under the chapter it falls in", () => {
    const got = buildOutline(
      [ch(10, "One"), ch(100, "Two")],
      [
        { ts: 150, text: "late" },
        { ts: 100, text: "on the line" },
        { ts: 20, text: "early" },
        { ts: 5, text: "before" },
      ],
    );
    expect(
      got.map((e) => [e.chapter?.title ?? null, e.points.map((p) => p.text)]),
    ).toEqual([
      [null, ["before"]],
      ["One", ["early"]],
      ["Two", ["on the line", "late"]],
    ]);
  });

  it("lists highlights alone when there are no chapters", () => {
    expect(buildOutline([], [{ ts: 5, text: "a" }])).toEqual([
      { chapter: null, points: [{ ts: 5, text: "a" }] },
    ]);
    expect(buildOutline([], [])).toEqual([]);
  });
});

describe("chapterAt", () => {
  const list = [ch(10, "One"), ch(100, "Two")];
  it.each([
    [0, undefined],
    [10, "One"],
    [99.9, "One"],
    [100, "Two"],
  ])("at %d s", (at, want) => {
    expect(chapterAt(list, at)?.title).toBe(want);
  });
});
