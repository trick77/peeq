import { memo } from "react";
import type { YtdlpVersion } from "../api/ytdlp";
import { Icon, type IconName } from "../icons";
import { CookieStatus } from "./CookieStatus";
import {
  ADD_ITEM,
  NAV_GROUPS,
  navCount,
  type NavItem,
  type ViewId,
} from "./nav";

// ViewId and the nav list moved to ./nav, which the mobile tab bar reads too.
// Re-exported here because Rail was where the rest of the app imported it from.
export type { ViewId } from "./nav";

// Add comes last: it is the least used entry, and an action rather than a place.
const RAIL_GROUPS: NavItem[][] = [...NAV_GROUPS, [ADD_ITEM]];

// railGlyph is every rail icon. Sized inline because an inline width/height
// beats any rule in index.css (see .rail-nav-ic).
function railGlyph(name: IconName) {
  return <Icon name={name} size="20px" style={{ width: 20, height: 20 }} />;
}

function RailImpl({
  active,
  onNavigate,
  pendingCount,
  activityCount,
  activityLive,
  nowPlayingDisabled = false,
  cookieStatus,
  onFixCookie,
  ytdlp,
  labelsShown,
  onToggleLabels,
}: {
  active: ViewId;
  onNavigate: (view: ViewId) => void;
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
  /** Opens the cookie setting, from the box that says the cookie is broken. */
  onFixCookie?: () => void;
  /**
   * The yt-dlp version report. The dot on Settings renders only while this
   * says an update is waiting — undefined (not yet loaded) and an up-to-date
   * binary both show nothing.
   */
  ytdlp?: YtdlpVersion;
  /** Whether each icon has its word under it. The tile's name never depends on it. */
  labelsShown: boolean;
  onToggleLabels: () => void;
}) {
  const cookieProblem = cookieStatus === "valid" ? undefined : cookieStatus;
  const ytdlpUpdate = Boolean(ytdlp?.update_available && ytdlp.latest);

  return (
    <aside className="rail">
      <nav className="rail-nav">
        {RAIL_GROUPS.map((group) => (
          <div key={group[0].id} className="rail-nav-group">
            {group.map((item) => {
              const count = navCount(item.id, {
                pendingCount,
                activityCount,
                activityLive,
              });
              // Settings is where the update is installed, so the dot sits
              // there. It is the rail's only trace of a waiting update.
              const updateDot = item.id === "settings" && ytdlpUpdate;
              // The printed word can be short, the pill stops at 99+ and a dot
              // says nothing at all: the name is where each is said in full.
              const name =
                count !== undefined
                  ? `${item.label}, ${count}`
                  : updateDot
                    ? `${item.label}, yt-dlp update available`
                    : item.label;
              return (
                <button
                  key={item.id}
                  type="button"
                  className={`rail-nav-item${item.id === active ? " active" : ""}`}
                  onClick={() => onNavigate(item.id)}
                  disabled={item.id === "player" && nowPlayingDisabled}
                  aria-current={item.id === active ? "page" : undefined}
                  aria-label={name}
                  title={name}
                >
                  <span className="rail-nav-ic">
                    {railGlyph(item.icon)}
                    {count !== undefined ? (
                      <span className="rail-nav-count" aria-hidden="true">
                        {count > 99 ? "99+" : count}
                      </span>
                    ) : null}
                    {updateDot ? (
                      <span
                        className="rail-nav-dot update"
                        aria-hidden="true"
                      />
                    ) : null}
                  </span>
                  {labelsShown ? (
                    <span className="rail-nav-label">
                      {item.short ?? item.label}
                    </span>
                  ) : null}
                </button>
              );
            })}
          </div>
        ))}
      </nav>

      <div className="rail-foot">
        {cookieProblem ? (
          <CookieStatus status={cookieProblem} onOpen={onFixCookie} />
        ) : null}
        {/* Outside the nav: a control, not a place. The name stays put because
            aria-pressed already says which way it stands. */}
        <button
          type="button"
          className="rail-nav-item rail-toggle"
          onClick={onToggleLabels}
          aria-pressed={labelsShown}
          aria-label="Rail labels"
          title={labelsShown ? "Hide labels" : "Show labels"}
        >
          <span className="rail-nav-ic">
            {railGlyph(labelsShown ? "panelLeftClose" : "panelLeftOpen")}
          </span>
          {labelsShown ? (
            <span className="rail-toggle-label" aria-hidden="true">
              Labels
            </span>
          ) : null}
        </button>
      </div>
    </aside>
  );
}

// Memoised: a shell re-render (a queue poll, an answer token) must not reach
// this unless one of its own props changed. Every prop App hands it is stable
// or a value, which is what makes the memo hold.
export const Rail = memo(RailImpl);
