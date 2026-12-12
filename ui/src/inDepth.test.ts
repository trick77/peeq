import { readFileSync } from "node:fs";
import { dirname, resolve } from "node:path";
import { fileURLToPath } from "node:url";
import { describe, it, expect } from "vitest";
import { parseInDepth, readMinutes } from "./inDepth";

// The same sample and expected parse the Go parser reads
// (summarize/indepth_parse_test.go), so the sections a reader sees are the
// sections Ask searches. Directory resolved first, not new URL("../x"): see
// enumsync.test.ts.
const FIXTURE = resolve(
  dirname(fileURLToPath(import.meta.url)),
  "../../backend/internal/summarize/testdata/indepth_parse",
);

describe("parseInDepth lockstep with Go", () => {
  it("parses the shared fixture as the Go parser does", () => {
    const text = readFileSync(`${FIXTURE}.txt`, "utf8");
    const want = JSON.parse(readFileSync(`${FIXTURE}.json`, "utf8"));
    expect(parseInDepth(text)).toEqual(want);
  });
});

describe("parseInDepth", () => {
  it("splits the lead from headed sections and reads their stamps", () => {
    const got = parseInDepth(
      "Lead one.\n\nLead two.\n\n### Flow temperature decides it [4:12]\n\nBody A.\n\n" +
        "### A late point [1:02:05]\nBody B first.\n\nBody B second.",
    );
    expect(got.lead).toEqual(["Lead one.", "Lead two."]);
    expect(got.sections).toEqual([
      {
        heading: "Flow temperature decides it",
        stamp: "4:12",
        seconds: 252,
        body: ["Body A."],
      },
      {
        heading: "A late point",
        stamp: "1:02:05",
        seconds: 3725,
        body: ["Body B first.", "Body B second."],
      },
    ]);
  });

  // The drift a model actually produces: a trailing period, bold markers,
  // round brackets, no space after the hashes. Each still reads as a heading
  // with a seekable stamp, and no markup leaks into the text.
  it.each([
    ["### **Prices rise 20%** [3:05]", "Prices rise 20%"],
    ["### Prices rise 20% (3:05)", "Prices rise 20%"],
    ["### [3:05] Prices rise 20%", "Prices rise 20%"],
  ])("reads %j as a stamped heading", (line, heading) => {
    const got = parseInDepth(`Lead.\n\n${line}\n\nBody.`);
    expect(got.sections).toEqual([
      { heading, stamp: "3:05", seconds: 185, body: ["Body."] },
    ]);
  });
});

describe("readMinutes", () => {
  it("rounds up at 230 words a minute, never below one", () => {
    expect(readMinutes("word")).toBe(1);
    expect(readMinutes(Array(231).fill("w").join(" "))).toBe(2);
    expect(readMinutes(Array(650).fill("w").join(" "))).toBe(3);
  });
});
