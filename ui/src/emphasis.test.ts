import { describe, it, expect } from "vitest";
import { applyEmphasis, type MarkedText } from "./emphasis";

// A citation part, the shape applyEmphasis passes through untouched.
const cite = { kind: "cite" as const, n: 1 };

function text(s: string): MarkedText {
  return { kind: "text", text: s };
}

// The rendered result as the reader sees it: what is on screen, and under which
// mark. Delimiters that survived show up here as characters.
function rendered(parts: ReturnType<typeof applyEmphasis>) {
  return parts.map((p) =>
    p.kind === "text"
      ? [(p as MarkedText).text, (p as MarkedText).mark ?? "plain"]
      : ["·cite·", "cite"],
  );
}

describe("applyEmphasis", () => {
  // The reported bug, verbatim: the model bolded a video title and the reader
  // saw the asterisks.
  it("renders a bolded title as strong with no asterisks", () => {
    const got = applyEmphasis(
      [text('The video **"Why Agentic Systems Need Ontologies"** discusses…')],
      false,
    );
    expect(rendered(got)).toEqual([
      ["The video ", "plain"],
      ['"Why Agentic Systems Need Ontologies"', "strong"],
      [" discusses…", "plain"],
    ]);
  });

  it.each([
    ["a __b__ c", "strong"],
    ["a *b* c", "em"],
    ["a `b` c", "code"],
  ])("renders %s as %s", (input, mark) => {
    expect(rendered(applyEmphasis([text(input)], false))).toEqual([
      ["a ", "plain"],
      ["b", mark],
      [" c", "plain"],
    ]);
  });

  // The reason this runs on the parts rather than on the raw string.
  it("carries a span across a citation", () => {
    const got = applyEmphasis(
      [text("The **Ontologies "), cite, text(" talk** is long.")],
      false,
    );
    expect(rendered(got)).toEqual([
      ["The ", "plain"],
      ["Ontologies ", "strong"],
      ["·cite·", "cite"],
      [" talk", "strong"],
      [" is long.", "plain"],
    ]);
  });

  // The no-flash guarantee: the segments are identical either side of the
  // closing delimiter, so nothing re-runs its fade — and the delimiters are
  // never rendered, even unclosed at settle.
  it("renders a bold span identically before and after its closer", () => {
    const before = rendered(
      applyEmphasis([text("The **Ontologies talk")], true),
    );
    const after = rendered(
      applyEmphasis([text("The **Ontologies talk**")], false),
    );
    expect(before).toEqual([
      ["The ", "plain"],
      ["Ontologies talk", "strong"],
    ]);
    expect(after).toEqual(before);
    expect(
      rendered(applyEmphasis([text("The **Ontologies talk")], false)),
    ).toEqual(before);
  });

  // A single "*" means nothing until its closer arrives.
  it("withholds an unclosed italic while streaming and renders it at settle", () => {
    expect(rendered(applyEmphasis([text("a *b c")], true))).toEqual([
      ["a ", "plain"],
    ]);
    expect(rendered(applyEmphasis([text("a *b c")], false))).toEqual([
      ["a *b c", "plain"],
    ]);
  });

  it("leaves a lone asterisk and a snake_case identifier alone", () => {
    expect(rendered(applyEmphasis([text("5 * 3 = 15")], true))).toEqual([
      ["5 * 3 = 15", "plain"],
    ]);
    expect(
      rendered(applyEmphasis([text("the snake_case name")], true)),
    ).toEqual([["the snake_case name", "plain"]]);
  });

  it("marks a heading line and drops its hashes", () => {
    const got = applyEmphasis(
      [text("Intro.\n## Ontology basics\nThen…")],
      false,
    );
    expect(rendered(got)).toEqual([
      ["Intro.\n", "plain"],
      ["Ontology basics", "heading"],
      ["\nThen…", "plain"],
    ]);
  });

  // One stray delimiter must not bold the rest of the answer.
  it("closes an open span at a newline", () => {
    const got = applyEmphasis([text("a **b\nc d")], false);
    expect(rendered(got)).toEqual([
      ["a ", "plain"],
      ["b", "strong"],
      ["\nc d", "plain"],
    ]);
  });
});
