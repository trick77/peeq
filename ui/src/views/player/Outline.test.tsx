import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { fireEvent, render, screen } from "@testing-library/react";
import { buildOutline } from "./chapters";
import { Outline } from "./Outline";
import { OUTLINE_FADE, followTop } from "./useFollowRow";

const entries = buildOutline(
  [
    { ts: 0, title: "Crossing", source: "llm" },
    { ts: 100, title: "Low water", source: "llm" },
  ],
  [
    { ts: 100, text: "It stops the ferry." },
    { ts: 150, text: "It starts again." },
  ],
);

const marked = () =>
  [...document.querySelectorAll("[aria-current]")].map((el) => el.textContent);

describe("Outline", () => {
  it("marks the current row and no other", () => {
    const { rerender } = render(<Outline entries={entries} seek={() => {}} />);
    expect(marked()).toEqual([]);
    rerender(<Outline entries={entries} current="chap-1" seek={() => {}} />);
    expect(marked()).toEqual(["1:40Low water"]);
    rerender(<Outline entries={entries} current="point-0" seek={() => {}} />);
    expect(marked()).toEqual(["1:40It stops the ferry."]);
  });

  it("marks nothing where the rows are text", () => {
    render(<Outline entries={entries} current="chap-1" />);
    expect(screen.queryAllByRole("button")).toEqual([]);
    expect(marked()).toEqual([]);
  });

  it("reports the row clicked and seeks to it", () => {
    const seek = vi.fn();
    const onPick = vi.fn();
    render(<Outline entries={entries} seek={seek} onPick={onPick} />);
    fireEvent.click(screen.getByRole("button", { name: /It stops/ }));
    expect(onPick.mock.calls).toEqual([["point-0"]]);
    expect(seek.mock.calls).toEqual([[100]]);
  });

  it("does neither when the click ended a text selection", () => {
    const seek = vi.fn();
    const onPick = vi.fn();
    render(<Outline entries={entries} seek={seek} onPick={onPick} />);
    const row = screen.getByRole("button", { name: /It stops/ });
    window.getSelection()!.selectAllChildren(row);
    fireEvent.click(row);
    window.getSelection()!.removeAllRanges();
    expect(onPick).not.toHaveBeenCalled();
    expect(seek).not.toHaveBeenCalled();
  });

  it("nests only the highlights that have a chapter", () => {
    const { rerender } = render(<Outline entries={entries} />);
    expect(screen.getByRole("list", { name: "Highlights" })).toHaveClass(
      "under",
    );
    rerender(<Outline entries={buildOutline([], [{ ts: 5, text: "a" }])} />);
    expect(screen.getByRole("list", { name: "Highlights" })).not.toHaveClass(
      "under",
    );
  });

  it("gives the text of every row the class its inset hangs on", () => {
    const { rerender } = render(<Outline entries={entries} />);
    const texts = (selector: string) =>
      [...document.querySelectorAll(selector)].map((el) => el.textContent);
    expect(texts(".outrow > .ts + .tx")).toEqual([
      "Crossing",
      "Low water",
      "It stops the ferry.",
      "It starts again.",
    ]);
    expect(texts("ul.under .outrow.point > .tx")).toEqual([
      "It stops the ferry.",
      "It starts again.",
    ]);
    rerender(<Outline entries={buildOutline([], [{ ts: 5, text: "a" }])} />);
    expect(texts(".outrow.point > .tx")).toEqual(["a"]);
    expect(texts(".under .tx")).toEqual([]);
  });
});

