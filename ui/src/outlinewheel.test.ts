import { readFileSync } from "node:fs";
import { dirname, resolve } from "node:path";
import { fileURLToPath } from "node:url";
import { describe, expect, it } from "vitest";

// The outline beside the video is its own scroll box. A mouse wheel that reaches
// the end of it must stay there: handed on to the page, it moves the video off
// screen. Scroll chaining is the browser's doing and jsdom scrolls nothing, so
// the CSS is read instead, the way tsgutter.test.ts reads its own.
const HERE = dirname(fileURLToPath(import.meta.url));
const CSS = readFileSync(resolve(HERE, "./index.css"), "utf8");

// The media blocks that hold an overscroll rule for the outline, by their query.
const holders = [
  ...CSS.matchAll(
    /@media([^{]*)\{\s*((?:\.playoutline\[[a-z-]+\],?\s*)+)\{([^}]*)\}\s*\}/g,
  ),
]
  .filter(([, , , body]) => /\boverscroll-behavior/.test(body))
  .map(([, query, selectors, body]) => ({
    query: query.trim(),
    selectors: selectors.split(",").map((s) => s.trim()),
    body: body.trim(),
  }));

describe("outline beside the video", () => {
  it("keeps the wheel at its end, while it overflows", () => {
    // Only with more above or below: a short outline has nothing to scroll, and
    // a wheel over it belongs to the page.
    expect(holders.map((h) => h.selectors)).toEqual([
      [".playoutline[data-more-above]", ".playoutline[data-more-below]"],
    ]);
  });

  it("does so for a mouse only", () => {
    // A finger keeps taking the page along once the list ends.
    expect(holders.map((h) => h.query)).toEqual([
      "(hover: hover) and (pointer: fine)",
    ]);
  });

  it("holds it up and down only", () => {
    // The shorthand would hold a sideways swipe too, and the box scrolls no
    // such way: over the outline the swipe would stop going back in history.
    expect(holders.map((h) => h.body)).toEqual([
      "overscroll-behavior-y: contain;",
    ]);
  });

  it("never holds the scroll outside that media block", () => {
    const outside = CSS.replace(/@media[^{]*\{(?:[^{}]*\{[^}]*\})*\s*\}/g, "");
    const rules = [
      ...outside.matchAll(/([^{}]*\.playoutline[^{}]*)\{([^}]*)\}/g),
    ]
      .filter(([, , body]) => /\boverscroll-behavior/.test(body))
      .map(([, sel]) => sel.trim());
    expect(rules).toEqual([]);
  });
});
