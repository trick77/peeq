import { memo } from "react";
import type { YtdlpVersion } from "../api/ytdlp";
import { Icon, type IconName } from "../icons";
import { Count } from "../components/Count";
import { CookieStatus } from "./CookieStatus";
import { YtdlpStatus } from "./YtdlpStatus";
import { ADD_ITEM, NAV_GROUPS, navCount, type ViewId } from "./nav";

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
  activityCount,
  activityLive,
  nowPlayingDisabled = false,
  cookieStatus,
  onFixCookie,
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
   * is not the same claim as "there are none".
   */
  pendingCount?: number;
  /**
   * Jobs running plus waiting, across downloads and summaries. Peeq's own
   * housekeeping is never counted: nobody is waiting on it.
   */
  activityCount?: number;
  /** Whether one of those jobs is actually RUNNING, see navCount. */
  activityLive?: boolean;
  /**
   * The server says nothing is playing. Unlike an empty Inbox, an empty "Now
   * playing" is not a page worth opening — it can only say "Nothing playing" —
   * so the item says it first. App passes true only on a definite answer:
   * not-yet-loaded and a failed read both leave it enabled.
   */
  nowPlayingDisabled?: boolean;
  cookieStatus?: string;
  /** Opens the cookie setting, from the row that says the cookie is broken. */
  onFixCookie?: () => void;
  /**
   * The yt-dlp version report. The foot row and the dot on Settings render
   * only while this says an update is waiting — undefined (not yet loaded)
   * and an up-to-date binary both show nothing.
   */
  ytdlp?: YtdlpVersion;
}) {
  // No focus handling on collapse, deliberately: every focusable here stays the
  // same DOM node in both states, so focus is never dropped. Moving it anyway
  // stole it: App collapses the rail on its own when an iPad's trackpad is
  // undocked, mid-typing in Search or Ask. RailFocus.test.tsx fails if
  // something focusable starts to unmount.

  const cookieProblem = cookieStatus === "valid" ? undefined : cookieStatus;
  const ytdlpUpdate =
    ytdlp?.update_available && ytdlp.latest
      ? { version: ytdlp.version, latest: ytdlp.latest }
      : undefined;

  return (
    <aside className={`rail${collapsed ? " collapsed" : ""}`}>
      <div className="rail-brand">
        {collapsed ? null : <b>Peeq</b>}
        <button
          type="button"
          className={`rail-add${active === ADD_ITEM.id ? " active" : ""}`}
          onClick={() => onNavigate(ADD_ITEM.id)}
          aria-label={ADD_ITEM.label}
          aria-current={active === ADD_ITEM.id ? "page" : undefined}
          title={ADD_ITEM.label}
        >
          {railGlyph(ADD_ITEM.icon, collapsed)}
        </button>
      </div>

      <nav className="rail-nav">
        {NAV_GROUPS.map((group) => (
          <div key={group[0].id} className="rail-nav-group">
            {group.map((item) => {
              const count = navCount(item.id, {
                pendingCount,
                activityCount,
                activityLive,
              });
              // Settings is where the update is installed, so it carries the
              // dot in both states: collapsed, the foot row is gone and this is
              // the only trace of it.
              const updateDot =
                item.id === "settings" && ytdlpUpdate !== undefined;
              // Collapsed, the label is unmounted, so the button would lose its
              // name; the count goes with it, because a dot can say "there is
              // something" but not how much.
              const ariaLabel = collapsed
                ? count !== undefined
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
                    {collapsed && count !== undefined ? (
                      <span className="rail-nav-dot" aria-hidden="true" />
                    ) : null}
                    {updateDot ? (
                      <span
                        className="rail-nav-dot update"
                        aria-hidden="true"
                      />
                    ) : null}
                  </span>
                  {collapsed ? null : item.label}
                  {!collapsed && count !== undefined ? (
                    <Count n={count} tone="accent" />
                  ) : null}
                </button>
              );
            })}
          </div>
        ))}
      </nav>

      {/* Looks like a destination row but is not one, so it does not carry
          .rail-nav-item (the class App and the tests read as "a destination")
          and sits outside the <nav>. The aria-label keeps the visible word in
          it ("Collapse sidebar"). Directly under the destinations it resizes,
          not in the bottom-pinned foot: there the status rows pushed it up and
          down. */}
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

      {/* A broken cookie stops everything, so its row survives the collapse as
          an icon; the yt-dlp sentence does not fit 64px and leaves its dot on
          Settings. No row, no foot: an empty one is still 12px of padding. */}
      {cookieProblem || (ytdlpUpdate && !collapsed) ? (
        <div className="rail-foot">
          {cookieProblem ? (
            <CookieStatus
              status={cookieProblem}
              onOpen={onFixCookie}
              compact={collapsed}
            />
          ) : null}
          {ytdlpUpdate && !collapsed ? (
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
