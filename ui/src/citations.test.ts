import { describe, it, expect } from "vitest";
import { splitCitations } from "./citations";

const known = new Set([1, 2, 3]);

const textOf = (parts: ReturnType<typeof splitCitations>) =>
  parts.map((p) => (p.kind === "text" ? p.text : "")).join("");

describe("splitCitations", () => {
  it("pulls a citation out of its surroundings", () => {
    expect(splitCitations("Attia says so[1] here.", known)).toEqual([
      { kind: "text", text: "Attia says so" },
      { kind: "cite", n: 1 },
      { kind: "text", text: " here." },
    ]);
  });

  // A hallucinated marker must render as the characters produced rather than
  // as a link to nothing.
  it("leaves an unknown citation number as literal text", () => {
    const got = splitCitations("claim[9] here", known);
    expect(got.some((p) => p.kind === "cite")).toBe(false);
    expect(textOf(got)).toBe("claim[9] here");
  });

  // Mid-stream, a citation arrives one character at a time. Rendering the
  // partial marker would flash a raw bracket and then swallow it a frame later.
  it("withholds an incomplete trailing marker", () => {
    for (const partial of ["as shown[", "as shown[1", "as shown[12"]) {
      expect(textOf(splitCitations(partial, known))).toBe("as shown");
    }
  });

  // A stray "[" earlier in the answer must not consume the "]" that closes a
  // real marker further along.
  it("still links a citation after an unmatched bracket", () => {
    const got = splitCitations("an aside [ and so[1] here", known);
    expect(got.filter((p) => p.kind === "cite")).toEqual([
      { kind: "cite", n: 1 },
    ]);
    expect(textOf(got)).toBe("an aside [ and so here");
  });
});
