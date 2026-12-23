import { useEffect, useRef, useState } from "react";
import { Icon } from "../icons";
import { Count } from "../components/Count";
import { PillStrip } from "../components/PillStrip";
import type { ActivityEvent } from "../api/types";
import { channelMatchesFilter } from "./channelFilter";

// newestScanId is the id of the newest scan event in the buffer, or 0.
function newestScanId(live: ActivityEvent[]): number {
  let newest = 0;
  for (const e of live) {
    if (e.kind === "scan" && e.id > newest) newest = e.id;
  }
  return newest;
}
import {
  listChannels,
  subscribeChannel,
  unsubscribeChannel,
  deleteChannel,
  listAutoUnsubscribedChannels,
  dismissDormantChannel,
  resubscribeChannel,
  scanChannel,
  updateChannel,
  channelAvatarUrl,
  channelBannerUrl,
  type ChannelFilter,
} from "../api/channels";
import { gradientClassFor } from "../format";
import { scanNotice } from "./channel/schedule";
import type { AutoUnsubscribedChannel, Channel } from "../api/types";
import { RowMenu } from "../components/RowMenu";
import { ConfirmDialog } from "../components/ConfirmDialog";
import { ChannelDeleteWarning } from "../components/ChannelDeleteWarning";
import { ReviewBand } from "./ReviewBand";
import { AutoUnsubscribedSection } from "./AutoUnsubscribedSection";
import { SearchField } from "../components/SearchField";
import { controlClass } from "../ui";
import { DOT } from "../sep";

// Subscribed leads and is the default: the page is about the channels you
// follow, and opening on "All" put channels you never subscribed to first.
const CHIPS: { id: ChannelFilter; label: string }[] = [
  { id: "subscribed", label: "Subscribed" },
  { id: "all", label: "All" },
  { id: "notsubscribed", label: "Not subscribed" },
  // "From downloads" says where these channels came from rather than what
  // they are not: they were never added, they are only in the list because
  // the library holds a video downloaded from them. Naming it "Not added"
  // would sit one chip away from "Not subscribed" and read as the same thing.
  { id: "downloaded", label: "From downloads" },
  // The filter id stays "autodownload" — it is the API's ?filter= value and
  // the subscriptions column name. Only the label is user-facing.
  { id: "autodownload", label: "Auto-add" },
];

// CHANNEL_SORTS — the orderings the Channels list offers. All six run
// client-side: the whole list is already in memory, so sorting it costs a
// comparison rather than a request, and the API keeps its single ORDER BY.
//
// Name A–Z leads and is the default, because it is what the list has always
// been ordered by (channels.Store.List ends `ORDER BY c.name COLLATE NOCASE`)
// and because a management list you scan for a known name should not reshuffle
// itself as channels publish. "Newest video" is the opt-in for "who has been
// active lately".
//
// "Most pending" counts items waiting for a keep/ignore decision in the Inbox
// — deliberately not labelled "unwatched", which is a different thing the
// channel list does not carry.
export type ChannelSort =
  | "name"
  | "name_desc"
  | "newest_video"
  | "most_videos"
  | "recently_added"
  | "most_pending";

export const CHANNEL_SORTS: { id: ChannelSort; label: string }[] = [
  { id: "name", label: "Name A–Z" },
  { id: "name_desc", label: "Name Z–A" },
  { id: "newest_video", label: "Newest video" },
  { id: "most_videos", label: "Most videos" },
  { id: "recently_added", label: "Recently added" },
  { id: "most_pending", label: "Most pending" },
];

// displayName is the text a row actually shows, falling back through the
// handle to the raw UCID. A channel whose metadata has never resolved has an
// empty name, and the name is the row's only text — leaving it empty renders a
// zero-width clickable heading, an empty accessible name on the ⋮ menu, and an
// empty delete dialog. Rare for added channels; common for the "From
// downloads" ones until the metadata backlog reaches them.
//
// Module scope, not inside the component, because compareChannels needs it
// too: sorting on the raw name would park every unresolved channel at the top
// of Name A–Z under a label the list never displays.
export function displayName(c: Channel): string {
  return c.name || c.handle || c.id;
}

