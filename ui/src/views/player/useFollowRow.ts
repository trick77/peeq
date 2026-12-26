import { useEffect, useRef, type RefObject } from "react";

type Span = { top: number; bottom: number };

// followTop is the scrollTop that brings `row` fully into `box`, moving as
// little as it takes, or null when it is there already. A row taller than the
// box shows its start.
export function followTop(
  box: Span,
  row: Span,
  scrollTop: number,
): number | null {
  if (row.top >= box.top && row.bottom <= box.bottom) return null;
  const toTop = row.top - box.top;
  const toBottom = row.bottom - box.bottom;
  return scrollTop + (toTop < 0 ? toTop : Math.min(toTop, toBottom));
}

// useFollowRow keeps the marked row of an outline in sight while the video
// plays, in the scroll box beside the video. As a tab the outline stands in the
// page itself, where following would pull the reader away from the video.
//
// It holds still while a pointer or a finger is in the box, since someone is
// reading there, and catches up when they leave. The two are tracked apart: a
// browser that turns a touch into a scroll ends the pointer with the finger
// still down.
export function useFollowRow(
  listRef: RefObject<HTMLElement | null>,
  current: string | undefined,
) {
  const inBox = useRef({ pointer: false, touch: false });

  useEffect(() => {
    if (current === undefined || inBox.current.pointer || inBox.current.touch)
      return;
    scrollToMarked(listRef.current);
  }, [listRef, current]);

  useEffect(() => {
    const list = listRef.current;
    const box = scrollBox(list);
    if (!box) return;
    const held = inBox.current;
    const set = (kind: "pointer" | "touch", inside: boolean) => () => {
      held[kind] = inside;
      if (!held.pointer && !held.touch) scrollToMarked(list);
    };
    const listeners = {
      pointerenter: set("pointer", true),
      pointerleave: set("pointer", false),
      touchstart: set("touch", true),
      touchend: set("touch", false),
      touchcancel: set("touch", false),
    };
    for (const [type, fn] of Object.entries(listeners))
      box.addEventListener(type, fn, { passive: true });
    return () => {
      for (const [type, fn] of Object.entries(listeners))
        box.removeEventListener(type, fn);
      held.pointer = held.touch = false;
    };
  }, [listRef]);
}

function scrollBox(list: HTMLElement | null) {
  return list?.closest(".playoutline");
}

// Never scrollIntoView: it scrolls the page along with the box.
function scrollToMarked(list: HTMLElement | null) {
  const box = scrollBox(list);
  const row = list?.querySelector("[aria-current]");
  if (!box || !row) return;
  const top = followTop(
    box.getBoundingClientRect(),
    row.getBoundingClientRect(),
    box.scrollTop,
  );
  if (top !== null) box.scrollTo({ top, behavior: "smooth" });
}
