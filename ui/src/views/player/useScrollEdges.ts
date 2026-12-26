import { useEffect, useState } from "react";

type Edges = { above: boolean; below: boolean };

const NONE: Edges = { above: false, below: false };

// SLACK keeps an edge quiet for a remainder nobody can scroll to: scrollTop is
// fractional, scrollHeight and clientHeight are rounded.
const SLACK = 2;

// useScrollEdges says whether a scroll box has content beyond its top and its
// bottom edge.
//
// It takes the element, not a ref: the box comes and goes with the window's
// width, and only state tells the effect so. Hand it over with a state setter as
// the ref callback.
export function useScrollEdges(box: HTMLElement | null): Edges {
  const [edges, setEdges] = useState(NONE);

  useEffect(() => {
    if (!box) return;
    const update = () => {
      const above = box.scrollTop > SLACK;
      const below = box.scrollHeight - box.clientHeight - box.scrollTop > SLACK;
      // Same object back when nothing moved: this runs on every scroll event.
      setEdges((prev) =>
        prev.above === above && prev.below === below ? prev : { above, below },
      );
    };
    update();
    box.addEventListener("scroll", update, { passive: true });
    // The children too: a box at its max-height keeps its size when its content
    // grows.
    const observer =
      typeof ResizeObserver === "undefined" ? null : new ResizeObserver(update);
    observer?.observe(box);
    for (const child of box.children) observer?.observe(child);
    return () => {
      box.removeEventListener("scroll", update);
      observer?.disconnect();
      setEdges(NONE);
    };
  }, [box]);

  return edges;
}
