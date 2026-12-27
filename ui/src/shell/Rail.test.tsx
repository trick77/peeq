import { describe, it, expect, vi } from "vitest";
import { fireEvent, render, screen, within } from "@testing-library/react";
import { renderToStaticMarkup } from "react-dom/server";
import type { ComponentProps } from "react";
import { Rail } from "./Rail";
import { CookieStatus } from "./CookieStatus";

function renderRail(props: Partial<ComponentProps<typeof Rail>> = {}) {
  const onNavigate = vi.fn();
  const { container } = render(
    <Rail
      active="library"
      onNavigate={onNavigate}
      labelsShown
      onToggleLabels={() => {}}
      {...props}
    />,
  );
  const tiles = within(screen.getByRole("navigation")).getAllByRole("button");
  return { container, onNavigate, tiles };
}

// The pill is aria-hidden (the tile's name says the number), so it is read off
// the tile's own element.
function pill(name: string) {
  return screen.getByRole("button", { name }).querySelector(".rail-nav-count");
}

describe("Rail", () => {
  it("prints one word under every icon, Now playing first and Add last", () => {
    const { tiles } = renderRail();
    expect(tiles.map((t) => t.textContent)).toEqual([
      "Playing",
      "Library",
      "Channels",
      "Search",
      "Inbox",
      "Activity",
      "Settings",
      "Add",
    ]);
  });

  it("names every tile in full, for a screen reader and as its tooltip", () => {
    const { tiles } = renderRail();
    const names = [
      "Now playing",
      "Library",
      "Channels",
      "Search",
      "Inbox",
      "Activity",
      "Settings",
      "Add a video or channel",
    ];
    expect(tiles).toEqual(
      names.map((name) => screen.getByRole("button", { name })),
    );
    expect(tiles.map((t) => t.title)).toEqual(names);
  });

  it("opens Add and marks it like any destination", () => {
    const { onNavigate } = renderRail({ active: "add" });
    const add = screen.getByRole("button", { name: "Add a video or channel" });
    expect(add).toHaveAttribute("aria-current", "page");
    expect(add).toHaveClass("active");
    fireEvent.click(add);
    expect(onNavigate).toHaveBeenCalledWith("add");
  });

  it("ends in a toggle for the labels, outside the navigation", () => {
    const onToggleLabels = vi.fn();
    const { container, tiles } = renderRail({ onToggleLabels });
    const toggle = screen.getByRole("button", { name: "Rail labels" });
    expect(tiles).not.toContain(toggle);
    expect(container.querySelector(".rail-foot")?.lastElementChild).toBe(
      toggle,
    );
    expect(toggle).toHaveAttribute("aria-pressed", "true");
    expect(toggle).toHaveAttribute("title", "Hide labels");
    expect(toggle).toHaveTextContent("Labels");
    expect(toggle.querySelector(".lucide-panel-left-close")).not.toBeNull();
    fireEvent.click(toggle);
    expect(onToggleLabels).toHaveBeenCalledOnce();
  });

  it("without labels keeps every name, tooltip, pill and dot", () => {
    const { tiles } = renderRail({
      labelsShown: false,
      pendingCount: 4,
      ytdlp: {
        version: "2026.06.30",
        latest: "2026.07.15",
        update_available: true,
      },
    });
    for (const tile of tiles) {
      expect(tile.textContent).toMatch(/^\d*$/);
      expect(tile.title).toBe(tile.getAttribute("aria-label"));
      expect(tile.title).not.toBe("");
    }
    expect(pill("Inbox, 4")).toHaveTextContent("4");
    expect(
      screen
        .getByRole("button", { name: "Settings, yt-dlp update available" })
        .querySelector(".rail-nav-dot.update"),
    ).not.toBeNull();

    const toggle = screen.getByRole("button", { name: "Rail labels" });
    expect(toggle).toHaveAttribute("aria-pressed", "false");
    expect(toggle).toHaveAttribute("title", "Show labels");
    expect(toggle).toHaveTextContent("");
    expect(toggle.querySelector(".lucide-panel-left-open")).not.toBeNull();
  });

  it("shows a count as a pill and says it in the name", () => {
    renderRail({ pendingCount: 3 });
    expect(pill("Inbox, 3")).toHaveTextContent("3");
    expect(screen.getByRole("button", { name: "Inbox, 3" }).title).toBe(
      "Inbox, 3",
    );
  });

  it("caps the pill at 99+ while the name keeps the real number", () => {
    renderRail({ pendingCount: 128 });
    expect(pill("Inbox, 128")?.textContent).toBe("99+");
  });

  it("still prints 99 in full", () => {
    renderRail({ pendingCount: 99 });
    expect(pill("Inbox, 99")?.textContent).toBe("99");
  });

  it.each([undefined, 0])("shows no pill for a count of %s", (pendingCount) => {
    const { container } = renderRail({ pendingCount });
    expect(screen.getByRole("button", { name: "Inbox" })).toBeInTheDocument();
    expect(container.querySelector(".rail-nav-count")).toBeNull();
  });

  // Work that is queued but frozen — everything paused, YouTube blocked —
  // shows no number, because a count that never falls reads as progress.
  it("counts Activity while work is running", () => {
    renderRail({ activityCount: 2, activityLive: true });
    expect(pill("Activity, 2")).toHaveTextContent("2");
  });

  it("shows no Activity count while nothing is running", () => {
    renderRail({ activityCount: 2, activityLive: false });
    expect(pill("Activity")).toBeNull();
  });

  // An empty Now playing is not a page worth visiting: it can only say
  // "Nothing playing", so the item says it first.
  it("disables Now playing, and only Now playing, when nothing is playing", () => {
    const { tiles } = renderRail({ nowPlayingDisabled: true });
    expect(tiles.filter((t) => (t as HTMLButtonElement).disabled)).toEqual([
      screen.getByRole("button", { name: "Now playing" }),
    ]);
  });
});

