import { describe, it, expect } from "vitest";
import { render } from "@testing-library/react";
import { highlightCue, parseVtt, transcriptFilenameBase } from "./vtt";

// The sound-event stripping rules themselves are exercised from
// Player.test.tsx. The cases below mirror backend/internal/subtitles/vtt_test.go:
// the panel reads from this parser and the summary from that one, so a
// difference here is a difference the user sees.

const texts = (vtt: string) => parseVtt(vtt).map((c) => c.text);
const cue = (text: string) =>
  `WEBVTT\n\n00:00:01.000 --> 00:00:03.000\n${text}\n`;

describe("parseVtt", () => {
  it("reads HH:MM:SS.mmm and the MM:SS.mmm short form", () => {
    expect(
      parseVtt("WEBVTT\n\n01:02:03.000 --> 01:02:05.000\nhello\n"),
    ).toEqual([{ ts: 3723, text: "hello" }]);
    expect(parseVtt("WEBVTT\n\n02:03.500 --> 02:05.000\nhello\n")).toEqual([
      { ts: 123.5, text: "hello" },
    ]);
  });

  // Shared verbatim with TestParseVTTDecodesEntities.
  it("decodes the HTML entities YouTube escapes caption text with", () => {
    const sample =
      "WEBVTT\n\n" +
      "00:00:01.000 --> 00:00:03.000\n" +
      "Tom &amp; Jerry &gt; everything else\n\n" +
      "00:00:03.000 --> 00:00:05.000\n" +
      "He said &quot;don&#39;t&quot; &amp;lt;not a tag&amp;gt;\n\n" +
      "00:00:05.000 --> 00:00:07.000\n" +
      "spaced&nbsp;out words\n";
    expect(texts(sample).join(" ")).toBe(
      'Tom & Jerry > everything else He said "don\'t" ' +
        "&lt;not a tag&gt; spaced out words",
    );
  });
});

describe("parseVtt rolling-window dedup", () => {
  it("drops leading lines that repeat the previous cue's trailing lines", () => {
    const vtt =
      "WEBVTT\n\n" +
      "00:00:01.000 --> 00:00:03.000\nthe titanium frame is\nlighter this year\n\n" +
      "00:00:03.000 --> 00:00:05.000\nlighter this year\nby twelve grams\n\n" +
      "00:00:05.000 --> 00:00:07.000\nby twelve grams\nover the last model\n";
    expect(texts(vtt)).toEqual([
      "the titanium frame is lighter this year",
      "by twelve grams",
      "over the last model",
    ]);
  });

  it("keeps the longest form of a growing cue at its first start time", () => {
    const vtt =
      "WEBVTT\n\n" +
      "00:00:10.000 --> 00:00:12.000\nfirst half\n\n" +
      "00:00:12.000 --> 00:00:14.000\nfirst half and second\n";
    expect(parseVtt(vtt)).toEqual([{ ts: 10, text: "first half and second" }]);
  });

  it("keeps a repeat that comes back later, e.g. a chorus", () => {
    const vtt =
      "WEBVTT\n\n" +
      "00:00:01.000 --> 00:00:03.000\nthe chorus repeats here\n\n" +
      "00:00:03.000 --> 00:00:05.000\nsome unrelated verse line\n\n" +
      "00:00:05.000 --> 00:00:07.000\nthe chorus repeats here\n";
    expect(texts(vtt)).toHaveLength(3);
  });
});

describe("parseVtt speaker markers", () => {
  it("strips the marker, but not a right-shift operator spoken on screen", () => {
    expect(texts(cue(">> Good evening and welcome"))).toEqual([
      "Good evening and welcome",
    ]);
    expect(texts(cue("&gt;&gt; Good evening"))).toEqual(["Good evening"]);
    expect(texts(cue("So you write cout>>x to shift it"))).toEqual([
      "So you write cout>>x to shift it",
    ]);
  });

  // Mirrors TestParseVTTKeepsAnEchoAcrossASpeakerChange: a speaker echoing the
  // words before them is not a rolling window.
  it("keeps an echo across a speaker change", () => {
    expect(
      parseVtt(
        "WEBVTT\n\n00:00:00.000 --> 00:00:03.000\nI think so.\n\n" +
          "00:00:03.000 --> 00:00:06.000\n>> I think so.\n",
      ),
    ).toEqual([
      { ts: 0, text: "I think so." },
      { ts: 3, text: "I think so." },
    ]);
  });
});

describe("transcriptFilenameBase", () => {
  // The video id on peeq IS the YouTube id. An untitled video must not put that
  // in a Downloads folder.
  it("makes a safe name from the title, never from an identifier", () => {
    expect(transcriptFilenameBase("How the CIA writes: a threat!")).toBe(
      "How_the_CIA_writes_a_threat_",
    );
    expect(transcriptFilenameBase("")).toBe("transcript");
  });
});

describe("highlightCue", () => {
  it("wraps every occurrence in <mark>, regex metacharacters escaped", () => {
    const { container } = render(
      <div>{highlightCue("a.b and a.b axb", "a.b")}</div>,
    );
    expect(container.querySelectorAll("mark")).toHaveLength(2);
  });
});
