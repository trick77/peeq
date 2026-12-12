import { describe, it, expect } from "vitest";
import { renderToStaticMarkup } from "react-dom/server";
import { Rail } from "./Rail";
import { CookieStatus } from "./CookieStatus";

function host(props: Parameters<typeof Rail>[0]) {
  const el = document.createElement("div");
  el.innerHTML = renderToStaticMarkup(<Rail {...props} />);
  return el;
}

// One entry per nav button. Assertions about a single item have to be made
// against that item's own element, not the markup string.
function navItem(props: Parameters<typeof Rail>[0], label: string) {
  const item = Array.from(
    host(props).querySelectorAll("button.rail-nav-item"),
  ).find((b) => (b.textContent ?? "").replace(/\d+$/, "").trim() === label);
  if (!item) throw new Error(`no rail item labelled ${label}`);
  return item;
}

describe("Rail", () => {
  // The pill is a "something is moving" light. Work that is queued but frozen
  // — everything paused, YouTube blocked — shows no number, because a count
  // that never falls reads as progress.
  it("lights Up next's pill only while work is running", () => {
    const base = {
      active: "library" as const,
      onNavigate: () => {},
      pendingCount: 4,
      upNextCount: 2,
    };
    const live = navItem({ ...base, upNextLive: true }, "Up next");
    expect(live.querySelector(".rail-nav-count")?.textContent).toBe("2");

    const frozen = navItem({ ...base, upNextLive: false }, "Up next");
    expect(frozen.querySelector(".rail-nav-count")).toBeNull();
  });

  // An empty Now playing is not a page worth visiting: it can only say
  // "Nothing playing", so the item says it first.
  it("disables Now playing, and only Now playing, when nothing is playing", () => {
    const disabled = Array.from(
      host({
        active: "library",
        onNavigate: () => {},
        nowPlayingDisabled: true,
      }).querySelectorAll<HTMLButtonElement>("button.rail-nav-item"),
    )
      .filter((b) => b.disabled)
      .map((b) => b.textContent);
    expect(disabled).toEqual(["Now playing"]);
  });

  it("says a count it cannot show as a number when collapsed", () => {
    const inbox = Array.from(
      host({
        active: "library",
        onNavigate: () => {},
        collapsed: true,
        onToggleCollapsed: () => {},
        pendingCount: 3,
      }).querySelectorAll("button.rail-nav-item"),
    ).find((b) => (b.getAttribute("aria-label") ?? "").startsWith("Inbox"));
    expect(inbox?.getAttribute("aria-label")).toBe("Inbox, 3");
  });
});

describe("CookieStatus", () => {
  it('shows "active" for status valid', () => {
    const html = renderToStaticMarkup(<CookieStatus status="valid" />);
    expect(html).toContain("active");
    expect(html).not.toContain("warn");
  });

  it("shows a warning for status absent", () => {
    const html = renderToStaticMarkup(<CookieStatus status="absent" />);
    expect(html).toContain("cookie-status warn");
  });
});

describe("Rail yt-dlp indicator", () => {
  function railWith(ytdlp?: Parameters<typeof Rail>[0]["ytdlp"]) {
    return renderToStaticMarkup(
      <Rail active="library" onNavigate={() => {}} ytdlp={ytdlp} />,
    );
  }

  it("names both versions and marks Settings when an update is waiting", () => {
    const html = railWith({
      version: "2026.07.01",
      latest: "2026.08.15",
      update_available: true,
    });
    expect(html).toContain("update available");
    expect(html).toContain("01.07.2026");
    expect(html).toContain("15.08.2026");
    expect(html).toContain("rail-nav-dot update");
  });

  it("stays silent when the installed version is current", () => {
    const html = railWith({
      version: "2026.08.15",
      latest: "2026.08.15",
      update_available: false,
    });
    expect(html).not.toContain("ytdlp-status");
    expect(html).not.toContain("rail-nav-dot");
  });
});
