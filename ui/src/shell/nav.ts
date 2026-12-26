import type { IconName } from "../icons";

// ViewId enumerates the destinations App routes to. App.tsx owns the actual
// view-state (manual, no router lib — see App.tsx); the rail and the mobile
// tab bar are purely presentational plus the onNavigate callback.
//
// "channel" is a detail destination reached by clicking a channel name, not
// a nav entry — deliberately absent from NAV_GROUPS below, like "player" is
// reached from a video card. `active` simply matches nothing then.
export type ViewId =
  | "library"
  | "player"
  | "search"
  | "add"
  | "inbox"
  | "activity"
  | "channels"
  | "channel"
  | "settings"
  // share is the public /s/<token> page — reached only by a share link, never
  // a nav item, and rendered chromeless (no rail/top bar) above the app shell.
  | "share";

export type NavItem = {
  id: ViewId;
  label: string;
  /** What a rail tile or a phone's tab prints, where the label does not fit. */
  short?: string;
  icon: IconName;
};

// What you watch, what needs you or is under way, and the setup. The groups
// carry no headings: seven entries do not need three titles.
export const NAV_GROUPS: NavItem[][] = [
  [
    // First: playback survives leaving the player page, so this is the way back
    // to something already in progress.
    {
      id: "player",
      label: "Now playing",
      short: "Playing",
      icon: "circlePlay",
    },
    { id: "library", label: "Library", icon: "library" },
    { id: "channels", label: "Channels", icon: "tv" },
    { id: "search", label: "Search", icon: "search" },
  ],
  [
    { id: "inbox", label: "Inbox", icon: "inbox" },
    { id: "activity", label: "Activity", icon: "history" },
  ],
  [{ id: "settings", label: "Settings", icon: "settings" }],
];

// Adding is an action, not a place to browse, so it is no part of NAV_GROUPS:
// the rail puts it last, in a group of its own, and a phone lists it under
// More.
export const ADD_ITEM: NavItem = {
  id: "add",
  label: "Add a video or channel",
  short: "Add",
  icon: "plus",
};

// A tab bar holds about five targets before they stop being thumb-sized. These
// four are what a phone is used for: decide, watch, check. The rest sits one tap
// deeper behind "More".
export const TAB_IDS: ViewId[] = ["library", "inbox", "player", "activity"];

const NAV_ITEMS: NavItem[] = NAV_GROUPS.flat();

// Looked up and filtered rather than asserted non-null: a TAB_IDS entry that no
// group carries then costs the bar one tab, not the whole phone UI.
export const TAB_ITEMS: NavItem[] = TAB_IDS.map((id) =>
  NAV_ITEMS.find((i) => i.id === id),
).filter((i): i is NavItem => i !== undefined);

export const MORE_ITEMS: NavItem[] = [
  ADD_ITEM,
  ...NAV_ITEMS.filter((i) => !TAB_IDS.includes(i.id)),
];

// navCount is the number a destination shows, or undefined for none. Activity's
// needs something actually running: a count that never falls reads as progress
// while everything is paused.
export function navCount(
  id: ViewId,
  counts: {
    pendingCount?: number;
    activityCount?: number;
    activityLive?: boolean;
  },
): number | undefined {
  const n =
    id === "inbox"
      ? counts.pendingCount
      : id === "activity" && counts.activityLive
        ? counts.activityCount
        : undefined;
  return n !== undefined && n > 0 ? n : undefined;
}
