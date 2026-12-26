import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { act, fireEvent, render, screen } from "@testing-library/react";
import { useCallback, useState } from "react";
import { useScrollEdges } from "./useScrollEdges";

// jsdom has no layout: what the box reports is set here.
let size: { scrollTop: number; scrollHeight: number; clientHeight: number };

// Every live ResizeObserver, with what it watches.
let observers: { targets: Element[]; fire: () => void }[];

beforeEach(() => {
  size = { scrollTop: 0, scrollHeight: 500, clientHeight: 100 };
  observers = [];
  vi.stubGlobal(
    "ResizeObserver",
    class {
      entry: { targets: Element[]; fire: () => void };
      constructor(callback: () => void) {
        this.entry = { targets: [], fire: callback };
        observers.push(this.entry);
      }
      observe(el: Element) {
        this.entry.targets.push(el);
      }
      disconnect() {
        observers = observers.filter((o) => o !== this.entry);
      }
    },
  );
});
afterEach(() => vi.unstubAllGlobals());

const renders = vi.fn();

function Box({ shown = true }: { shown?: boolean }) {
  const [el, setEl] = useState<HTMLElement | null>(null);
  const { above, below } = useScrollEdges(el);
  // Stable, or React would detach and attach it on every render.
  const attach = useCallback((node: HTMLElement | null) => {
    if (node)
      for (const key of ["scrollTop", "scrollHeight", "clientHeight"] as const)
        Object.defineProperty(node, key, { get: () => size[key] });
    setEl(node);
  }, []);
  renders();
  return (
    <>
      <output>{`above ${above}, below ${below}`}</output>
      {shown ? (
        <div data-testid="box" ref={attach}>
          <p>content</p>
        </div>
      ) : null}
    </>
  );
}

const edges = () => screen.getByRole("status").textContent;

describe("useScrollEdges", () => {
  it.each([
    ["at the start", 0, 500, "above false, below true"],
    ["in the middle", 200, 500, "above true, below true"],
    ["at the end", 400, 500, "above true, below false"],
    ["content that fits", 0, 100, "above false, below false"],
    ["within 2px of the start", 2, 500, "above false, below true"],
    ["within 2px of the end", 398, 500, "above true, below false"],
  ])("%s", (_, scrollTop, scrollHeight, want) => {
    size = { scrollTop, scrollHeight, clientHeight: 100 };
    render(<Box />);
    expect(edges()).toBe(want);
  });

  it("follows the scroll position and renders only on a change", () => {
    render(<Box />);
    size.scrollTop = 200;
    fireEvent.scroll(screen.getByTestId("box"));
    expect(edges()).toBe("above true, below true");

    renders.mockClear();
    for (const top of [210, 220, 230]) {
      size.scrollTop = top;
      fireEvent.scroll(screen.getByTestId("box"));
    }
    // React may render once more before it starts to bail out.
    expect(renders.mock.calls.length).toBeLessThanOrEqual(1);
  });

  it("notices a new size of the box or its content", () => {
    render(<Box />);
    const box = screen.getByTestId("box");
    expect(observers.map((o) => o.targets)).toEqual([[box, box.children[0]]]);
    size.scrollHeight = 100;
    act(() => observers[0].fire());
    expect(edges()).toBe("above false, below false");
  });

  it("copes with a box that comes and goes", () => {
    const { rerender, unmount } = render(<Box shown={false} />);
    expect(edges()).toBe("above false, below false");
    rerender(<Box />);
    expect(edges()).toBe("above false, below true");
    rerender(<Box shown={false} />);
    expect(edges()).toBe("above false, below false");
    expect(observers).toEqual([]);
    rerender(<Box />);
    expect(edges()).toBe("above false, below true");
    unmount();
    expect(observers).toEqual([]);
  });

  it("works without ResizeObserver", () => {
    vi.stubGlobal("ResizeObserver", undefined);
    render(<Box />);
    expect(edges()).toBe("above false, below true");
  });
});
