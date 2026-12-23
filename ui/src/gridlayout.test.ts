import { readFileSync } from "node:fs";
import { dirname, resolve } from "node:path";
import { fileURLToPath } from "node:url";
import { describe, expect, it } from "vitest";

// The grid column rules are pinned by reading index.css, not by rendering —
// jsdom does no layout, so a component test cannot see a track resolve to the
// wrong width, which is exactly how this regressed unnoticed.
//
// The bug: `repeat(3, 1fr)` is `repeat(3, minmax(auto, 1fr))`, and that `auto`
// floor is each item's min-content width. A `white-space: nowrap` byline made
// every column grow to fit its OWN content: on an iPad three tracks measured
// 303 / 332 / 282px and the grid overflowed the page. See the block comment
// above `.grid` in index.css.
//
// Resolving the directory before joining follows enumsync.test.ts: the literal
// `new URL("../x", import.meta.url)` shape is statically rewritten by Vite into
// an asset URL under jsdom, which then fails fileURLToPath.
const HERE = dirname(fileURLToPath(import.meta.url));
const CSS = readFileSync(resolve(HERE, "./index.css"), "utf8");

// Every grid-template-columns declaration that applies to `selector`, base rule
// and responsive step-downs alike: an override is the easiest place for a bare
// `1fr` to survive a fix to the base rule.
function columnRules(selector: string): string[] {
  const escaped = selector.replace(/[.*+?^${}()|[\]\\]/g, "\\$&");
  const re = new RegExp(
    `${escaped}\\s*\\{[^}]*?grid-template-columns:\\s*([^;]+);`,
    "g",
  );
  return [...CSS.matchAll(re)].map((m) => m[1].trim());
}

describe("grid tracks", () => {
  it.each([".grid", ".setrow"])(
    "clamps every %s track's floor to 0",
    (selector) => {
      const rules = columnRules(selector);
      expect(rules.length).toBeGreaterThan(0);
      for (const rule of rules) {
        const floors = [...rule.matchAll(/minmax\(\s*([^,)]+)\s*,/g)].map((m) =>
          m[1].trim(),
        );
        expect(floors.length).toBeGreaterThan(0);
        for (const floor of floors) expect(floor).toBe("0");
        // A `1fr` OUTSIDE a minmax() is shorthand for minmax(auto, 1fr).
        expect(rule.replace(/minmax\([^)]*\)/g, "")).not.toContain("1fr");
      }
    },
  );
});

// The folded strip hides everything past one row, and .grid decides how long a
// row is. The two lists of steps drifting apart leaves a card alone in a second
// row, or a hole at the end of the first.
describe("the folded Continue strip", () => {
  const steps = (re: RegExp) =>
    new Map([...CSS.matchAll(re)].map((m) => [m[1], Number(m[2])]));
  const columns = steps(
    /@container gridwrap ([^{]+?) \{\s*\.grid \{\s*grid-template-columns: repeat\((\d), minmax\(0, 1fr\)\)/g,
  );
  const firstHidden = steps(
    /@container gridwrap ([^{]+?) \{\s*\.contgrid\.folded > :nth-child\(n \+ (\d)\),\s*\.contgrid\.folded:not\(:has\(> :nth-child\(\2\)\)\) \+ \.ui-btn \{\s*display: none/g,
  );

  it("ends where the grid's row does", () => {
    expect(columns).toEqual(
      new Map([
        ["(min-width: 1260px)", 4],
        ["(min-width: 1700px)", 5],
        ["(max-width: 939px)", 2],
      ]),
    );
    expect(firstHidden).toEqual(
      new Map([
        ["(min-width: 1700px)", 6],
        ["(min-width: 1260px) and (max-width: 1699px)", 5],
        ["(min-width: 940px) and (max-width: 1259px)", 4],
        ["(min-width: 620px) and (max-width: 939px)", 3],
        // One column: four rows, not one.
        ["(max-width: 619px)", 5],
      ]),
    );
  });
});