// compareChannels orders two rows for the given sort. Every ordering falls
// back to name so the list is stable when the primary key ties — without it,
// the fifty channels that share a zero video count would shuffle on each
// render.
function compareChannels(a: Channel, b: Channel, sort: ChannelSort): number {
  const byName = displayName(a).localeCompare(displayName(b), undefined, {
    sensitivity: "base",
  });
  switch (sort) {
    case "name":
      return byName;
    case "name_desc":
      return -byName;
    case "newest_video":
      // A channel with no discovered video sorts last rather than first: an
      // empty string would otherwise win a descending string compare.
      return (
        (b.last_video_at ?? "").localeCompare(a.last_video_at ?? "") || byName
      );
    case "most_videos":
      return b.downloaded_count - a.downloaded_count || byName;
    case "recently_added":
      return (
        (b.first_seen_at ?? "").localeCompare(a.first_seen_at ?? "") || byName
      );
    case "most_pending":
      return b.pending_count - a.pending_count || byName;
  }
}

// Channels — added/subscribed channel management: a search + sort bar, filter
// chips, and one row per channel showing its banner-and-avatar art, its counts,
// an auto-add marker when autodownload is on, a clickable subscription star,
// and a ⋮ actions menu (Open, Scan now, Delete).
// Adding a channel lives on the Add page; auto-add and the format override live
// on the channel's own Settings tab, not here. Mirrors Library's toolbar/chip
// pattern for visual consistency.
export function Channels({
  onOpenChannel,
  search = "",
  onSearchChange,
  onPendingChanged,
  live = [],
}: {
  // onPendingChanged — a deleted channel takes its inbox items with it
  // (channel_videos cascades) and records no activity event, so the rail's
  // count is the shell's to re-read.
  onPendingChanged?: () => void;
  // live — the newest activity events off the session's SSE stream. A scan
  // changes what a row says (its pending count, its newest video, dormancy),
  // and with the chips no longer refetching, a scan landing is what refreshes
  // the list — the same signal the channel page uses.
  live?: ActivityEvent[];
  // onOpenChannel — optional: wired by App (Task 11), rendered as channel
  // name links in Task 15.
  onOpenChannel?: (id: string) => void;
  // search/onSearchChange — the page's query, owned by App so that it survives
  // navigating to a channel and back. Filters by name/handle, client-side,
  // since the whole list is already in memory.
  search?: string;
  onSearchChange?: (value: string) => void;
} = {}) {
  const [filter, setFilter] = useState<ChannelFilter>("subscribed");
  const [sort, setSort] = useState<ChannelSort>("name");
  const [error, setError] = useState<string | null>(null);
  // notice carries the outcome of the ⋮ menu's "Scan now" — an inline banner
  // under the chips, matching the channel tabs' own scan feedback. There is no
  // shared toast component in the app.
  const [notice, setNotice] = useState<string | null>(null);
  // pendingDelete holds the channel the ⋮ menu's Delete opened the confirm
  // dialog for; deleteBusy disables the dialog while the request is in flight.
  const [pendingDelete, setPendingDelete] = useState<Channel | null>(null);
  const [deleteBusy, setDeleteBusy] = useState(false);
  const [tombstones, setTombstones] = useState<AutoUnsubscribedChannel[]>([]);
  // allChannels is the whole list, the one thing fetched. The chip's rows, the
  // chip counts and the review band are all read off it: a chip narrows it in
  // place (channelMatchesFilter), the counts are the size of each narrowing,
  // and the band needs the dormant rows whatever chip is lit.
  const [allChannels, setAllChannels] = useState<Channel[]>([]);
  const dormant = allChannels.filter((c) => c.dormant);
  // The chip's list is the unfiltered one narrowed here, not a second fetch:
  // every chip is a subset of "all", the page holds "all" for the counts and
  // the review band anyway, and the search box already narrows client-side.
  // A chip click used to be a request, and every toggle two.
  const channels = allChannels.filter((c) => channelMatchesFilter(c, filter));

  // A sequence that drops out-of-order responses: two fetches can be in
  // flight at once (a toggle's refetch racing another's), and without this
  // the slower one wins. A local mutation bumps it (see invalidateLoads), so a
  // response that left before it cannot paint the pre-mutation row back.
  const allSeq = useRef(0);

  // invalidateLoads makes every response still in flight land as stale. Called
  // by each local mutation: a list that left the server before the row was
  // toggled or deleted would otherwise arrive as the newest answer and put the
  // old row back.
  function invalidateLoads() {
    allSeq.current += 1;
  }

  useEffect(() => {
    // Drop any "Scan now" notice: it reports on one row the user clicked, and
    // that row may not even be in the list the new chip is about to show.
    // eslint-disable-next-line react-hooks/set-state-in-effect -- a reset keyed on the filter
    setNotice(null);
    // A chip click is not a request — except after a failed load, where it is
    // the one retry a user can reach without leaving the page.
    if (error) loadAll();
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [filter]);

  // Refetch when a scan lands, for any channel: the rows carry what a scan
  // changes. Keyed on the newest scan id rather than the buffer, so an
  // unrelated event (a download, a summary) does not refetch, and a scan
  // already in the buffer when the page opened does not either — the mount
  // fetch sees its result. Same shape as the channel page's.
  const newestScan = newestScanId(live);
  const seenScan = useRef<number | null>(null);
  useEffect(() => {
    if (seenScan.current === null) {
      seenScan.current = newestScan;
      return;
    }
    if (newestScan > seenScan.current) {
      seenScan.current = newestScan;
      loadAll();
    }
  }, [newestScan]);

  // The auto-unsubscribed list does not depend on the filter chips (it is
  // its own, separate surface), so it loads once on mount rather than
  // re-fetching every time the chip selection changes.
  useEffect(() => {
    listAutoUnsubscribedChannels()
      .then(setTombstones)
      .catch((e: Error) => setError(e.message));
  }, []);

  // loadAll refreshes the one list everything reads: the chip's rows, the
  // counts and the review band. Called on mount and again after anything
  // that could change it — subscribe, unsubscribe, dismiss, resubscribe,
  // delete — never on a chip click, which only narrows what is held.
  //
  // loadFailure is the message a failed load put on screen, so a later load
  // that succeeds can take down exactly that line. `error` is shared with
  // every row action and with the tombstone fetch, and their messages are not
  // this function's to clear.
  const loadFailure = useRef<string | null>(null);
  function loadAll() {
    const seq = ++allSeq.current;
    listChannels("all")
      .then((cs) => {
        if (seq !== allSeq.current) return; // a newer fetch superseded this one
        setAllChannels(cs);
        const failed = loadFailure.current;
        loadFailure.current = null;
        if (failed !== null) setError((e) => (e === failed ? null : e));
      })
      .catch((e: Error) => {
        if (seq !== allSeq.current) return;
        loadFailure.current = e.message;
        setError(e.message);
      });
  }

  useEffect(() => {
    loadAll();
  }, []);

  // Patches the one list every surface reads, so the row, the chip counts and
  // the review band move together before the refetch lands.
  function applyLocalUpdate(id: string, patch: Partial<Channel>) {
    invalidateLoads();
    setAllChannels((prev) =>
      prev.map((c) => (c.id === id ? { ...c, ...patch } : c)),
    );
  }

  async function handleToggleSubscribe(c: Channel) {
    const next = !c.subscribed;
    // Unsubscribing clears dormancy in the same breath — a channel can only be
    // dormant while subscribed — which is also what takes a row out of the review
    // band immediately when it is unsubscribed from the band itself.
    applyLocalUpdate(
      c.id,
      next ? { subscribed: true } : { subscribed: false, dormant: false },
    );
    try {
      if (next) {
        await subscribeChannel(c.id);
      } else {
        await unsubscribeChannel(c.id);
      }
      loadAll();
    } catch (err) {
      applyLocalUpdate(c.id, {
        subscribed: c.subscribed,
        dormant: c.dormant,
      });
      setError((err as Error).message);
    }
  }

  // handleScan is the ⋮ menu's "Scan now" — the same action the channel's own
  // New and Settings tabs offer, so a scan no longer means opening the channel
  // first. Wording is kept identical to those two on purpose: three surfaces
  // reporting the same backend outcome must not describe it differently.
  async function handleScan(c: Channel) {
    setError(null);
    // Drop the previous row's answer before awaiting: the banner never names a
    // channel, so a stale queued notice left up while this request is in flight
    // reads as though it were about the row just clicked. Both sibling surfaces
    // (the New and Settings tabs) clear their notice the same way.
    setNotice(null);
    try {
      const res = await scanChannel(c.id);
      // scanNotice is the one place the wording lives, so this surface cannot
      // drift from the channel page's two — which is what the note above asks
      // for and what a duplicated literal here could not guarantee.
      setNotice(scanNotice(res));
    } catch (err) {
      setNotice(null);
      setError((err as Error).message);
    }
  }

  // Flip whether peeq reads this channel's new videos before you decide on
  // them. Optimistic on the row rather than refetching the whole list: the
  // answer is one boolean the server echoes back, and a full reload would jump
  // the list under a menu the user just used. A failure puts it back.
  async function handleAutoSummary(c: Channel) {
    setError(null);
    const next = !c.auto_summary;
    // Through applyLocalUpdate like every other row toggle, so in-flight
    // fetches are invalidated and cannot put the old value back.
    applyLocalUpdate(c.id, { auto_summary: next });
    try {
      await updateChannel(c.id, { auto_summary: next });
    } catch (err) {
      applyLocalUpdate(c.id, { auto_summary: !next });
      setError((err as Error).message);
    }
  }

  // Delete is a two-step: the ⋮ menu's Delete opens the confirm dialog
  // (setPendingDelete), and the dialog's Delete button runs it (confirmDelete).
  // Auto-add and the format override are no longer on the row — they live on
  // the channel's own Settings tab now.
  async function confirmDelete() {
    const c = pendingDelete;
    if (!c) return;
    setDeleteBusy(true);
    try {
      await deleteChannel(c.id);
      onPendingChanged?.();
      invalidateLoads();
      setAllChannels((prev) => prev.filter((x) => x.id !== c.id));
      // A "Scan now" notice may be reporting on the row that just vanished;
      // leaving it up promises a scan for a channel that no longer exists.
      setNotice(null);
      setPendingDelete(null);
    } catch (err) {
      // Close the dialog on failure, the same as the detail Settings delete:
      // the error line renders at the top of the page, and the fixed, dimmed
      // modal scrim would otherwise hide it — leaving the click looking dead.
      setPendingDelete(null);
      setError((err as Error).message);
    } finally {
      setDeleteBusy(false);
    }
  }

  // handleKeepDormant dismisses one channel's dormancy flag (the "Keep
  // subscribed" action in the review band). Applied optimistically — the row
  // leaves the band the moment its dormant flag clears, since the band reads
  // allChannels — and reverted with an error line on failure.
  async function handleKeepDormant(c: Channel) {
    applyLocalUpdate(c.id, { dormant: false });
    try {
      await dismissDormantChannel(c.id);
    } catch (err) {
      applyLocalUpdate(c.id, { dormant: true });
      setError((err as Error).message);
    }
  }

  function handleKeepAllDormant() {
    for (const c of dormant) {
      handleKeepDormant(c);
    }
  }

  // handleResubscribe restores a channel peeq auto-unsubscribed: the record
  // drops out of the tombstone list and a full channel reload brings the
  // channel back into the main list under whatever filter is active.
  async function handleResubscribe(c: AutoUnsubscribedChannel) {
    try {
      await resubscribeChannel(c.id);
      setTombstones((prev) => prev.filter((x) => x.id !== c.id));
      loadAll();
    } catch (err) {
      setError((err as Error).message);
    }
  }

  // The rendered list: never the dormant channels (they live in the review
  // band), and — when the search box has a query — only those whose name,
  // handle or displayed name matches it, in the chosen order. All of it is
  // client-side: the whole list is already loaded, so there is no request to
  // make per keystroke. .filter() already returns a fresh array, so sorting it
  // in place does not touch the `channels` state.
  //
  // displayName is matched as well as name/handle, not instead of them: a
  // "From downloads" row whose metadata never resolved shows its raw UCID, and
  // searching for the very text on screen must not make the row disappear.
  const q = search.trim().toLowerCase();
  // One predicate, two uses: the rows below and the chip counts. Written once so
  // a count can never search different fields than the list it is counting.
  const listable = (c: Channel) =>
    !c.dormant &&
    (q === "" ||
      c.name.toLowerCase().includes(q) ||
      (c.handle ?? "").toLowerCase().includes(q) ||
      displayName(c).toLowerCase().includes(q));
  const visibleChannels = channels
    .filter(listable)
    .sort((a, b) => compareChannels(a, b, sort));
  const hasNonDormant = channels.some((c) => !c.dormant);

  // Chip counts are the size of each chip's narrowing of allChannels, through
  // the same predicate that narrows the rows (channelFilter.ts) — and through
  // `listable` as well, so a query in the search box narrows the numbers with
  // the list: a chip saying 40 above three rows is the number lying about
  // what clicking it does.
  const chipCount = (f: ChannelFilter) =>
    allChannels.filter(listable).filter((c) => channelMatchesFilter(c, f))
      .length;

  return (
    <>
      {/* Same toolbar as the Library: search left, sort right, chips beneath. */}
      <div className="listbar">
        <SearchField
          value={search}
          onChange={(v) => onSearchChange?.(v)}
          placeholder="Search channels"
          label="Search channels"
        />
        <select
          className={`${controlClass} sortsel push-end`}
          style={{ maxWidth: 190 }}
          value={sort}
          onChange={(e) => setSort(e.target.value as ChannelSort)}
          aria-label="Sort"
        >
          {CHANNEL_SORTS.map((o) => (
            <option key={o.id} value={o.id}>
              {o.label}
            </option>
          ))}
        </select>
      </div>
      <PillStrip lead>
        <div className="chips">
          {CHIPS.map((chip) => (
            <button
              key={chip.id}
              type="button"
              className={`chip${filter === chip.id ? " on" : ""}`}
              onClick={() => setFilter(chip.id)}
            >
              {chip.label} <Count n={chipCount(chip.id)} />
            </button>
          ))}
        </div>
      </PillStrip>
      {error ? <div className="errline">{error}</div> : null}
      {notice ? <div className="hint">{notice}</div> : null}
      <ReviewBand
        channels={dormant}
        onKeep={handleKeepDormant}
        onKeepAll={handleKeepAllDormant}
        onUnsubscribe={handleToggleSubscribe}
      />
      <div className="channel-list">
        {visibleChannels.map((c) => (
          <div key={c.id} className="channel-row chan-artrow sect">
            {c.has_banner ? (
              // An <img>, not a CSS background: a background is fetched the
              // moment the row exists, and this list has one wide banner per
              // channel. Lazy images wait until their row is near the screen.
              <div className="chan-banner" aria-hidden="true">
                <img
                  src={channelBannerUrl(c.id, c.banner_version)}
                  alt=""
                  loading="lazy"
                  decoding="async"
                />
              </div>
            ) : null}
            {c.has_avatar ? (
              <img
                className="chan-av"
                src={channelAvatarUrl(c.id, c.avatar_version)}
                alt=""
                loading="lazy"
                decoding="async"
              />
            ) : (
              <div
                className={`chan-av ${gradientClassFor(c.id)}`}
                aria-hidden="true"
              />
            )}
            <div className="channel-info">
              <div className="chan-nameline">
                <h3>
                  {onOpenChannel ? (
                    <button
                      type="button"
                      className="chan-link"
                      onClick={() => onOpenChannel(c.id)}
                    >
                      {displayName(c)}
                    </button>
                  ) : (
                    displayName(c)
                  )}
                </h3>
                {/* Auto-add lives on the channel's own Settings tab, so without
                    a marker here the list gives no hint which channels download
                    by themselves — the only way to tell was to click the
                    Auto-add chip. */}
                {c.autodownload ? (
                  <span
                    className="chan-autotag"
                    title="Auto-add is on — new videos download automatically"
                  >
                    <Icon name="download" size="12px" label="Auto-add is on" />
                  </span>
                ) : null}
                {c.keep_reads ? (
                  <span
                    className="chan-autotag"
                    title="Kept in Search — deleted videos stay searchable"
                  >
                    <Icon
                      name="search"
                      size="12px"
                      label="Kept in Search is on"
                    />
                  </span>
                ) : null}
              </div>
              <div className="channel-by">
                {c.handle ? `${c.handle}${DOT}` : ""}
                <b>{c.pending_count}</b> pending{DOT}
                <b>{c.downloaded_count}</b> downloaded
              </div>
            </div>
            {/* The star and the ⋮ menu share one plate so they read as a single
                control cluster on the row's right edge — where the banner scrim
                is at its most transparent, a plate gives them a surface to sit
                on instead of floating on the artwork. */}
            <div className="chan-rowctl">
              {/* The star both shows and toggles subscription — gold/filled when
                  subscribed, faint/outline when not. */}
              <button
                type="button"
                className={`chan-sub-star${c.subscribed ? "" : " off"}`}
                onClick={() => handleToggleSubscribe(c)}
                aria-pressed={c.subscribed}
                title={
                  c.subscribed
                    ? "Subscribed — click to unsubscribe"
                    : "Not subscribed — click to subscribe"
                }
              >
                <Icon
                  name={c.subscribed ? "starFilled" : "star"}
                  size="18px"
                  label={c.subscribed ? "Unsubscribe" : "Subscribe"}
                />
              </button>
              <RowMenu
                label={`Actions for ${displayName(c)}`}
                actions={[
                  ...(onOpenChannel
                    ? [
                        {
                          label: "Open channel",
                          icon: "externalLink" as const,
                          onClick: () => onOpenChannel(c.id),
                        },
                      ]
                    : []),
                  // Subscribed channels only: the endpoint answers 400
                  // "channel is not subscribed" otherwise, which is why the
                  // channel page hides its own Scan now the same way.
                  ...(c.subscribed
                    ? [
                        {
                          label: "Scan now",
                          icon: "clock" as const,
                          onClick: () => handleScan(c),
                        },
                      ]
                    : []),
                  // Reading is on by default for every channel, so this entry
                  // is almost always the "stop" half. It stays available on an
                  // unsubscribed channel: auto_summary lives on the channel
                  // row, and a channel resubscribed later should keep the
                  // answer the user already gave.
                  {
                    label: c.auto_summary
                      ? "Stop summarizing new videos"
                      : "Summarize new videos",
                    icon: "sparkles" as const,
                    onClick: () => handleAutoSummary(c),
                  },
                  {
                    label: "Delete channel",
                    icon: "trash",
                    danger: true,
                    onClick: () => setPendingDelete(c),
                  },
                ]}
              />
            </div>
          </div>
        ))}
      </div>
      {/* Only speak when the list is genuinely empty: no channels at all, or a
          search that hid them. When the only channels are dormant they show in
          the review band above, so "No channels yet." would contradict it —
          stay silent then, as the pre-search code did. */}
      {visibleChannels.length === 0 &&
      !error &&
      (channels.length === 0 || (q !== "" && hasNonDormant)) ? (
        <p style={{ color: "var(--color-faint)" }}>
          {/* A filtered view can be empty while channels sit one chip away, so
              every branch but "all" points at All rather than implying there is
              nothing here. Each line must also hold true when there are no
              channels at all — "every channel you added is subscribed" would
              not. */}
          {q !== "" && hasNonDormant
            ? "No channels match your search."
            : filter === "all"
              ? "No channels yet."
              : filter === "subscribed"
                ? "No subscribed channels — see All."
                : "No channels match this filter — see All."}
        </p>
      ) : null}
      <AutoUnsubscribedSection
        channels={tombstones}
        onResubscribe={handleResubscribe}
      />
      {/* Delete is confirmed in a modal, not window.confirm. Same wording as
          the channel page's own delete (channel/SettingsTab): it is the same
          irreversible action, so it must not warn less here. */}
      <ConfirmDialog
        open={pendingDelete !== null}
        title="Delete channel?"
        confirmLabel="Delete channel"
        busy={deleteBusy}
        onConfirm={confirmDelete}
        onCancel={() => setPendingDelete(null)}
      >
        {pendingDelete ? (
          <ChannelDeleteWarning
            name={displayName(pendingDelete)}
            count={pendingDelete.downloaded_count}
          />
        ) : null}
      </ConfirmDialog>
    </>
  );
}
