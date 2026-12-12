import { describe, it, expect } from "vitest";
import {
  answerParts,
  citedInOrder,
  groupCited,
  stripListMarkers,
} from "./answerSources";
import type { AnswerSource, AnswerVideo } from "./api/answer";

function src(n: number, over: Partial<AnswerSource> = {}): AnswerSource {
  return {
    n,
    video_id: `v${n}`,
    title: `Video ${n}`,
    channel_name: "ch",
    start_seconds: n * 10,
    kind: "transcript",
    snippet: `snippet ${n}`,
    ...over,
  };
}

function vid(id: string): AnswerVideo {
  return {
    id,
    title: `Video ${id}`,
    channel_id: "c",
    channel_name: "ch",
    duration_seconds: 600,
    has_thumbnail: true,
    status: "downloaded",
  };
}

describe("citedInOrder", () => {
  // The reported bug: the model cited [2] [4] [5] and the page showed twelve
  // sources numbered 1..12, so the answer read as though it were skipping
  // evidence the reader could see.
  it("renumbers from 1 in order of first mention", () => {
    const got = citedInOrder("A[4] then B[2].", [src(1), src(2), src(4)]);
    expect(got.map((s) => [s.n, s.display])).toEqual([
      [4, 1],
      [2, 2],
    ]);
  });

  // The number names the video, so a second passage from a video already cited
  // reuses its number instead of claiming the next one.
  it("numbers by video, not by passage", () => {
    const got = citedInOrder("A[1] B[2] C[3]", [
      src(1, { video_id: "va" }),
      src(2, { video_id: "va" }),
      src(3, { video_id: "vb" }),
    ]);
    expect(got.map((s) => [s.n, s.display])).toEqual([
      [1, 1],
      [2, 1],
      [3, 2],
    ]);
  });

  // A number with no source behind it is text the model produced, not a
  // citation — so it claims no display number and shifts nothing.
  it("ignores a citation to a source that does not exist", () => {
    const got = citedInOrder("Real[1] and invented[9].", [src(1), src(2)]);
    expect(got.map((s) => [s.n, s.display])).toEqual([[1, 1]]);
  });

  // Numbering has to be stable as text arrives.
  it("keeps earlier numbers fixed as the answer grows", () => {
    const sources = [src(1), src(2), src(3)];
    const first = citedInOrder("A[3]", sources);
    const later = citedInOrder("A[3] then B[1] then C[2]", sources);
    expect(later[0]).toEqual(first[0]);
    expect(later.map((s) => s.n)).toEqual([3, 1, 2]);
  });
});

describe("answerParts", () => {
  // Sources 1 and 2 are two moments of one video, so both marks draw the same
  // numeral; side by side the pair read as a typo, or as eleven.
  const oneVideo = [
    src(1, { video_id: "va", start_seconds: 70 }),
    src(2, { video_id: "va", start_seconds: 640 }),
  ];
  const twoVideos = [src(1, { video_id: "va" }), src(3, { video_id: "vb" })];

  function shape(text: string, sources: AnswerSource[], streaming = false) {
    return answerParts(text, sources, streaming).map((p) =>
      p.kind === "text" ? p.text : `[${p.source.display}]`,
    );
  }

  it.each<[string, string, AnswerSource[], string[]]>([
    [
      "collapses two passages of one video cited back to back",
      "Hardest stages[1][2].",
      oneVideo,
      ["Hardest stages.", "[1]"],
    ],
    [
      "keeps repeated numerals that prose separates",
      "Early on[1], and later[2].",
      oneVideo,
      ["Early on,", "[1]", " and later.", "[1]"],
    ],
    [
      "puts a descending run in ascending order",
      "Alpha[1]. Beta[3][1].",
      twoVideos,
      ["Alpha.", "[1]", " Beta.", "[1]", "[2]"],
    ],
    [
      "does not collapse across a line break",
      "Hardest stages[1]\n\n[2] and more.",
      oneVideo,
      ["Hardest stages", "[1]", "\n\n", "[1]", " and more."],
    ],
    [
      "leaves an unknown marker as literal text",
      "Real[1] invented[9].",
      [src(1)],
      ["Real", "[1]", " invented[9]."],
    ],
    [
      "moves a mark past the full stop it was written before",
      "Hardest stages [1]. Then more.",
      oneVideo,
      ["Hardest stages.", "[1]", " Then more."],
    ],
  ])("%s", (_, text, sources, want) => {
    expect(shape(text, sources)).toEqual(want);
  });

  // The mark that survives a collapse is the FIRST of the run, so it seeks
  // where the reader's eye was told to look.
  it("keeps the first mark's seek when collapsing", () => {
    const mark = answerParts("Hardest stages[1][2].", oneVideo).find(
      (p) => p.kind === "cite",
    )!;
    expect(mark.kind === "cite" && mark.source.start_seconds).toBe(70);
  });

  // While the answer streams, a mark with nothing after it is held back: the
  // character that decides its side of the stop has not arrived.
  it("holds back a trailing mark while streaming, then places it", () => {
    const streamed = (text: string) => shape(text, oneVideo, true);
    expect(streamed("Hardest stages [1]")).toEqual(["Hardest stages "]);
    expect(streamed("Hardest stages [1].")).toEqual(["Hardest stages.", "[1]"]);
  });

  // The reported bug, through the whole pipeline: the model bolded a video
  // title and the reader saw the asterisks.
  it("renders bold as a mark rather than as delimiters", () => {
    const parts = answerParts('The **"Why Ontologies"** talk.[1]', [src(1)]);
    const text = parts.map((p) => (p.kind === "text" ? p.text : "")).join("");
    expect(text).not.toContain("*");
    expect(parts).toContainEqual({
      kind: "text",
      text: '"Why Ontologies"',
      mark: "strong",
    });
  });
});

describe("stripListMarkers", () => {
  // The reported bug: the answer body is plain text, so a bulleted list arrives
  // as one paragraph with a hyphen belonging to nothing.
  it("removes a bullet the model opened a line with", () => {
    expect(stripListMarkers("Real stars.[3][4]\n- Hypotheses propose X.")).toBe(
      "Real stars.[3][4]\nHypotheses propose X.",
    );
  });

  it("leaves em dashes and hyphens inside prose alone", () => {
    const text = "It is well-known — and load-bearing — that 3-4 holds.";
    expect(stripListMarkers(text)).toBe(text);
  });

  // Mid-stream the marker's space has not arrived yet.
  it("withholds a trailing marker while streaming", () => {
    expect(stripListMarkers("Real stars.\n-", true)).toBe("Real stars.\n");
    expect(stripListMarkers("Real stars.\n- Hy", true)).toBe("Real stars.\nHy");
  });
});

describe("groupCited", () => {
  it("gathers moments under their video, in citation order", () => {
    const cited = citedInOrder("A[2] B[1] C[3]", [
      src(1, { video_id: "va", start_seconds: 10 }),
      src(2, { video_id: "vb", start_seconds: 20 }),
      src(3, { video_id: "va", start_seconds: 5 }),
    ]);
    const got = groupCited(cited, [vid("va"), vid("vb")]);

    expect(got.map((g) => g.video.id)).toEqual(["vb", "va"]);
    expect(got[1].matches.map((m) => m.start_seconds)).toEqual([10, 5]);
  });
});
