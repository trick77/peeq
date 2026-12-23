import { Fragment, useEffect, useMemo, useState } from "react";
import { SearchField } from "../components/SearchField";
import { Icon } from "../icons";
import { Button, Spinner, controlClass } from "../ui";
import type { PendingItem, VideoSort } from "../api/types";
import { useStableCallback } from "../hooks/useStableCallback";
import { useMediaQuery } from "../shell/useMediaQuery";
import { overlayOwnsKeys } from "../shortcuts";
import { INBOX_SORT_OPTIONS } from "./Library";
import { channelsOf, compareBy, matchesSearch } from "./inbox/order";
import { InboxRow } from "./inbox/InboxRow";
import { SummaryPanel, type SummaryEvent } from "./inbox/SummaryPanel";
import { hasPage } from "./inbox/state";
import { useInboxItems } from "./inbox/useInboxItems";

// Room for two cards beside the open rail. Below it the uploads are rows, and
// one opens the reading page.
const CARDS_QUERY = "(min-width: 960px)";

// A 40-video download is not a click to fire by accident.
const CONFIRM_ABOVE = 10;

// Inbox — new uploads awaiting a keep/ignore call, on the Library's grid. The
// call is made from poster, title, channel and length, so every card carries
// it; what peeq read of a video opens under its row, for the doubtful ones. The
// API calls these videos "pending" throughout.
//
// Posters go through /api/pending/{id}/thumbnail: the browser never loads one
// from YouTube.
export function Inbox({
  onCountChange,
  onOpenChannel,
  onOpen,
  onOrderChange,
  search = "",
  onSearchChange,
  onQueued,
  liveTick,
  summaryEvent,
}: {
  /**
   * Reports the inbox's size for the rail. `undefined` means it is not known,
   * which is not the same claim as an empty inbox.
   */
  onCountChange?: (n: number | undefined) => void;
  onOpenChannel?: (id: string) => void;
  /**
   * Opens a video's reading page, where there is no room for cards. It is
   * the URL the video keeps once it is downloaded.
   */
  onOpen?: (id: string) => void;
  /**
   * Reports the ids on screen, in order, for that page's Prev / Next. Search,
   * channel and sort shape the order and only this view knows them.
   */
  onOrderChange?: (ids: string[]) => void;
  /** Owned by App, so it survives navigating away and back. */
  search?: string;
  onSearchChange?: (value: string) => void;
  /** Something was queued for download, so App can seed the queue poll. */
  onQueued?: () => void;
  /**
   * Moves whenever the live stream says an item may have changed. The value
   * means nothing; a change triggers a quiet refetch.
   */
  liveTick?: number;
  /** The newest summary event off the live stream, for the open summary. */
  summaryEvent?: SummaryEvent | null;
} = {}) {
  const cards = useMediaQuery(CARDS_QUERY);
  // The video whose summary is open, if any.
  const [picked, setPicked] = useState<string | null>(null);
  const [channel, setChannel] = useState("all");
  const [sort, setSort] = useState<VideoSort>("newest");
  // A search kept from an earlier visit must be visible, or the list is
  // narrowed by something nobody can see. It does not take the focus, as one
  // just asked for does.
  const [tools, setTools] = useState<"closed" | "kept" | "asked">(
    search === "" ? "closed" : "kept",
  );
  const showTools = tools !== "closed";
  const [confirmBulk, setConfirmBulk] = useState(false);
  // Acting on a row removes it, and the browser then paints :hover on whatever
  // slides under a pointer that never moved: the next video's Download would
  // look pressed. Suppressed until the pointer really moves.
  const [hoverLocked, setHoverLocked] = useState(false);

  const inbox = useInboxItems({ onCountChange, onQueued, liveTick });
  const { items, loaded, error, bulkBusy, busyId } = inbox;

  const channels = useMemo(() => channelsOf(items), [items]);
  // The channel falls back to all once its last item is gone. Derived, so no
  // frame shows an empty list with a dead filter.
  const inChannel = channels.some((c) => c.id === channel) ? channel : "all";
  // Everything is client-side because /api/pending returns the whole inbox.
  // Download all acts on `visible`: a search is how you download just the three
  // videos you searched for.
  const searched = useMemo(
    () => items.filter((i) => matchesSearch(i, search)),
    [items, search],
  );
  const visible = useMemo(
    () =>
      searched
        .filter((i) => inChannel === "all" || i.channel_id === inChannel)
        .sort(compareBy(sort)),
    [searched, inChannel, sort],
  );
  const current = cards
    ? visible.find((i) => i.video_id === picked)
    : undefined;

  // Keyed on the ids: the array's identity changes on every recompute, and
  // re-reporting an identical list would loop through App's state and back.
  const orderKey = visible.map((i) => i.video_id).join(",");
  useEffect(() => {
    onOrderChange?.(orderKey ? orderKey.split(",") : []);
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [orderKey]);

  const select = useStableCallback((item: PendingItem) => {
    if (cards) setPicked(item === current ? null : item.video_id);
    else if (hasPage(item)) onOpen?.(item.video_id);
  });
  const decide = useStableCallback(
    (item: PendingItem, kind: "download" | "ignore") => {
      // One decision at a time: a key pressed twice must not take the next
      // video along unseen.
      if (busyId !== null || bulkBusy) return;
      // Deciding the open video opens the next one, unless the reader moved on
      // while the request was out.
      const at = visible.indexOf(item);
      const next = visible[at + 1] ?? visible[at - 1];
      void inbox.decide(item, kind, () => {
        setHoverLocked(true);
        setPicked((p) => (p === item.video_id ? (next?.video_id ?? null) : p));
      });
    },
  );

  const handleKey = useStableCallback((e: KeyboardEvent) => {
    if (e.metaKey || e.ctrlKey || e.altKey || e.defaultPrevented) return;
    const target = e.target as HTMLElement | null;
    if (target?.closest?.("input, textarea, select, [contenteditable]")) return;
    if (overlayOwnsKeys(target)) return;
    const key = e.key.toLowerCase();
    if (key === "/") {
      // The search field answers this itself once it is on screen.
      if (!showTools) {
        e.preventDefault();
        setTools("asked");
      }
      return;
    }
    if (!cards) return;
    if (key === "j" || key === "k") {
      // With nothing open, J opens the first.
      const at = current ? visible.indexOf(current) : -1;
      const next = visible[at + (key === "j" ? 1 : -1)];
      if (next) setPicked(next.video_id);
    } else if (current && !e.repeat && (key === "d" || key === "i")) {
      // The open card scrolls away with the page. A key must not decide a video
      // nobody is looking at: not from another card's buttons, and from off
      // screen it only brings the card back.
      const card = document.querySelector(".ibrow.on");
      const focused = target?.closest?.(".ibrow");
      if (!card || (focused && focused !== card)) return;
      const end = card.nextElementSibling ?? card;
      if (
        end.getBoundingClientRect().bottom < 0 ||
        card.getBoundingClientRect().top > window.innerHeight
      ) {
        card.scrollIntoView({ block: "nearest" });
        return;
      }
      decide(current, key === "d" ? "download" : "ignore");
    }
  });
  useEffect(() => {
    window.addEventListener("keydown", handleKey);
    return () => window.removeEventListener("keydown", handleKey);
  }, [handleKey]);

  function handleDownloadAll() {
    if (visible.length > CONFIRM_ABOVE && !confirmBulk) {
      setConfirmBulk(true);
      return;
    }
    setConfirmBulk(false);
    void inbox.downloadAll(visible);
  }

  if (!loaded) {
    return (
      <p className="loadline">
        <Spinner size="15px" />
        Loading
      </p>
    );
  }
  if (items.length === 0) {
    return error ? (
      <div className="errline">{error}</div>
    ) : (
      <div className="ibempty">
        <h1>Inbox is empty</h1>
        <p>New uploads from your channels appear here after the next scan.</p>
      </div>
    );
  }

  return (
    <div className={`inbox${cards ? " cards" : ""}`}>
      <section className="iblist gridwrap" aria-label="New uploads">
        <div className="ibhead">
          <div className="ibtools">
            <select
              className={controlClass}
              value={inChannel}
              onChange={(e) => setChannel(e.target.value)}
              aria-label="Channel"
            >
              <option value="all">All channels ({searched.length})</option>
              {channels.map((c) => (
                <option key={c.id} value={c.id}>
                  {`${c.name} (${searched.filter((i) => i.channel_id === c.id).length})`}
                </option>
              ))}
            </select>
            <Button
              type="button"
              variant="ghost"
              icon
              aria-label="Search and sort"
              title="Search and sort"
              aria-expanded={showTools}
              onClick={() => {
                if (showTools) onSearchChange?.("");
                setTools(showTools ? "closed" : "asked");
              }}
            >
              <Icon name={showTools ? "x" : "search"} size="18px" />
            </Button>
            {visible.length > 0 ? (
              <Button
                type="button"
                variant={confirmBulk ? "primary" : "secondary"}
                busy={bulkBusy}
                disabled={busyId !== null}
                onClick={handleDownloadAll}
                onBlur={() => setConfirmBulk(false)}
              >
                {confirmBulk
                  ? `Confirm ${visible.length} downloads`
                  : "Download all"}
              </Button>
            ) : null}
          </div>
          {showTools ? (
            <div className="ibtools">
              <SearchField
                value={search}
                onChange={(v) => onSearchChange?.(v)}
                placeholder="Search the inbox"
                label="Search the inbox"
                focusOnMount={tools === "asked"}
              />
              <select
                className={controlClass}
                value={sort}
                onChange={(e) => setSort(e.target.value as VideoSort)}
                aria-label="Sort"
              >
                {INBOX_SORT_OPTIONS.map((o) => (
                  <option key={o.id} value={o.id}>
                    {o.label}
                  </option>
                ))}
              </select>
            </div>
          ) : null}
        </div>
        {error ? <div className="errline">{error}</div> : null}
        {visible.length === 0 ? (
          <p className="none">
            Nothing in the inbox matches “{search.trim()}”.
          </p>
        ) : (
          <ul
            className={`${cards ? "grid" : "ibrows"}${hoverLocked ? " is-hover-locked" : ""}`}
            onPointerMove={
              hoverLocked ? () => setHoverLocked(false) : undefined
            }
          >
            {visible.map((item) => (
              <Fragment key={item.video_id}>
                <InboxRow
                  item={item}
                  cards={cards}
                  open={item === current}
                  busy={bulkBusy || busyId !== null}
                  onSelect={select}
                  onDecide={decide}
                  onOpenChannel={onOpenChannel}
                />
                {item === current ? (
                  <SummaryPanel
                    item={item}
                    onChanged={inbox.refresh}
                    summaryEvent={summaryEvent}
                  />
                ) : null}
              </Fragment>
            ))}
          </ul>
        )}
      </section>
    </div>
  );
}
