import { describe, expect, it } from "vitest";
import { buildOutline, chapterAt, currentRow } from "./chapters";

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
      { chapter: null, points: [{ key: "point-0", ts: 5, text: "a" }] },
    ]);
    expect(buildOutline([], [])).toEqual([]);
  });

  it("keys every row by its kind and its place in time", () => {
    const chapters = [ch(100, "Two"), ch(10, "One")];
    const points = [
      { ts: 100, text: "late" },
      { ts: 5, text: "before" },
    ];
    expect(
      buildOutline(chapters, points).map((e) => [
        e.chapter?.key ?? null,
        e.points.map((p) => p.key),
      ]),
    ).toEqual([
      [null, ["point-0"]],
      ["chap-0", []],
      ["chap-1", ["point-1"]],
    ]);
    // The rows are copies: the API's own objects stay as they came.
    expect(chapters[0]).toEqual(ch(100, "Two"));
    expect(points[0]).toEqual({ ts: 100, text: "late" });
  });
});

describe("currentRow", () => {
  // Unsorted on purpose. In time: point-0 (5), chap-0 (10), point-1 (20),
  // chap-1 (100) and point-2 (100).
  const entries = buildOutline(
    [ch(100, "Two"), ch(10, "One")],
    [
      { ts: 100, text: "on the line" },
      { ts: 5, text: "before" },
      { ts: 20, text: "early" },
    ],
  );

  it.each([
    ["before the first row", 4.9, undefined],
    ["on a loose highlight", 5, "point-0"],
    ["on a chapter", 10, "chap-0"],
    ["between a chapter and its first highlight", 19.9, "chap-0"],
    ["on a highlight", 20, "point-1"],
    ["until the next row", 99.9, "point-1"],
    ["where a chapter and a highlight share the time", 100, "chap-1"],
    ["past the last row", 5000, "chap-1"],
  ])("%s", (_, at, want) => {
    expect(currentRow(entries, at)).toBe(want);
  });

  it("prefers the picked row among those sharing the time", () => {
    expect(currentRow(entries, 100, "point-2")).toBe("point-2");
    expect(currentRow(entries, 100, "chap-1")).toBe("chap-1");
  });

  it("ignores a picked row of another time", () => {
    expect(currentRow(entries, 50, "chap-0")).toBe("point-1");
    expect(currentRow(entries, 50, "point-2")).toBe("point-1");
  });

  it("walks the highlights of a video without chapters", () => {
    const loose = buildOutline(
      [],
      [
        { ts: 30, text: "b" },
        { ts: 5, text: "a" },
      ],
    );
    expect(currentRow(loose, 0)).toBeUndefined();
    expect(currentRow(loose, 10)).toBe("point-0");
    expect(currentRow(loose, 30)).toBe("point-1");
    expect(currentRow([], 30)).toBeUndefined();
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
