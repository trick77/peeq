import { describe, it, expect, vi } from "vitest";
import { render, screen, fireEvent } from "@testing-library/react";
import { PillStrip } from "./PillStrip";

// jsdom computes no layout, so scrollWidth/clientWidth are 0 and the component
// would never show a chevron on its own. Fake the geometry on the scroll
// element and fire a scroll event to re-run the edge calc.
describe("PillStrip", () => {
  it("offers both chevrons in the middle and scrolls when clicked", () => {
    render(
      <PillStrip>
        <div>pills</div>
      </PillStrip>,
    );
    const el = document.querySelector(".pillstrip-scroll") as HTMLElement;
    const scrollBy = vi.fn();
    el.scrollBy = scrollBy;
    Object.defineProperty(el, "clientWidth", {
      configurable: true,
      value: 100,
    });
    Object.defineProperty(el, "scrollWidth", {
      configurable: true,
      value: 300,
    });
    el.scrollLeft = 50;
    fireEvent.scroll(el);

    fireEvent.click(
      screen.getByRole("button", { name: "Scroll filters right" }),
    );
    expect(scrollBy).toHaveBeenLastCalledWith(
      expect.objectContaining({ left: 80, behavior: "smooth" }),
    );
    fireEvent.click(
      screen.getByRole("button", { name: "Scroll filters left" }),
    );
    expect(scrollBy).toHaveBeenLastCalledWith(
      expect.objectContaining({ left: -80, behavior: "smooth" }),
    );
  });
});
