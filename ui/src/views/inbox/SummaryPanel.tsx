import {
  useEffect,
  useLayoutEffect,
  useMemo,
  useRef,
  useState,
  type ReactNode,
} from "react";
import { categoryMeta } from "../../categories";
import type { PendingItem, Video } from "../../api/types";
import type { SummaryStatus } from "../../api/enums";
import { ReadingBody } from "../reading/ReadingBody";
import { hasPage, readState } from "./state";
import { videoURL } from "./order";
import type { Reading } from "./useReadings";

export type SummaryEvent = { videoId: string; status: SummaryStatus };

type Shown =
  | { kind: "video"; item: PendingItem; video: Video }
  | { kind: "note"; item: PendingItem }
  | { kind: "error"; item: PendingItem; message: string };

// shapeKey names what is shown, not the object holding it: a revalidation or a
// list refresh that leaves the text equal must not animate, but a replaced
// summary of the same video must.
function shapeKey(display: Shown | null): string {
  if (!display) return "placeholder";
  if (display.kind === "video") {
    const { id, summary_status, summary } = display.video;
    return `video:${id}:${summary_status}:${summary}`;
  }
  return display.kind;
}

function chipLabels(item: PendingItem): string[] {
  const cat = categoryMeta(item.category);
  if (!cat) return [];
  return [cat.label, ...(item.subcategories ?? []).map((s) => s.label)];
}

function WatchLink({ item }: { item: PendingItem }) {
  return (
    <a href={videoURL(item)} target="_blank" rel="noopener noreferrer">
      Watch on YouTube
    </a>
  );
}

function Chips({ labels }: { labels: string[] }) {
  if (labels.length === 0) return null;
  return (
    <div className="cats" aria-label="Category">
      {labels.map((label, i) => (
        <span key={i} className={i === 0 ? "cat main" : "cat"}>
          {label}
        </span>
      ))}
    </div>
  );
}

function noteText(item: PendingItem): string {
  return readState(item) === "off"
    ? "peeq does not summarize this channel. You can change that in the channel’s settings."
    : "Waiting for YouTube to publish captions for this video.";
}

// reveal brings the panel and its card on screen. The card comes second: where
// both do not fit, it is the one to see.
function reveal(panel: HTMLElement | null) {
  panel?.scrollIntoView?.({ block: "nearest" });
  panel?.previousElementSibling?.scrollIntoView?.({ block: "nearest" });
}

// placeNotch puts the caret under the middle of the open card, measured in the
// panel's own left edge, which is what --notch-x is read against.
function placeNotch(panel: HTMLElement | null) {
  const card = panel?.previousElementSibling as HTMLElement | null;
  if (!panel || !card) return;
  const c = card.getBoundingClientRect();
  const p = panel.getBoundingClientRect();
  panel.style.setProperty(
    "--notch-x",
    `${c.left + c.width / 2 - p.left - panel.clientLeft}px`,
  );
}

// Fractional on purpose: a glide that starts from a rounded height moves the
// cards below by a pixel against its own direction.
function heightOf(el: HTMLElement): number {
  return el.getBoundingClientRect().height;
}

type RunningAnimation = { panel: Animation; clip: Animation };