describe("following the marked row", () => {
  const scrollTo = vi.fn();
  // Where each row stands; the box shows 0 to 100 clear of the fade at its
  // edges.
  let tops: Record<string, number>;

  beforeEach(() => {
    tops = { Crossing: 0, "Low water": 40, "It stops": 90, "It starts": 200 };
    scrollTo.mockReset();
    // jsdom has no layout and no Element.scrollTo.
    Element.prototype.scrollTo = scrollTo;
    vi.spyOn(Element.prototype, "getBoundingClientRect").mockImplementation(
      function (this: Element) {
        if (this.matches(".playoutline"))
          return new DOMRect(0, -OUTLINE_FADE, 340, 100 + 2 * OUTLINE_FADE);
        const row = Object.keys(tops).find((t) =>
          this.textContent!.includes(t),
        );
        return new DOMRect(0, row ? tops[row] : 0, 340, 30);
      },
    );
  });
  afterEach(() => {
    vi.restoreAllMocks();
    delete (Element.prototype as Partial<Element>).scrollTo;
  });

  const seek = () => {};
  const beside = (current?: string) => (
    <aside className="playoutline">
      <Outline entries={entries} current={current} seek={seek} />
    </aside>
  );
  const box = () => document.querySelector(".playoutline")!;

  // A plain Event with the type defined on it, so it is readable whether or not
  // jsdom has PointerEvent.
  const pointer = (
    type: "pointerenter" | "pointerleave",
    pointerType: "mouse" | "touch",
  ) =>
    fireEvent(
      box(),
      Object.defineProperty(new Event(type), "pointerType", {
        value: pointerType,
      }),
    );

  // jsdom cannot tell keyboard focus from a click's, so the box's answer to
  // :focus-visible is stubbed: nothing, until the test names a row.
  const stubFocusVisible = () => {
    let focused: Element | null = null;
    const el = box();
    const real = el.querySelector.bind(el);
    vi.spyOn(el, "querySelector").mockImplementation((selector: string) =>
      selector === ":focus-visible" ? focused : real(selector),
    );
    return (row: Element | null) => {
      focused = row;
    };
  };

  it("scrolls the box to a row outside it", () => {
    const { rerender } = render(beside("chap-0"));
    expect(scrollTo).not.toHaveBeenCalled();
    rerender(beside("point-1"));
    expect(scrollTo.mock.calls).toEqual([[{ top: 130, behavior: "smooth" }]]);
  });

  it("scrolls to a row that is only partly visible", () => {
    render(beside("point-0"));
    expect(scrollTo.mock.calls).toEqual([[{ top: 20, behavior: "smooth" }]]);
  });

  it("stays put while the row is visible", () => {
    const { rerender } = render(beside("chap-0"));
    rerender(beside("chap-1"));
    expect(marked()).toEqual(["1:40Low water"]);
    expect(scrollTo).not.toHaveBeenCalled();
  });

  it.each([
    ["top", -10, -10],
    ["bottom", 80, 10],
  ])("scrolls a row out of the fade at the %s edge", (_, at, top) => {
    // Inside the box as a whole, but under its fade.
    tops["Low water"] = at;
    render(beside("chap-1"));
    expect(scrollTo.mock.calls).toEqual([[{ top, behavior: "smooth" }]]);
  });

  it.each([
    ["top", 0],
    ["bottom", 70],
  ])("stays put for a row just clear of the fade at the %s edge", (_, at) => {
    tops["Low water"] = at;
    render(beside("chap-1"));
    expect(marked()).toEqual(["1:40Low water"]);
    expect(scrollTo).not.toHaveBeenCalled();
  });

  it("scrolls nothing outside the box beside the video", () => {
    render(<Outline entries={entries} current="point-1" seek={seek} />);
    expect(marked()).toEqual(["2:30It starts again."]);
    expect(scrollTo).not.toHaveBeenCalled();
  });

  it("waits for the pointer to leave, then catches up", () => {
    const { rerender } = render(beside("chap-0"));
    pointer("pointerenter", "mouse");
    rerender(beside("point-1"));
    expect(marked()).toEqual(["2:30It starts again."]);
    expect(scrollTo).not.toHaveBeenCalled();
    pointer("pointerleave", "mouse");
    expect(scrollTo.mock.calls).toEqual([[{ top: 130, behavior: "smooth" }]]);
  });

  it("does not catch up when a touch pointer ends", () => {
    const { rerender } = render(beside("chap-0"));
    pointer("pointerenter", "touch");
    rerender(beside("point-1"));
    pointer("pointerleave", "touch");
    expect(scrollTo).not.toHaveBeenCalled();
    rerender(beside("point-0"));
    expect(scrollTo).toHaveBeenCalledTimes(1);
  });

  // A browser that takes a touch over for scrolling ends the pointer at once,
  // with the finger still down.
  it.each(["touchEnd", "touchCancel"] as const)(
    "follows again from the next row once the finger lifts (%s)",
    (lift) => {
      const { rerender } = render(beside("chap-0"));
      pointer("pointerenter", "touch");
      fireEvent.touchStart(box(), { touches: [{}] });
      pointer("pointerleave", "touch");
      rerender(beside("point-1"));
      expect(scrollTo).not.toHaveBeenCalled();
      fireEvent[lift](box(), { touches: [] });
      expect(scrollTo).not.toHaveBeenCalled();
      rerender(beside("point-0"));
      expect(scrollTo.mock.calls).toEqual([[{ top: 20, behavior: "smooth" }]]);
    },
  );

  it("leaves the box alone on leave when the row is visible", () => {
    render(beside("chap-1"));
    pointer("pointerenter", "mouse");
    pointer("pointerleave", "mouse");
    expect(scrollTo).not.toHaveBeenCalled();
  });

  it("holds while a row has keyboard focus, then catches up", () => {
    const { rerender } = render(beside("chap-0"));
    const setFocusVisible = stubFocusVisible();
    const first = screen.getByRole("button", { name: /Crossing/ });
    const second = screen.getByRole("button", { name: /Low water/ });
    setFocusVisible(first);
    rerender(beside("point-1"));
    expect(scrollTo).not.toHaveBeenCalled();

    // Between the two rows neither has the focus.
    setFocusVisible(null);
    fireEvent.focusOut(first, { relatedTarget: second });
    expect(scrollTo).not.toHaveBeenCalled();

    // The mouse passing through does not end the hold.
    setFocusVisible(second);
    pointer("pointerenter", "mouse");
    pointer("pointerleave", "mouse");
    expect(scrollTo).not.toHaveBeenCalled();

    setFocusVisible(null);
    fireEvent.focusOut(second, { relatedTarget: document.body });
    expect(scrollTo.mock.calls).toEqual([[{ top: 130, behavior: "smooth" }]]);
  });

  it("brings a row focused with the keyboard clear of the fade", () => {
    // Low water stands clear, It stops partly under the fade.
    render(beside());
    const setFocusVisible = stubFocusVisible();
    const clear = screen.getByRole("button", { name: /Low water/ });
    const faded = screen.getByRole("button", { name: /It stops/ });
    setFocusVisible(clear);
    fireEvent.focusIn(clear);
    expect(scrollTo).not.toHaveBeenCalled();
    setFocusVisible(faded);
    fireEvent.focusIn(faded);
    expect(scrollTo.mock.calls).toEqual([[{ top: 20, behavior: "instant" }]]);
  });

  it("stays put when the window gets the focus back", () => {
    render(beside());
    const setFocusVisible = stubFocusVisible();
    const row = screen.getByRole("button", { name: /It stops/ });
    setFocusVisible(row);
    fireEvent.focusIn(row);
    expect(scrollTo).toHaveBeenCalledTimes(1);

    // A window losing the focus names no element that took it, and hands it
    // back to the row that had it.
    fireEvent.focusOut(row, { relatedTarget: null });
    fireEvent.focusIn(row);
    expect(scrollTo).toHaveBeenCalledTimes(1);
  });

  it.each([
    ["another row", () => screen.getByRole("button", { name: /Low water/ })],
    ["an element outside the box", () => document.body],
  ])("reveals a row again when the focus returns from %s", (_, elsewhere) => {
    render(beside());
    const setFocusVisible = stubFocusVisible();
    const row = screen.getByRole("button", { name: /It stops/ });
    const other = elsewhere();
    setFocusVisible(row);
    fireEvent.focusIn(row);
    fireEvent.focusOut(row, { relatedTarget: other });
    fireEvent.focusIn(other);
    fireEvent.focusOut(other, { relatedTarget: row });
    fireEvent.focusIn(row);
    expect(scrollTo.mock.calls).toEqual([
      [{ top: 20, behavior: "instant" }],
      [{ top: 20, behavior: "instant" }],
    ]);
  });

  it("does not move a row focused with a click", () => {
    render(beside());
    stubFocusVisible();
    fireEvent.focusIn(screen.getByRole("button", { name: /It stops/ }));
    expect(scrollTo).not.toHaveBeenCalled();
  });

  it("does not catch up on lost focus while the pointer is in the box", () => {
    const { rerender } = render(beside("chap-0"));
    pointer("pointerenter", "mouse");
    rerender(beside("point-1"));
    fireEvent.focusOut(screen.getByRole("button", { name: /Crossing/ }), {
      relatedTarget: null,
    });
    expect(scrollTo).not.toHaveBeenCalled();
  });

  it("follows with the focus a mouse click left on a row", () => {
    const { rerender } = render(beside("chap-0"));
    stubFocusVisible();
    screen.getByRole("button", { name: /Crossing/ }).focus();
    rerender(beside("point-1"));
    expect(scrollTo).toHaveBeenCalledTimes(1);
  });

  it("follows where :focus-visible is not supported", () => {
    const { rerender } = render(beside("chap-0"));
    vi.spyOn(box(), "querySelector").mockImplementation(() => {
      throw new DOMException("unknown pseudo-class", "SyntaxError");
    });
    rerender(beside("point-1"));
    expect(scrollTo).toHaveBeenCalledTimes(1);
  });
});

describe("followTop", () => {
  const box = { top: 100, bottom: 300 };
  it.each([
    ["visible", { top: 150, bottom: 180 }, null],
    ["flush with both edges", { top: 100, bottom: 300 }, null],
    ["below", { top: 400, bottom: 430 }, 180],
    ["cut off below", { top: 290, bottom: 320 }, 70],
    ["above", { top: 60, bottom: 90 }, 10],
    ["cut off above", { top: 90, bottom: 120 }, 40],
    ["taller than the box: its start", { top: 150, bottom: 400 }, 100],
    // Whole pixels, and never short of the edge the row is brought to.
    ["below, between pixels", { top: 400.3, bottom: 430.3 }, 181],
    ["above, between pixels", { top: 60.7, bottom: 90.7 }, 10],
    ["taller, between pixels", { top: 150.7, bottom: 400.7 }, 100],
  ])("%s", (_, row, want) => {
    expect(followTop(box, row, 50)).toBe(want);
  });
});
