import { useEffect } from "react";

type Wheel = {
  deltaX: number;
  deltaY: number;
  ctrlKey: boolean;
  shiftKey: boolean;
};
type Box = { scrollTop: number; scrollHeight: number; clientHeight: number };

// SLACK counts a box as at its end with a remainder nobody can scroll to:
// scrollTop is fractional, scrollHeight and clientHeight are rounded. No more
// than that rounding: anything beyond it is still there to scroll.
const SLACK = 1;

// holdsWheel says whether the browser would hand this wheel on to the page
// because the box cannot move any further its way.
//
// Never for a zoom (ctrl, which a pinch sets too) or a sideways wheel: the box
// scrolls no such way, and a sideways swipe goes back in history. Never over a
// box with nothing to scroll: that wheel is meant for the page.
export function holdsWheel(wheel: Wheel, box: Box): boolean {
  if (wheel.ctrlKey || wheel.shiftKey) return false;
  if (Math.abs(wheel.deltaX) > Math.abs(wheel.deltaY)) return false;
  const max = box.scrollHeight - box.clientHeight;
  if (max <= SLACK) return false;
  if (wheel.deltaY > 0) return max - box.scrollTop <= SLACK;
  if (wheel.deltaY < 0) return box.scrollTop <= SLACK;
  return false;
}

// useHoldWheel keeps a wheel in a scroll box that is at its end, where it would
// scroll the page and move the video out of sight.
//
// A listener, not overscroll-behavior: that CSS cannot tell a wheel from a
// finger, and a finger has to take the page along once the list ends. A media
// query does not help, it knows the device's main pointer, not the one in use.
//
// It takes the element, not a ref, for the reason useScrollEdges does.
export function useHoldWheel(box: HTMLElement | null): void {
  useEffect(() => {
    if (!box) return;
    const hold = (event: WheelEvent) => {
      if (!event.defaultPrevented && holdsWheel(event, box))
        event.preventDefault();
    };
    // Not passive, said outright: browsers make some wheel listeners passive by
    // default, and preventDefault does nothing in those.
    box.addEventListener("wheel", hold, { passive: false });
    return () => box.removeEventListener("wheel", hold);
  }, [box]);
}