// SummaryPanel is what peeq read of the open card, across the full width under
// the card's row. Title, length and the decision stay on the card.
//
// One panel stays mounted while the selection moves. What it shows is separate
// from what is selected: while the new card's text is missing, the last shown
// content stays in place dimmed and inert, so the cards below never jump.
export function SummaryPanel({
  item,
  reading,
  onChanged,
}: {
  item: PendingItem;
  /** The cached reading for the selected card, if any. */
  reading?: Reading;
  /** Something about the item changed on the server. */
  onChanged: () => void;
}) {
  const candidate = useMemo<Shown | null>(() => {
    if (!hasPage(item)) return { kind: "note", item };
    if (reading?.video) return { kind: "video", item, video: reading.video };
    if (reading?.error) return { kind: "error", item, message: reading.error };
    return null;
  }, [item, reading]);

  const panelRef = useRef<HTMLLIElement>(null);
  const clipRef = useRef<HTMLDivElement>(null);
  const [shown, setShown] = useState<Shown | null>(null);
  // Remember the last committed content so a missing reading can keep showing
  // it dimmed. While the candidate is present it is rendered straight away.
  useLayoutEffect(() => {
    if (candidate && candidate !== shown) {
      // eslint-disable-next-line react-hooks/set-state-in-effect -- remembering the last shown content
      setShown(candidate);
    }
  }, [candidate, shown]);
  const display = candidate ?? shown;
  const stale = candidate === null && display !== null;
  const placeholder = display === null;
  const busy = stale || placeholder;
  const settled = candidate !== null;

  // Scroll state per selection. The second reveal waits for the height
  // animation when one is running, so it sees the final height.
  const lastSelected = useRef<string | null>(null);
  const newSelection = useRef(false);
  const openedAt = useRef(0);
  const extraReveal = useRef(false);
  const deferredFor = useRef<string | null>(null);
  useLayoutEffect(() => {
    if (lastSelected.current !== item.video_id) {
      lastSelected.current = item.video_id;
      newSelection.current = true;
      deferredFor.current = null;
    }
  });

  function finishPendingReveal() {
    const id = deferredFor.current;
    if (!id || id !== lastSelected.current) return;
    deferredFor.current = null;
    if (window.scrollY === openedAt.current) reveal(panelRef.current);
  }

  // Layout: remember the natural height of what is on screen, and grow or
  // shrink from the current visual height to the new one in 160 ms. Only a
  // change of shown content animates; a revalidation or list refresh with the
  // same shape never does. The panel and the clip both animate so the caret
  // above the border is not clipped.
  const lastShape = useRef<string | undefined>(undefined);
  const lastPanelH = useRef(0);
  const lastClipH = useRef(0);
  const anim = useRef<RunningAnimation | null>(null);
  const animToken = useRef(0);
  // In a higher row the panel pushes the cards between the two rows down by its
  // whole height, and any shrinking after that takes them back up. So there,
  // and after a placeholder, it holds its height until the next choice.
  const measuredFor = useRef(item.video_id);
  const lastTop = useRef(0);
  const heldFor = useRef<string | null>(null);
  useLayoutEffect(() => {
    const panel = panelRef.current;
    const clip = clipRef.current;
    if (!panel || !clip) return;
    const shape = shapeKey(display);
    const first = lastShape.current === undefined;
    const shapeChanged = !first && shape !== lastShape.current;
    lastShape.current = shape;
    const moved = measuredFor.current !== item.video_id;
    measuredFor.current = item.video_id;
    const higher = moved && panel.offsetTop < lastTop.current - 1;
    lastTop.current = panel.offsetTop;
    const remember = () => {
      lastPanelH.current = heightOf(panel);
      lastClipH.current = heightOf(clip);
    };
    const hold = (height: number | null) => {
      heldFor.current = height === null ? null : item.video_id;
      panel.style.minHeight = height === null ? "" : `${height}px`;
    };
    const running = anim.current;
    const stop = () => {
      if (!running) return;
      animToken.current++;
      anim.current = null;
      running.panel.cancel();
      running.clip.cancel();
      clip.style.overflow = "";
    };
    if (first) {
      if (placeholder) hold(heightOf(panel));
      remember();
      return;
    }
    const startPanelH = running ? heightOf(panel) : lastPanelH.current;
    const startClipH = running ? heightOf(clip) : lastClipH.current;
    if (higher || (moved && placeholder)) {
      stop();
      hold(null);
      // Cut short while growing, the content is already taller than it looked.
      if (busy) hold(Math.max(startPanelH, heightOf(panel)));
      remember();
      return;
    }
    const released =
      settled && heldFor.current !== null && heldFor.current !== item.video_id;
    if (released) hold(null);
    if (!shapeChanged && !released) {
      // Its summary may be done meanwhile, and the placeholder taller.
      if (placeholder) hold(heightOf(panel));
      if (!running) remember();
      return;
    }
    stop();
    // Natural target, with any previous animation cancelled.
    const targetPanelH = heightOf(panel);
    const targetClipH = heightOf(clip);
    const naturalChanged = Math.abs(targetPanelH - lastPanelH.current) >= 0.5;
    const visualChanged = Math.abs(targetPanelH - startPanelH) >= 1;
    let started = false;
    if (naturalChanged && visualChanged && startPanelH > 0) {
      const reduced =
        typeof window.matchMedia === "function" &&
        window.matchMedia("(prefers-reduced-motion: reduce)").matches;
      if (
        !reduced &&
        typeof panel.animate === "function" &&
        typeof clip.animate === "function"
      ) {
        const token = ++animToken.current;
        clip.style.overflow = "hidden";
        const options: KeyframeAnimationOptions = {
          duration: 160,
          easing: "ease-out",
        };
        const panelAnim = panel.animate(
          [{ height: `${startPanelH}px` }, { height: `${targetPanelH}px` }],
          options,
        );
        const clipAnim = clip.animate(
          [{ height: `${startClipH}px` }, { height: `${targetClipH}px` }],
          options,
        );
        anim.current = { panel: panelAnim, clip: clipAnim };
        started = true;
        const done = () => {
          if (animToken.current !== token) return;
          anim.current = null;
          clip.style.overflow = "";
          lastPanelH.current = targetPanelH;
          lastClipH.current = targetClipH;
          finishPendingReveal();
        };
        panelAnim.onfinish = done;
        panelAnim.oncancel = done;
        clipAnim.onfinish = done;
        clipAnim.oncancel = done;
      }
    }
    lastPanelH.current = targetPanelH;
    lastClipH.current = targetClipH;
    if (!started) finishPendingReveal();
  });

  // The caret follows the selected card at once, and the natural heights stay
  // current when a child ("Read in depth", transcript, resize) changes them
  // without SummaryPanel rendering.
  useLayoutEffect(() => {
    placeNotch(panelRef.current);
  });
  useEffect(() => {
    const panel = panelRef.current;
    if (!panel) return;
    const sync = () => {
      placeNotch(panelRef.current);
      const el = panelRef.current;
      const clip = clipRef.current;
      if (el) lastTop.current = el.offsetTop;
      if (el && clip && !anim.current) {
        lastPanelH.current = heightOf(el);
        lastClipH.current = heightOf(clip);
      }
    };
    // A new width lays every card out again: a height held from the old one
    // says nothing any more. The window's height alone changes with every
    // toolbar or keyboard that slides in.
    let width = window.innerWidth;
    const onResize = () => {
      if (window.innerWidth !== width) {
        width = window.innerWidth;
        heldFor.current = null;
        if (panelRef.current) panelRef.current.style.minHeight = "";
      }
      sync();
    };
    sync();
    window.addEventListener("resize", onResize);
    if (typeof ResizeObserver === "undefined") {
      return () => window.removeEventListener("resize", onResize);
    }
    const observer = new ResizeObserver(sync);
    observer.observe(panel);
    return () => {
      observer.disconnect();
      window.removeEventListener("resize", onResize);
    };
  }, [item.video_id]);

  // Opened under the last row on screen, the text would be out of sight: once
  // on picking the card, and once more when that selection's text is in and
  // the reader has not scrolled since. With a running height animation that
  // second reveal happens at the animation's end, from the final height.
  // Never after that: a summary arriving later must not move the page under a
  // pointer aimed at another card's button.
  useLayoutEffect(() => {
    const id = item.video_id;
    if (newSelection.current) {
      newSelection.current = false;
      extraReveal.current = settled;
      if (anim.current) {
        openedAt.current = window.scrollY;
        deferredFor.current = id;
        return;
      }
      reveal(panelRef.current);
      openedAt.current = window.scrollY;
      return;
    }
    if (settled && !extraReveal.current) {
      extraReveal.current = true;
      if (window.scrollY === openedAt.current) {
        if (anim.current) {
          deferredFor.current = id;
        } else {
          reveal(panelRef.current);
        }
      }
    }
  }, [item.video_id, settled]);

  const shownItem = display?.item ?? item;
  const labels = display ? chipLabels(display.item) : [];

  let content: ReactNode;
  if (!display) {
    // The list already knows whether there is a text to make room for. Without
    // one the answer is a line beside the same rail.
    content =
      readState(item) === "summary" ? (
        <div className="skel" aria-hidden="true" />
      ) : (
        <div className="readbody">
          <div className="split">
            <div className="textcol">
              <div className="skel is-line" aria-hidden="true" />
            </div>
            <aside className="siderail">
              <Chips labels={chipLabels(item)} />
              <div className="raillinks">
                <WatchLink item={item} />
              </div>
            </aside>
          </div>
        </div>
      );
  } else if (display.kind === "video") {
    content = (
      <ReadingBody
        key={display.video.id}
        video={display.video}
        gaveUp={display.item.summary_gave_up}
        onChanged={onChanged}
        links={<WatchLink item={display.item} />}
        chips={labels}
      />
    );
  } else {
    content = (
      <div className="readbody">
        <div className="split">
          <div className="textcol">
            {display.kind === "error" ? (
              <div className="errline">{display.message}</div>
            ) : (
              <p className="readnote">{noteText(display.item)}</p>
            )}
          </div>
          <aside className="siderail">
            <Chips labels={labels} />
            <div className="raillinks">
              <WatchLink item={display.item} />
            </div>
          </aside>
        </div>
      </div>
    );
  }

  return (
    <li
      ref={panelRef}
      className={`ibpanel${stale ? " is-stale" : ""}${placeholder ? " is-skel" : ""}`}
      aria-busy={busy ? "true" : undefined}
    >
      <i className="notch" aria-hidden="true" />
      <div className="clip" ref={clipRef}>
        <section
          className="panel-body"
          aria-label={`Summary of ${shownItem.title}`}
          aria-busy={busy ? "true" : undefined}
          inert={stale ? true : undefined}
        >
          {content}
        </section>
      </div>
    </li>
  );
}
