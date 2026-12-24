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

  // Layout: remember what was actually shown, and grow or shrink from the last
  // height to the new one in 160 ms. The panel and the clip both animate so the
  // caret above the border is not clipped.
  const lastDisplay = useRef<Shown | null | undefined>(undefined);
  const lastPanelH = useRef(0);
  const lastClipH = useRef(0);
  const anim = useRef<Animation | null>(null);
  const animToken = useRef(0);
  useLayoutEffect(() => {
    const panel = panelRef.current;
    const clip = clipRef.current;
    if (!panel || !clip) return;
    const panelH = panel.offsetHeight;
    const clipH = clip.offsetHeight;
    const changed =
      lastDisplay.current !== undefined && display !== lastDisplay.current;
    if (
      changed &&
      lastPanelH.current > 0 &&
      Math.abs(panelH - lastPanelH.current) >= 1
    ) {
      const reduced =
        typeof window.matchMedia === "function" &&
        window.matchMedia("(prefers-reduced-motion: reduce)").matches;
      if (
        !reduced &&
        typeof panel.animate === "function" &&
        typeof clip.animate === "function"
      ) {
        const token = ++animToken.current;
        anim.current?.cancel();
        clip.style.overflow = "hidden";
        const options: KeyframeAnimationOptions = {
          duration: 160,
          easing: "ease-out",
        };
        const panelAnim = panel.animate(
          [{ height: `${lastPanelH.current}px` }, { height: `${panelH}px` }],
          options,
        );
        const clipAnim = clip.animate(
          [{ height: `${lastClipH.current}px` }, { height: `${clipH}px` }],
          options,
        );
        anim.current = panelAnim;
        const done = () => {
          if (animToken.current !== token) return;
          anim.current = null;
          clip.style.overflow = "";
        };
        panelAnim.onfinish = done;
        panelAnim.oncancel = done;
        clipAnim.onfinish = done;
        clipAnim.oncancel = done;
      }
    }
    if (lastDisplay.current === undefined || changed || !anim.current) {
      lastPanelH.current = panelH;
      lastClipH.current = clipH;
    }
    lastDisplay.current = display;
  });

  // The caret follows the open card, on selection and on any resize.
  useLayoutEffect(() => {
    placeNotch(panelRef.current);
  });
  useEffect(() => {
    const panel = panelRef.current;
    if (!panel) return;
    const place = () => placeNotch(panelRef.current);
    place();
    window.addEventListener("resize", place);
    if (typeof ResizeObserver === "undefined") {
      return () => window.removeEventListener("resize", place);
    }
    const observer = new ResizeObserver(place);
    observer.observe(panel);
    return () => {
      observer.disconnect();
      window.removeEventListener("resize", place);
    };
  }, [item.video_id]);

  // Opened under the last row on screen, the text would be out of sight: once
  // on picking the card, and once more when that selection's text is in and
  // the reader has not scrolled since. Never after that. A summary arriving
  // later must not move the page under a pointer aimed at another card's
  // button.
  const lastSelected = useRef<string | null>(null);
  const openedAt = useRef(0);
  const extraReveal = useRef(false);
  useEffect(() => {
    const id = item.video_id;
    if (lastSelected.current !== id) {
      lastSelected.current = id;
      reveal(panelRef.current);
      openedAt.current = window.scrollY;
      extraReveal.current = settled;
      return;
    }
    if (settled && !extraReveal.current) {
      extraReveal.current = true;
      if (window.scrollY === openedAt.current) reveal(panelRef.current);
    }
  }, [item.video_id, settled]);

  const shownItem = display?.item ?? item;
  const labels = display ? chipLabels(display.item) : [];

  let content: ReactNode;
  if (!display) {
    content = <div className="skel" aria-hidden="true" />;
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
