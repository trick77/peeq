import { describe, expect, it } from "vitest";
import {
  bitrateLabel,
  codecLabel,
  daysSince,
  etaLabel,
  formatAge,
  formatAgo,
  formatMs,
  formatSize,
  languageLabel,
  resolutionLabel,
  shortWatchLink,
  timeLeft,
  videoLabel,
  watchURL,
  parseSqlUTC,
  formatRuntime,
  formatSubscribers,
  formatYtdlpVersion,
} from "./format";

// Mirrors ytdlp.DisplayVersion: the same rule on both sides of the wire.
describe("formatYtdlpVersion", () => {
  it.each([
    ["2026.10.26", "26.10.2026"],
    ["2026.10.26.1", "26.10.2026-1"],
    ["", ""],
    ["unknown", "unknown"],
    ["2026.13.40", "2026.13.40"],
  ])("%s → %s", (input, want) => {
    expect(formatYtdlpVersion(input)).toBe(want);
  });
});

describe("timeLeft", () => {
  it.each([
    [10, "1 min"],
    [754, "13 min"],
    [3590, "1 h"],
    [3900, "1 h 5 min"],
  ])("%d s → %s", (input, want) => {
    expect(timeLeft(input)).toBe(want);
  });
});

describe("etaLabel", () => {
  it.each([
    ["00:12", "almost done"],
    ["00:41", "about 1 min left"],
    ["12:40", "about 13 min left"],
    ["1:02:03", "about 1 h left"],
    ["Unknown", ""],
    ["", ""],
  ])("%s → %s", (input, want) => {
    expect(etaLabel(input)).toBe(want);
  });
});

// A fixed "now" so the relative output is deterministic. daysSince floors whole
// days, so each case picks a day offset squarely inside its bucket.
const NOW = new Date("2026-07-24T12:00:00Z");
const daysAgo = (n: number) =>
  new Date(NOW.getTime() - n * 86400000).toISOString();

describe("formatAgo / formatAge", () => {
  // Twelve months is a year and has to read as one in both spellings.
  it.each([
    [-3, "today", "today"],
    [1, "1 day ago", "1 d ago"],
    [29, "29 days ago", "29 d ago"],
    [30, "1 month ago", "1 mo ago"],
    [344, "11 months ago", "11 mo ago"],
    [345, "1 year ago", "1 y ago"],
    [740, "2 years ago", "2 y ago"],
  ])("%i days → %s / %s", (days, ago, age) => {
    expect(formatAgo(daysAgo(days), NOW)).toBe(ago);
    expect(formatAge(daysAgo(days), NOW)).toBe(age);
  });

  // The channel header's stat cell must not collapse, so formatAge says unknown
  // with an em dash, not an empty string.
  it("spells unknown input per helper", () => {
    expect(formatAgo(undefined, NOW)).toBe("");
    expect(formatAge(undefined, NOW)).toBe("—");
    expect(formatAge("not-a-date", NOW)).toBe("—");
  });
});

// downloaded_at and watched_at arrive as SQLite's datetime('now') — UTC with a
// space and no zone marker. JS parses that shape as LOCAL time, so without
// normalization the age is off by the viewer's UTC offset.
describe("backend timestamp shape", () => {
  const sqlite = (ms: number) =>
    new Date(NOW.getTime() - ms).toISOString().replace("T", " ").slice(0, 19);

  it("reads a space-separated stamp as UTC, not local time", () => {
    expect(formatAgo(sqlite(86400000), NOW)).toBe("1 day ago");
    expect(daysSince(sqlite(5 * 86400000), NOW)).toBe(5);
    // The day boundary is where a misparse actually shows.
    expect(formatAgo(sqlite(23 * 3600000), NOW)).toBe("today");
  });

  it("parseSqlUTC reads the SQLite form as UTC and never throws", () => {
    expect(parseSqlUTC("2026-03-01 09:00:00").toISOString()).toBe(
      "2026-03-01T09:00:00.000Z",
    );
    expect(Number.isNaN(parseSqlUTC("soon").getTime())).toBe(true);
  });
});

