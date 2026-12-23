import { describe, it, expect, vi, beforeEach } from "vitest";
import { render, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { Channels } from "./Channels";
import type { Channel } from "../api/types";

function baseChannel(overrides: Partial<Channel> = {}): Channel {
  return {
    id: "c1",
    handle: "@addedguy",
    name: "Added Channel",
    subscribed: false,
    autodownload: false,
    auto_summary: true,
    keep_reads: false,
    format_override: "",
    pending_count: 3,
    downloaded_count: 0,
    added: true,
    dormant: false,
    ...overrides,
  };
}

const notSubscribed = baseChannel();
const subscribed = baseChannel({
  id: "c2",
  handle: "@subbedguy",
  name: "Subbed Channel",
  subscribed: true,
  autodownload: true,
  keep_reads: true,
  downloaded_count: 12,
  pending_count: 0,
});

vi.mock("../api/channels", () => ({
  listChannels: vi.fn(),
  updateChannel: vi.fn(),
  subscribeChannel: vi.fn(),
  unsubscribeChannel: vi.fn(),
  deleteChannel: vi.fn(),
  getChannel: vi.fn(),
  scanChannel: vi.fn(),
  channelAvatarUrl: (id: string) => `/api/channels/${id}/avatar`,
  channelBannerUrl: (id: string) => `/api/channels/${id}/banner`,
  listAutoUnsubscribedChannels: vi.fn(),
  dismissDormantChannel: vi.fn(),
  resubscribeChannel: vi.fn(),
}));

import {
  listChannels,
  subscribeChannel,
  unsubscribeChannel,
  deleteChannel,
  listAutoUnsubscribedChannels,
  dismissDormantChannel,
  resubscribeChannel,
  scanChannel,
} from "../api/channels";

// openRowMenu clicks a row's ⋮ trigger so its actions (Open, Delete) become
// clickable: subscribe/unsubscribe now lives on the inline star, but the rest
// of the per-row actions are folded into a single popover menu.
async function openRowMenu(
  user: ReturnType<typeof userEvent.setup>,
  row: HTMLElement,
) {
  await user.click(within(row).getByRole("button", { name: /actions for/i }));
}

// showAll switches the page from its default Subscribed chip to All, so a
// test about rows the fixtures mark as not subscribed can see them. The chips
// narrow the one fetched list in place, so this costs no request.
async function showAll() {
  await userEvent.click(await screen.findByRole("button", { name: /^All\b/ }));
}

describe("Channels", () => {
  beforeEach(() => {
    vi.mocked(listChannels).mockReset();
    vi.mocked(subscribeChannel).mockReset();
    vi.mocked(unsubscribeChannel).mockReset();
    vi.mocked(deleteChannel).mockReset();
    vi.mocked(listChannels).mockResolvedValue([notSubscribed, subscribed]);
    vi.mocked(subscribeChannel).mockResolvedValue({ status: "subscribed" });
    vi.mocked(unsubscribeChannel).mockResolvedValue({ status: "unsubscribed" });
    vi.mocked(deleteChannel).mockResolvedValue(undefined);
    vi.mocked(listAutoUnsubscribedChannels).mockReset();
    vi.mocked(listAutoUnsubscribedChannels).mockResolvedValue([]);
    vi.mocked(dismissDormantChannel).mockReset();
    vi.mocked(dismissDormantChannel).mockResolvedValue({ status: "dismissed" });
    vi.mocked(resubscribeChannel).mockReset();
    vi.mocked(resubscribeChannel).mockResolvedValue({ status: "subscribed" });
  });

  it("lists both not-subscribed and subscribed channels", async () => {
    render(<Channels />);
    await showAll();
    expect(await screen.findByText("Added Channel")).toBeInTheDocument();
    expect(screen.getByText("Subbed Channel")).toBeInTheDocument();
  });

  it("clicking a not-subscribed channel's star calls subscribeChannel", async () => {
    const user = userEvent.setup();
    render(<Channels />);
    await showAll();
    await screen.findByText("Added Channel");
    const row = screen
      .getByText("Added Channel")
      .closest(".channel-row") as HTMLElement;
    await user.click(within(row).getByRole("button", { name: /^subscribe$/i }));
    await waitFor(() => {
      expect(subscribeChannel).toHaveBeenCalledWith("c1");
    });
  });

  it("clicking a subscribed channel's star calls unsubscribeChannel", async () => {
    const user = userEvent.setup();
    render(<Channels />);
    await screen.findByText("Subbed Channel");
    const row = screen
      .getByText("Subbed Channel")
      .closest(".channel-row") as HTMLElement;
    await user.click(within(row).getByRole("button", { name: /unsubscribe/i }));
    await waitFor(() => {
      expect(unsubscribeChannel).toHaveBeenCalledWith("c2");
    });
  });

  // The page opens on Subscribed, not All: it is about the channels you follow,
  // and defaulting to All led with channels the user never subscribed to.
  it("opens on the subscribed chip, narrowing the one list it fetches", async () => {
    render(<Channels />);
    expect(await screen.findByText("Subbed Channel")).toBeInTheDocument();
    expect(screen.queryByText("Added Channel")).not.toBeInTheDocument();
    expect(screen.getByRole("button", { name: /^Subscribed\b/ })).toHaveClass(
      "on",
    );
    expect(listChannels).toHaveBeenCalledTimes(1);
    expect(listChannels).toHaveBeenCalledWith("all");
  });

  // Each chip carries the number of channels it would show. They are counted off
  // the unfiltered list — the active chip's own list holds one slice and could
  // never speak for the other four — using the same predicates the server's
  // ?filter= clauses apply.
  it("counts each filter the way the server defines it", async () => {
    const roster = [
      // added + subscribed + autodownload on
      baseChannel({
        id: "c1",
        name: "Auto One",
        subscribed: true,
        autodownload: true,
      }),
      // added + subscribed, autodownload off
      baseChannel({ id: "c2", name: "Subbed Two", subscribed: true }),
      // added, never subscribed
      baseChannel({ id: "c3", name: "Added Three" }),
      // never added — in the list only because a download came from it
      baseChannel({ id: "c4", name: "Download Four", added: false }),
    ];
    const countFor = (label: string) =>
      Array.from(document.querySelectorAll(".chips .chip"))
        .find((c) => c.textContent?.startsWith(label))
        ?.querySelector(".labelcount")?.textContent;
    vi.mocked(listChannels).mockResolvedValue(roster);
    render(<Channels />);
    await screen.findByText("Auto One");

    await waitFor(() => expect(countFor("All")).toBe("4"));
    expect(countFor("Subscribed")).toBe("2");
    // added && !subscribed — the download-only row has no subscription either,
    // and must not land here.
    expect(countFor("Not subscribed")).toBe("1");
    expect(countFor("From downloads")).toBe("1");
    expect(countFor("Auto-add")).toBe("1");
  });

  it("filter chips narrow the list in place, without another request", async () => {
    const user = userEvent.setup();
    render(<Channels />);
    await screen.findByText("Subbed Channel");
    expect(listChannels).toHaveBeenCalledTimes(1);

    await user.click(screen.getByRole("button", { name: /^All\b/ }));
    expect(screen.getByText("Added Channel")).toBeInTheDocument();
    expect(screen.getByText("Subbed Channel")).toBeInTheDocument();

    // "Not subscribed" is the label; the predicate is added && !subscribed.
    await user.click(screen.getByRole("button", { name: /^Not subscribed\b/ }));
    expect(screen.getByText("Added Channel")).toBeInTheDocument();
    expect(screen.queryByText("Subbed Channel")).not.toBeInTheDocument();

    await user.click(screen.getByRole("button", { name: /^Subscribed\b/ }));
    expect(screen.getByText("Subbed Channel")).toBeInTheDocument();
    expect(screen.queryByText("Added Channel")).not.toBeInTheDocument();

    expect(listChannels).toHaveBeenCalledTimes(1);
  });

  describe("Scan now", () => {
    beforeEach(() => {
      vi.mocked(scanChannel).mockReset();
      vi.mocked(scanChannel).mockResolvedValue({ status: "scheduled" });
    });

    it("schedules a scan and reports it", async () => {
      const user = userEvent.setup();
      render(<Channels />);
      await screen.findByText("Subbed Channel");
      const row = screen
        .getByText("Subbed Channel")
        .closest(".channel-row") as HTMLElement;

      await openRowMenu(user, row);
      await user.click(screen.getByRole("menuitem", { name: /scan now/i }));

      await waitFor(() => expect(scanChannel).toHaveBeenCalledWith("c2"));
      expect(
        await screen.findByText(
          "Added to the scan queue — usually done within a minute.",
        ),
      ).toBeInTheDocument();
    });

    it("reports the backend's reason when the scan is blocked", async () => {
      const user = userEvent.setup();
      vi.mocked(scanChannel).mockResolvedValue({
        status: "blocked",
        reason: "YouTube access is paused.",
      });
      render(<Channels />);
      await screen.findByText("Subbed Channel");
      const row = screen
        .getByText("Subbed Channel")
        .closest(".channel-row") as HTMLElement;

      await openRowMenu(user, row);
      await user.click(screen.getByRole("menuitem", { name: /scan now/i }));

      expect(
        await screen.findByText("YouTube access is paused."),
      ).toBeInTheDocument();
    });
  });

  it("the search box filters the list by name or handle", async () => {
    const { rerender } = render(<Channels search="" />);
    await showAll();
    await screen.findByText("Added Channel");
    expect(screen.getByText("Subbed Channel")).toBeInTheDocument();

    // "subbed" matches the Subbed Channel (name + @subbedguy handle) but not
    // the Added Channel.
    rerender(<Channels search="subbed" />);
    expect(screen.getByText("Subbed Channel")).toBeInTheDocument();
    expect(screen.queryByText("Added Channel")).not.toBeInTheDocument();

    // A query that matches nothing shows the search-specific empty state, not
    // the "No channels yet." one (channels do exist — the query hid them).
    rerender(<Channels search="zzzzz" />);
    expect(
      screen.getByText("No channels match your search."),
    ).toBeInTheDocument();
  });

  it("delete opens a confirm dialog, then calls deleteChannel", async () => {
    const user = userEvent.setup();
    render(<Channels />);
    await showAll();
    await screen.findByText("Added Channel");
    const row = screen
      .getByText("Added Channel")
      .closest(".channel-row") as HTMLElement;
    await openRowMenu(user, row);
    await user.click(
      within(row).getByRole("menuitem", { name: /delete channel/i }),
    );
    // The dialog must name the channel, its video count, that "kept forever"
    // videos go too, and that it cannot be undone — the same four things the
    // channel page's own delete says.
    const dialog = await screen.findByRole("dialog");
    expect(dialog).toHaveTextContent("Added Channel");
    expect(dialog).toHaveTextContent("0 videos");
    expect(dialog).toHaveTextContent(/including any you kept forever/);
    expect(dialog).toHaveTextContent(/cannot be undone/);
    await user.click(
      within(dialog).getByRole("button", { name: /delete channel/i }),
    );
    await waitFor(() => {
      expect(deleteChannel).toHaveBeenCalledWith("c1");
    });
  });

  it("clicking a channel's name opens its page", async () => {
    const user = userEvent.setup();
    const onOpenChannel = vi.fn();
    render(<Channels onOpenChannel={onOpenChannel} />);
    await showAll();
    await screen.findByText("Added Channel");

    await user.click(screen.getByRole("button", { name: "Added Channel" }));

    expect(onOpenChannel).toHaveBeenCalledWith("c1");
  });

  // A failed delete must close the modal, or its error line (rendered at the
  // top of the page) sits hidden behind the fixed scrim and the click looks
  // dead — the same reason the detail Settings delete closes on error.
  it("a failed delete closes the dialog and shows the error", async () => {
    const user = userEvent.setup();
    vi.mocked(deleteChannel).mockRejectedValue(new Error("nope, still busy"));
    render(<Channels />);
    await showAll();
    await screen.findByText("Added Channel");
    const row = screen
      .getByText("Added Channel")
      .closest(".channel-row") as HTMLElement;
    await openRowMenu(user, row);
    await user.click(
      within(row).getByRole("menuitem", { name: /delete channel/i }),
    );
    const dialog = await screen.findByRole("dialog");
    await user.click(
      within(dialog).getByRole("button", { name: /delete channel/i }),
    );
    expect(await screen.findByText("nope, still busy")).toBeInTheDocument();
    await waitFor(() =>
      expect(screen.queryByRole("dialog")).not.toBeInTheDocument(),
    );
  });

  describe("dormant review band", () => {
    const dormant = baseChannel({
      id: "c4",
      handle: "@quietguy",
      name: "Quiet Channel",
      subscribed: true,
      dormant: true,
      last_video_at: "2020-01-01 00:00:00",
      downloaded_count: 142,
    });

    it("shows the review band with a count when channels are dormant", async () => {
      vi.mocked(listChannels).mockResolvedValue([
        notSubscribed,
        subscribed,
        dormant,
      ]);
      render(<Channels />);
      expect(
        await screen.findByText("1 channel needs review"),
      ).toBeInTheDocument();
      expect(screen.getByText("Quiet Channel")).toBeInTheDocument();
    });

    it("dismissing a dormant channel removes it from the band", async () => {
      const user = userEvent.setup();
      vi.mocked(listChannels).mockResolvedValue([
        notSubscribed,
        subscribed,
        dormant,
      ]);
      render(<Channels />);
      await screen.findByText("1 channel needs review");
      const row = screen
        .getByText("Quiet Channel")
        .closest(".channel-row") as HTMLElement;
      await user.click(
        within(row).getByRole("button", { name: /keep subscribed/i }),
      );

      await waitFor(() =>
        expect(dismissDormantChannel).toHaveBeenCalledWith("c4"),
      );
      // The band itself disappears (nothing left to review) — the channel
      // moves into the main list rather than vanishing from the page.
      await waitFor(() =>
        expect(screen.queryByText(/needs? review/)).not.toBeInTheDocument(),
      );
      expect(screen.getByText("Quiet Channel").closest(".band")).toBeNull();
    });
  });

  describe("auto-unsubscribed section", () => {
    const tombstone = {
      id: "c5",
      handle: "@vanished",
      name: "Vanished Channel",
      reason: "deleted",
      at: "2026-07-12 09:00:00",
    };

    it("re-subscribing moves the channel back into the main list", async () => {
      const user = userEvent.setup();
      vi.mocked(listAutoUnsubscribedChannels).mockResolvedValue([tombstone]);
      render(<Channels />);
      await screen.findByText("Vanished Channel");
      expect(screen.getByText(/deleted on YouTube/i)).toBeInTheDocument();

      const revived = baseChannel({
        id: "c5",
        handle: "@vanished",
        name: "Vanished Channel",
        subscribed: true,
      });
      vi.mocked(listChannels).mockResolvedValue([
        notSubscribed,
        subscribed,
        revived,
      ]);

      const row = screen
        .getByText("Vanished Channel")
        .closest(".tomb-row") as HTMLElement;
      await user.click(
        within(row).getByRole("button", { name: /re-subscribe/i }),
      );

      await waitFor(() =>
        expect(resubscribeChannel).toHaveBeenCalledWith("c5"),
      );
      await waitFor(() =>
        expect(
          screen.queryByText(/deleted on YouTube/i),
        ).not.toBeInTheDocument(),
      );
      expect(await screen.findByText("Vanished Channel")).toBeInTheDocument();
      const revivedRow = screen
        .getByText("Vanished Channel")
        .closest(".channel-row") as HTMLElement;
      expect(revivedRow.className).toContain("sect");
    });
  });

  describe("the toolbar", () => {
    // rowNames reads the rendered order of the channel list. Ordering is the
    // whole point of these tests, so they assert on the sequence, never on
    // mere presence.
    function rowNames(): string[] {
      // The name is the <h3>, not the .chan-link inside it — that button only
      // exists when onOpenChannel is wired, which these renders do not do.
      return Array.from(document.querySelectorAll(".channel-row h3"))
        .map((el) => el.textContent?.trim() ?? "")
        .filter(Boolean);
    }

    const alpha = baseChannel({
      id: "a",
      name: "Alpha",
      handle: "@alpha",
      subscribed: true,
      downloaded_count: 5,
      pending_count: 1,
      last_video_at: "2026-07-01 00:00:00",
      first_seen_at: "2026-01-01 00:00:00",
    });
    const mid = baseChannel({
      id: "m",
      name: "Mango",
      handle: "@mango",
      subscribed: true,
      downloaded_count: 40,
      pending_count: 9,
      last_video_at: "2026-07-20 00:00:00",
      first_seen_at: "2026-06-01 00:00:00",
    });
    const zulu = baseChannel({
      id: "z",
      name: "Zulu",
      handle: "@zulu",
      subscribed: true,
      downloaded_count: 1,
      pending_count: 0,
      last_video_at: "2026-07-10 00:00:00",
      first_seen_at: "2026-03-01 00:00:00",
    });

    beforeEach(() => {
      // Deliberately not already in name order: a passing A–Z assertion has to
      // come from the component's own sort, not from the fixture's order.
      vi.mocked(listChannels).mockResolvedValue([mid, zulu, alpha]);
    });

    it("defaults to name A–Z, matching the order the API has always returned", async () => {
      render(<Channels />);
      await screen.findByText("Alpha");
      expect(rowNames()).toEqual(["Alpha", "Mango", "Zulu"]);
    });

    it.each([
      ["Newest video", ["Mango", "Zulu", "Alpha"]],
      ["Most videos", ["Mango", "Alpha", "Zulu"]],
    ])("reorders the list for %s", async (label, expected) => {
      const user = userEvent.setup();
      render(<Channels />);
      await screen.findByText("Alpha");

      await user.selectOptions(
        screen.getByRole("combobox", { name: "Sort" }),
        label,
      );

      expect(rowNames()).toEqual(expected);
    });

    it("focuses the search box when / is pressed", async () => {
      const user = userEvent.setup();
      render(<Channels />);
      await screen.findByText("Alpha");
      const box = screen.getByRole("searchbox", { name: "Search channels" });
      expect(box).not.toHaveFocus();

      await user.keyboard("/");

      expect(box).toHaveFocus();
    });
  });
});