describe("CookieStatus", () => {
  it("says nothing about a cookie that works", () => {
    expect(renderToStaticMarkup(<CookieStatus status="valid" />)).toBe("");
  });

  it("names the problem and leads to the fix", () => {
    const onOpen = vi.fn();
    render(<CookieStatus status="stale" onOpen={onOpen} />);
    const box = screen.getByRole("button", { name: "YouTube cookie expired" });
    expect(box.title).toBe("YouTube cookie expired");
    fireEvent.click(box);
    expect(onOpen).toHaveBeenCalled();
  });

  it.each([true, false])(
    "stands above the label toggle only while the cookie needs something (labels: %s)",
    (labelsShown) => {
      const rail = (cookieStatus: string) => (
        <Rail
          active="library"
          onNavigate={() => {}}
          labelsShown={labelsShown}
          onToggleLabels={() => {}}
          cookieStatus={cookieStatus}
        />
      );
      const { container, rerender } = render(rail("valid"));
      const foot = () =>
        Array.from(container.querySelectorAll(".rail-foot button"), (el) =>
          el.getAttribute("aria-label"),
        );
      expect(foot()).toEqual(["Rail labels"]);
      rerender(rail("absent"));
      expect(foot()).toEqual(["YouTube cookie missing", "Rail labels"]);
    },
  );
});

describe("Rail yt-dlp indicator", () => {
  it("marks Settings, and nothing else, when an update is waiting", () => {
    const { container } = renderRail({
      ytdlp: {
        version: "2026.07.01",
        latest: "2026.08.15",
        update_available: true,
      },
    });
    const settings = screen.getByRole("button", {
      name: "Settings, yt-dlp update available",
    });
    expect(settings.querySelector(".rail-nav-dot.update")).not.toBeNull();
    expect(settings.title).toBe("Settings, yt-dlp update available");
    expect(container.querySelectorAll(".rail-nav-dot")).toHaveLength(1);
    expect(screen.queryByText(/update available/)).toBeNull();
    expect(container.querySelectorAll(".rail-foot button")).toHaveLength(1);
  });

  it("stays silent when the installed version is current", () => {
    const { container } = renderRail({
      ytdlp: {
        version: "2026.08.15",
        latest: "2026.08.15",
        update_available: false,
      },
    });
    expect(
      screen.getByRole("button", { name: "Settings" }),
    ).toBeInTheDocument();
    expect(container.querySelector(".rail-nav-dot")).toBeNull();
  });
});