// The wire carries ffprobe's raw values so these mappings are the only place
// display wording lives.
describe("media labels", () => {
  it("codecLabel names codecs, collapses aliases, falls back to the raw name", () => {
    expect(codecLabel("h264")).toBe("H.264");
    expect(codecLabel("avc1")).toBe("H.264");
    expect(codecLabel("mp4a")).toBe("AAC");
    expect(codecLabel("someneWcodec")).toBe("SOMENEWCODEC");
    expect(codecLabel(undefined)).toBe("");
  });

  // Matched exactly, not by threshold: a `>= 2160` test labels an 8K file "4K".
  it("resolutionLabel names 4K/8K exactly and nothing else", () => {
    expect(resolutionLabel(1080)).toBe("1080p");
    expect(resolutionLabel(2160)).toBe("4K");
    expect(resolutionLabel(4320)).toBe("8K");
    expect(resolutionLabel(2880)).toBe("2880p");
    expect(resolutionLabel(0)).toBe("");
  });

  it("bitrateLabel switches units and says nothing it cannot know", () => {
    expect(bitrateLabel(432013312, 2052)).toBe("1.7 Mbps");
    expect(bitrateLabel(6 * 1024 * 1024, 600)).toBe("84 kbps");
    expect(bitrateLabel(undefined, 2052)).toBe("");
    expect(bitrateLabel(432013312, 0)).toBe("");
  });

  // Intl.DisplayNames throws on a malformed tag rather than returning null.
  it("languageLabel names a tag and falls back to it rather than throwing", () => {
    expect(languageLabel("en")).toBe("English");
    expect(languageLabel("!!")).toBe("!!");
  });
});

describe("numbers", () => {
  it("formatRuntime shows minutes below an hour, whole hours above", () => {
    expect(formatRuntime(45 * 60)).toBe("45 min");
    expect(formatRuntime(2 * 3600 + 1800)).toBe("3 h");
  });

  it("formatSubscribers renders the way YouTube does", () => {
    expect(formatSubscribers(0)).toBe("—");
    expect(formatSubscribers(812)).toBe("812");
    expect(formatSubscribers(7_200)).toBe("7.2K");
    expect(formatSubscribers(999_999)).toBe("1M");
  });

  // The stat strip drops a column whose value is empty, so an unknown size
  // has to read as empty rather than "0 B".
  it("formatSize scales units and renders nothing for a missing size", () => {
    expect(formatSize(3 * 1024 ** 4)).toBe("3.0 TB");
    expect(formatSize(412 * 1024 ** 2)).toBe("412 MB");
    expect(formatSize(0)).toBe("");
  });

  // formatDuration takes SECONDS and renders clock time, so every trace step
  // would print as "0:00" without this.
  it("formatMs renders step times", () => {
    expect(formatMs(40)).toBe("40ms");
    expect(formatMs(4800)).toBe("4.8s");
    expect(formatMs(NaN)).toBe("0ms");
  });
});

// The title slot for a video added by URL, queued before anything is known
// about it. Pending drives the pulse, and a pulse means work is happening.
describe("videoLabel", () => {
  it.each([
    ["Real title", "failed", "Real title", false],
    ["", undefined, "Reading details from YouTube", true],
    ["", "stalled", "Waiting to read details", false],
    ["", "failed", "Details unavailable", false],
  ] as const)("%j (%s) → %s", (title, st, text, pending) => {
    const label = videoLabel(title, st);
    expect(label.text).toBe(text);
    expect(label.pending).toBe(pending);
  });
});

describe("watchURL / shortWatchLink", () => {
  it("builds a watch URL and its short display form from an id", () => {
    expect(watchURL("aircAruvnKk")).toBe(
      "https://www.youtube.com/watch?v=aircAruvnKk",
    );
    expect(shortWatchLink("aircAruvnKk")).toBe("youtu.be/aircAruvnKk");
  });
});
