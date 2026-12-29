import { beforeEach, describe, expect, it } from "vitest";
import { render, screen } from "@testing-library/react";
import { useCallback, useState } from "react";
import { holdsWheel, useHoldWheel } from "./useHoldWheel";

const TOP = { scrollTop: 0, scrollHeight: 500, clientHeight: 100 };
const MIDDLE = { ...TOP, scrollTop: 200 };
const BOTTOM = { ...TOP, scrollTop: 400 };
const SHORT = { scrollTop: 0, scrollHeight: 100, clientHeight: 100 };

const DOWN = { deltaX: 0, deltaY: 100, ctrlKey: false, shiftKey: false };
const UP = { ...DOWN, deltaY: -100 };

describe("holdsWheel", () => {
  it.each([
    ["down in the middle", DOWN, MIDDLE, false],
    ["up in the middle", UP, MIDDLE, false],
    ["down at the bottom", DOWN, BOTTOM, true],
    ["up at the bottom", UP, BOTTOM, false],
    ["up at the top", UP, TOP, true],
    ["down at the top", DOWN, TOP, false],
    [
      "down a fraction short of the bottom",
      DOWN,
      { ...TOP, scrollTop: 399.4 },
      true,
    ],
    ["up a fraction short of the top", UP, { ...TOP, scrollTop: 0.6 }, true],
    ["down with 2px left", DOWN, { ...TOP, scrollTop: 398 }, false],
    ["down over a short box", DOWN, SHORT, false],
    ["up over a short box", UP, SHORT, false],
    [
      "down over a box too tall by a rounding",
      DOWN,
      { ...SHORT, scrollHeight: 101 },
      false,
    ],
    ["zooming with ctrl", { ...DOWN, ctrlKey: true }, BOTTOM, false],
    ["sideways with shift", { ...DOWN, shiftKey: true }, BOTTOM, false],
    ["mostly sideways", { ...DOWN, deltaX: -101 }, BOTTOM, false],
    ["mostly down", { ...DOWN, deltaX: 99 }, BOTTOM, true],
    ["not moving", { ...DOWN, deltaY: 0 }, BOTTOM, false],
  ])("%s", (_, wheel, box, held) => {
    expect(holdsWheel(wheel, box)).toBe(held);
  });
});

// jsdom has no layout: what the box reports is set here.
let size: typeof TOP;
beforeEach(() => {
  size = BOTTOM;
});

function Box({ shown = true }: { shown?: boolean }) {
  const [el, setEl] = useState<HTMLElement | null>(null);
  useHoldWheel(el);
  // Stable, or React would detach and attach it on every render.
  const attach = useCallback((node: HTMLElement | null) => {
    if (node)
      for (const key of ["scrollTop", "scrollHeight", "clientHeight"] as const)
        Object.defineProperty(node, key, { get: () => size[key] });
    setEl(node);
  }, []);
  return shown ? (
    <div data-testid="box" ref={attach}>
      <p>row</p>
    </div>
  ) : null;
}

// wheel turns the wheel over `el` and says whether the page was kept from it.
function wheel(el: Element, deltaY: number) {
  const event = new WheelEvent("wheel", {
    deltaY,
    cancelable: true,
    bubbles: true,
  });
  el.dispatchEvent(event);
  return event.defaultPrevented;
}

describe("useHoldWheel", () => {
  it("holds a wheel over a row once the box is at its end", () => {
    render(<Box />);
    const row = screen.getByText("row");

    expect(wheel(row, 100)).toBe(true);
    expect(wheel(row, -100)).toBe(false);
  });

  it("reads where the box is at every wheel", () => {
    render(<Box />);
    const box = screen.getByTestId("box");

    size = MIDDLE;
    expect(wheel(box, 100)).toBe(false);
    size = BOTTOM;
    expect(wheel(box, 100)).toBe(true);
  });

  it("lets go of a box that is gone", () => {
    const { rerender } = render(<Box />);
    const box = screen.getByTestId("box");
    expect(wheel(box, 100)).toBe(true);

    rerender(<Box shown={false} />);

    expect(wheel(box, 100)).toBe(false);
  });

  it("lets go of the box on unmount", () => {
    const { unmount } = render(<Box />);
    const box = screen.getByTestId("box");
    expect(wheel(box, 100)).toBe(true);

    unmount();

    expect(wheel(box, 100)).toBe(false);
  });

  it("leaves a wheel alone that a row has taken already", () => {
    render(<Box />);
    const row = screen.getByText("row");
    row.addEventListener("wheel", (event) => event.preventDefault());
    const event = new WheelEvent("wheel", {
      deltaY: 100,
      cancelable: true,
      bubbles: true,
    });
    let calls = 0;
    const prevent = event.preventDefault.bind(event);
    event.preventDefault = () => {
      calls++;
      prevent();
    };

    row.dispatchEvent(event);

    expect(event.defaultPrevented).toBe(true);
    expect(calls).toBe(1);
  });
});
