import { describe, it, expect, vi } from "vitest";
import { render, fireEvent } from "@testing-library/react";
import { Scrubber } from "./Scrubber";

const SPONSOR = { category: "sponsor", start_time: 10, end_time: 25 };

const CHAPTERS = [
  { ts: 0, title: "One" },
  { ts: 40, title: "Two" },
];

function bands(container: HTMLElement) {
  return Array.from(container.querySelectorAll(".scrub .sb"));
}

describe("Scrubber", () => {
  describe("SponsorBlock bands", () => {
    it("places a band at the segment's share of the duration", () => {
      const { container } = render(
        <Scrubber
          currentSeconds={0}
          durationSeconds={100}
          segments={[SPONSOR]}
          onSeek={vi.fn()}
        />,
      );
      const [band] = bands(container) as HTMLElement[];
      expect(band.style.left).toBe("10%");
      expect(band.style.width).toBe("15%");
    });
  });

  it("cuts the bar at each chapter and names the one playing", () => {
    const { container, rerender } = render(
      <Scrubber
        currentSeconds={0}
        durationSeconds={100}
        segments={[]}
        chapters={CHAPTERS}
        onSeek={vi.fn()}
      />,
    );
    const cuts = container.querySelectorAll<HTMLElement>(".scrub .cut");
    // None at 0:00, where the bar begins anyway.
    expect(Array.from(cuts, (c) => c.style.left)).toEqual(["40%"]);
    expect(container.querySelector(".chapname")).toHaveTextContent("One");
    rerender(
      <Scrubber
        currentSeconds={41}
        durationSeconds={100}
        segments={[]}
        chapters={CHAPTERS}
        onSeek={vi.fn()}
      />,
    );
    expect(container.querySelector(".chapname")).toHaveTextContent("Two");
  });

  describe("seeking", () => {
    it("reports the clicked fraction of the duration", () => {
      const onSeek = vi.fn();
      const { container } = render(
        <Scrubber
          currentSeconds={0}
          durationSeconds={200}
          segments={[]}
          onSeek={onSeek}
        />,
      );
      const scrub = container.querySelector(".scrub")!;
      vi.spyOn(scrub, "getBoundingClientRect").mockReturnValue({
        left: 0,
        width: 400,
      } as DOMRect);

      fireEvent.click(scrub, { clientX: 100 });

      expect(onSeek).toHaveBeenCalledWith(50);
    });
  });
});
