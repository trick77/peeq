import { useEffect, useRef, type RefObject } from "react";

type Span = { top: number; bottom: number };

// OUTLINE_FADE is how far, in px, the box beside the video fades at an edge with
// more behind it. The one place it is set: the CSS gets it from the Player, as
// --outline-fade.
export const OUTLINE_FADE = 28;

// followTop is the scrollTop that brings `row` fully into `box`, moving as
// little as it takes, or null when it is there already. A row taller than the
// box shows its start.
//
// Whole pixels, because Chromium lands on those anyway: rounded so the row ends
// up past the edge it is brought to, never short of it.
export function followTop(
  box: Span,
  row: Span,
  scrollTop: number,
): number | null {
  if (row.top >= box.top && row.bottom <= box.bottom) return null;
  const atTop = Math.floor(scrollTop + row.top - box.top);
  const atBottom = Math.ceil(scrollTop + row.bottom - box.bottom);
  return row.top < box.top ? atTop : Math.min(atTop, atBottom);
}

// useFollowRow keeps the marked row of an outline in sight while the video
// plays, in the scroll box beside the video. As a tab the outline stands in the
// page itself, where following would pull the reader away from the video.
//
// It holds still while someone is reading in the box: a pointer or a finger is
// in it, or the keyboard focus is. Pointer and finger are tracked apart: a
// browser that turns a touch into a scroll ends the pointer with the finger
// still down.
//
// It catches up at once when the mouse or the keyboard focus leaves. A lifted
// finger is not a leave: every touch scroll ends with one, and the reader is
// still looking at what they scrolled to. Following resumes at the next row.
//
// Only :focus-visible holds, not :focus: a mouse click leaves its focus on the
// row, and following would stop there for good.
export function useFollowRow(
  listRef: RefObject<HTMLElement | null>,
  current: string | undefined,
) {
  const inBox = useRef<Held>({ pointer: false, touch: false });

  useEffect(() => {
    if (current !== undefined) follow(listRef.current, inBox.current);
  }, [listRef, current]);

  useEffect(() => {
    const list = listRef.current;
    const box = scrollBox(list);
    if (!box) return;
    const held = inBox.current;
    const set = (kind: keyof Held, inside: boolean) => () => {
      held[kind] = inside;
    };
    // The row the focus is on, kept while the window is without it: the browser
    // reports the focus anew when the window gets it back, and the reader may
    // have scrolled away from that row.
    let focused: EventTarget | null = null;
    const listeners: Record<string, (event: Event) => void> = {
      pointerenter: set("pointer", true),
      pointerleave: (event) => {
        held.pointer = false;
        if ((event as PointerEvent).pointerType === "mouse") follow(list, held);
      },
      touchstart: set("touch", true),
      touchend: set("touch", false),
      touchcancel: set("touch", false),
      // scroll-padding alone does not do it: Firefox leaves a focused row where
      // it is once the row is inside the box, under the fade or not.
      focusin: (event) => {
        if (event.target === focused) return;
        focused = event.target;
        if (hasKeyboardFocus(box))
          reveal(box, event.target as Element, "instant");
      },
      focusout: (event) => {
        const to = (event as FocusEvent).relatedTarget as Node | null;
        // Null when the window lost the focus.
        if (to) focused = null;
        if (!box.contains(to)) follow(list, held);
      },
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

type Held = { pointer: boolean; touch: boolean };

function scrollBox(list: HTMLElement | null) {
  return list?.closest(".playoutline");
}

function isHeld(box: Element, held: Held) {
  return held.pointer || held.touch || hasKeyboardFocus(box);
}

function hasKeyboardFocus(box: Element) {
  try {
    return box.querySelector(":focus-visible") !== null;
  } catch {
    // A browser that does not know the selector throws.
    return false;
  }
}

// follow scrolls the box to the marked row unless someone is reading there.
function follow(list: HTMLElement | null, held: Held) {
  const box = scrollBox(list);
  const row = list?.querySelector("[aria-current]");
  if (box && row && !isHeld(box, held)) reveal(box, row, "smooth");
}

// reveal scrolls the box until the row stands clear of the fade: a row under it
// counts as out of sight. At either end of the list the browser clamps the
// scroll, and there is no fade to clear.
// Never scrollIntoView: it scrolls the page along with the box.
function reveal(box: Element, row: Element, behavior: ScrollBehavior) {
  const rect = box.getBoundingClientRect();
  // At most half the box, or the span of a very low one would turn inside out.
  const fade = Math.min(OUTLINE_FADE, rect.height / 2);
  const top = followTop(
    { top: rect.top + fade, bottom: rect.bottom - fade },
    row.getBoundingClientRect(),
    box.scrollTop,
  );
  if (top !== null) box.scrollTo({ top, behavior });
}
