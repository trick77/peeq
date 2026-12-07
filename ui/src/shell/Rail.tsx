import { memo } from "react";
import type { YtdlpVersion } from "../api/ytdlp";
import { Icon, type IconName } from "../icons";
import { CookieStatus } from "./CookieStatus";
import { YtdlpStatus } from "./YtdlpStatus";
import { SECTIONS, type ViewId } from "./nav";

// ViewId and the nav list moved to ./nav, which the mobile tab bar reads too.
// Re-exported here because Rail was where the rest of the app imported it from.
export type { ViewId } from "./nav";

// railGlyph is every rail icon: the destinations' and the toggle's. Sized
// inline because an inline width/height beats any rule in index.css (see
// .rail-nav-ic); one helper so the toggle cannot drift out of the column.
function railGlyph(name: IconName, collapsed: boolean) {
  const px = collapsed ? 22 : 18;
  return (
    <Icon name={name} size={`${px}px`} style={{ width: px, height: px }} />
  );
}

function RailImpl({
  active,
  onNavigate,
  collapsed = false,
  onToggleCollapsed,
  pendingCount,
  upNextCount,
  upNextLive,
  nowPlayingDisabled = false,
  cookieStatus,
  cookieUpdatedAtLabel,
  ytdlp,
}: {
  active: ViewId;
  onNavigate: (view: ViewId) => void;
  /**
   * Icon-only rail. App owns the flag because the same state also swaps the
   * shell's grid track, and it is already derived there: on a phone the rail is
   * not rendered at all, so this is never true for want of room.
   */
  collapsed?: boolean;
  onToggleCollapsed?: () => void;
  /**
   * Badge count for "Inbox" — new uploads awaiting a keep/ignore decision.
   * Deliberately not defaulted to 0: `undefined` means "not loaded yet", which
   * is not the same claim as "there are none". A default would have the pill
   * assert an empty inbox on every cold paint until the first fetch lands.
   */
  pendingCount?: number;
  /**
   * Work in "Up next" — running plus waiting, across both lanes. Same
   * undefined-is-not-zero rule as pendingCount. Housekeeping (scans,
   * metadata refreshes, retention) is never counted: it is scheduled work peeq
   * does on its own, not a backlog anyone is waiting on.
   */
  upNextCount?: number;
  /**
   * Whether a download or a summary is actually RUNNING. The pill needs both:
   * a count says how much there is, this says it is moving. Waiting-but-frozen
   * work — everything paused, YouTube blocked — shows no pill, because a number
   * that never falls reads as progress when nothing is happening. The pause
   * banner above the page is the louder signal about why.
   */
  upNextLive?: boolean;
  /**
   * The server says nothing is playing. Unlike an empty Inbox, an empty "Now
   * playing" is not a page worth opening — it can only say "Nothing playing" —
   * so the item says it first. App passes true only on a definite answer:
   * not-yet-loaded and a failed read both leave it enabled.
   */
  nowPlayingDisabled?: boolean;
  cookieStatus?: string;
  cookieUpdatedAtLabel?: string;
  /**
   * The yt-dlp version report. The foot row and the dot on Settings render
   * only while this says an update is waiting — undefined (not yet loaded)
   * and an up-to-date binary both show nothing.
   */
  ytdlp?: YtdlpVersion;
}) {
  // No focus handling on collapse, deliberately. Collapsing unmounts labels,
  // section headings, the brand row and the foot — none of them focusable —
  // while the destinations and the toggle stay the same DOM nodes, so focus
  // is never dropped. Moving it anyway stole it: App collapses the rail on
  // its own when an iPad's trackpad is undocked, mid-typing in Search or Ask.
  // RailFocus.test.tsx fails if something focusable starts to unmount.

  const showCookie = cookieStatus !== undefined;
  // One derivation for both "is there a foot" and "is there a yt-dlp row", so
  // the two cannot drift into an empty, padded foot.
  const ytdlpUpdate =
    ytdlp?.update_available && ytdlp.latest
      ? { version: ytdlp.version, latest: ytdlp.latest }
      : undefined;

  return (
    <aside className={`rail${collapsed ? " collapsed" : ""}`}>
      {/* Collapsed there is no word to show, and the band used to hold only
          the toggle — which put a control above Now playing, the first
          destination. The toggle sits under the nav in both states. */}
      {collapsed ? null : (
        <div className="rail-brand">
          <b>Peeq</b>
        </div>
      )}

      <nav className="rail-nav">
        {SECTIONS.map((section) => (
          // display:contents keeps each section's items as direct flex
          // children of .rail-nav, so the nav's gap (none expanded, 2px
          // between collapsed tiles) applies within a section too.
          <div key={section.label} style={{ display: "contents" }}>
            {collapsed ? null : (
              <div className="rail-nav-label">{section.label}</div>
            )}
            {section.items.map((item) => {
              const count =
                item.id === "inbox"
                  ? pendingCount
                  : item.id === "upnext"
                    ? upNextCount
                    : item.count;
              // Nothing dims. Inbox and Up next used to fade to 42% when empty
              // so the rail read as a to-do list; they no longer do, because a
              // nav item whose strength changes under you is harder to aim at
              // than one that always looks the same, and an empty page is not a
              // lesser destination. Emptiness is said by the absent count pill
              // and by the page's own empty state, both of which are honest
              // without touching the item's weight.
              //
              // Up next needs something running before it shows a
              // number — see upNextLive. Every other counted item shows its
              // count whenever it has one.
              const showCount =
                count !== undefined &&
                count > 0 &&
                (item.id !== "upnext" || upNextLive === true);
              // Collapsed, the label is unmounted rather than hidden — nothing
              // about it animates, only the shell's grid track does — so the
              // button would lose its accessible name. aria-label carries it,
              // and carries the count with it: a dot can say "there is
              // something" but not how much, and a screen reader gets neither
              // from a bare glyph.
              // Settings is where the update is installed, so it carries the
              // dot in both states: collapsed, the foot row is gone and this is
              // the only trace of it.
              const updateDot =
                item.id === "settings" && ytdlpUpdate !== undefined;
              const ariaLabel = collapsed
                ? showCount
                  ? `${item.label}, ${count}`
                  : updateDot
                    ? `${item.label}, yt-dlp update available`
                    : item.label
                : undefined;
              return (
                <button
                  key={item.id}
                  type="button"
                  className={`rail-nav-item${item.id === active ? " active" : ""}`}
                  onClick={() => onNavigate(item.id)}
                  disabled={item.id === "player" && nowPlayingDisabled}
                  aria-current={item.id === active ? "page" : undefined}
                  aria-label={ariaLabel}
                >
                  <span className="rail-nav-ic">
                    {railGlyph(item.icon, collapsed)}
                    {/* Collapsed there is no room beside a centred icon for the
                        count pill, and dropping the signal outright would cost
                        the rail the one thing it says about the Inbox. The dot
                        keeps "there is something in there" at a size that
                        fits; the number is in the aria-label above. */}
                    {collapsed && showCount ? (
                      <span
                        className={`rail-nav-dot${item.hot ? " hot" : ""}`}
                        aria-hidden="true"
                      />
                    ) : null}
                    {updateDot ? (
                      <span
                        className="rail-nav-dot update"
                        aria-hidden="true"
                      />
                    ) : null}
                  </span>
                  {collapsed ? null : item.label}
                  {!collapsed && showCount ? (
                    <span className={`rail-nav-count${item.hot ? " hot" : ""}`}>
                      {count}
                    </span>
                  ) : null}
                </button>
              );
            })}
          </div>
        ))}
      </nav>

      {/* Looks like a destination row — same glyph column and sizes, a word
          when there is room, the icon alone collapsed — but is not one, so it
          does not carry .rail-nav-item (the class App and the tests read as
          "a destination") and sits outside the <nav>; the CSS gives
          .rail-collapse the same look. The aria-label keeps the visible word
          in it ("Collapse sidebar"). Directly under the destinations it
          resizes, not in the bottom-pinned foot: there the status rows below
          it (async, and gone when collapsed) pushed it up and down. */}
      {onToggleCollapsed ? (
        <div className="rail-toggle">
          <button
            type="button"
            className="rail-collapse"
            onClick={onToggleCollapsed}
            aria-label={collapsed ? "Expand sidebar" : "Collapse sidebar"}
            aria-expanded={!collapsed}
          >
            <span className="rail-nav-ic">
              {railGlyph("panelLeft", collapsed)}
            </span>
            {collapsed ? null : "Collapse"}
          </button>
        </div>
      ) : null}

      {/* The dock says two sentences — a cookie's age, a yt-dlp release — and
          neither survives 64px. It goes when the rail collapses, the way it
          already goes on a phone. With no row to show (status not loaded yet,
          no update waiting) there is no foot either: an empty one is still
          12px of padding plus the safe-area inset. */}
      {!collapsed && (showCookie || ytdlpUpdate) ? (
        <div className="rail-foot">
          {showCookie ? (
            <CookieStatus
              status={cookieStatus}
              updatedAtLabel={cookieUpdatedAtLabel}
            />
          ) : null}
          {ytdlpUpdate ? (
            <YtdlpStatus
              version={ytdlpUpdate.version}
              latest={ytdlpUpdate.latest}
            />
          ) : null}
        </div>
      ) : null}
    </aside>
  );
}

// Memoised: a shell re-render (a queue poll, an answer token) must not reach
// this unless one of its own props changed. Every prop App hands it is stable
// or a value, which is what makes the memo hold.
export const Rail = memo(RailImpl);
