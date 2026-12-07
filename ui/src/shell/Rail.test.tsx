import { describe, it, expect } from "vitest";
import { renderToStaticMarkup } from "react-dom/server";
import { Rail } from "./Rail";
import { CookieStatus } from "./CookieStatus";

function renderRail() {
  return renderToStaticMarkup(
    <Rail active="library" onNavigate={() => {}} pendingCount={0} />,
  );
}

// navItems parses the rendered rail into one entry per nav button. Assertions
// about a single item have to be made against that item's own element: the
// markup is one long string, so a regex tying a class to a label further along
// it happily matches across two different buttons.
function navItems(props: Parameters<typeof Rail>[0]) {
  const host = document.createElement("div");
  host.innerHTML = renderToStaticMarkup(<Rail {...props} />);
  return Array.from(host.querySelectorAll("button.rail-nav-item")).map((b) => ({
    label: (b.textContent ?? "").replace(/\d+$/, "").trim(),
    classes: Array.from(b.classList),
    pill: b.querySelector(".rail-nav-count"),
  }));
}

function navItem(props: Parameters<typeof Rail>[0], label: string) {
  const item = navItems(props).find((i) => i.label === label);
  if (!item) throw new Error(`no rail item labelled ${label}`);
  return item;
}

describe("Rail", () => {
  it("renders every nav item", () => {
    const html = renderRail();
    expect(html).toContain("Library");
    expect(html).toContain("Now playing");
    expect(html).toContain("Search");
    // Anchored to the element boundaries: a bare toContain("Add") would also
    // pass for "Add a video", so it could not pin the rename.
    expect(html).toContain(">Add<");
    expect(html).not.toContain("Add a video");
    expect(html).toContain("Inbox");
    expect(html).toContain("Up next");
    expect(html).toContain("History");
    expect(html).toContain("Settings");
    // The two pages Up next and History replaced are gone from the rail, not
    // merely relabelled somewhere further down it.
    expect(html).not.toContain(">Queue<");
    expect(html).not.toContain(">Activity<");
  });

  it("marks the active view", () => {
    const html = renderRail();
    expect(html).toMatch(/rail-nav-item active"[^>]*>[\s\S]*?Library/);
  });

  // Now playing leads, because playback outlives the page that started it: the
  // thing you are half-way through is a likelier destination than the shelf it
  // came off. Channels still sits directly under Library — the two are the same
  // question ("what do I already have") asked two ways.
  it("leads with Now playing, then Library and Channels", () => {
    const labels = navItems({
      active: "library",
      onNavigate: () => {},
    }).map((i) => i.label);
    expect(labels.slice(0, 3)).toEqual(["Now playing", "Library", "Channels"]);
  });

  // No rail item ever dims. Emptiness is said by the missing count pill and by
  // the page's own empty state; the item itself always reads at Channels'
  // strength, so a destination never changes weight under you.
  describe("count pill", () => {
    it("hides Up next's pill when there is no work, without dimming it", () => {
      const props = {
        active: "library" as const,
        onNavigate: () => {},
        pendingCount: 3,
        upNextCount: 0,
        upNextLive: false,
      };
      const upnext = navItem(props, "Up next");
      expect(upnext.classes).not.toContain("idle");
      expect(upnext.pill).toBeNull();
      // Inbox, which has work waiting, keeps its pill.
      expect(navItem(props, "Inbox").pill?.textContent).toBe("3");
    });

    it("gives a running Up next the same accent pill as Inbox", () => {
      const props = {
        active: "library" as const,
        onNavigate: () => {},
        pendingCount: 4,
        upNextCount: 2,
        upNextLive: true,
      };
      const upnext = navItem(props, "Up next");
      expect(upnext.classes).not.toContain("idle");
      expect(upnext.pill?.className).toBe("rail-nav-count hot");
      expect(upnext.pill?.textContent).toBe("2");
      expect(navItem(props, "Inbox").pill?.className).toBe(
        "rail-nav-count hot",
      );
    });

    // The pill is a "something is moving" light. Work that is queued but frozen
    // — everything paused, YouTube blocked — shows no number, because a count
    // that never falls reads as progress. The pause banner says why.
    it("hides the pill when work is waiting but nothing is running", () => {
      const upnext = navItem(
        {
          active: "library",
          onNavigate: () => {},
          pendingCount: 0,
          upNextCount: 3,
          upNextLive: false,
        },
        "Up next",
      );
      expect(upnext.pill).toBeNull();
      expect(upnext.classes).not.toContain("idle");
    });

    it("marks the view you are already on as active", () => {
      const upnext = navItem(
        {
          active: "upnext",
          onNavigate: () => {},
          pendingCount: 0,
          upNextCount: 0,
          upNextLive: false,
        },
        "Up next",
      );
      expect(upnext.classes).toContain("active");
      expect(upnext.classes).not.toContain("idle");
    });

    // History is a log, never a to-do: it has no count.
    it("leaves History pill-less", () => {
      const history = navItem(
        {
          active: "library",
          onNavigate: () => {},
          pendingCount: 0,
          upNextCount: 0,
          upNextLive: false,
        },
        "History",
      );
      expect(history.classes).not.toContain("idle");
      expect(history.pill).toBeNull();
    });

    it("never dims any item, whatever the counts", () => {
      const items = navItems({
        active: "library",
        onNavigate: () => {},
        pendingCount: 0,
        upNextCount: 0,
        upNextLive: false,
      });
      expect(items.some((i) => i.classes.includes("idle"))).toBe(false);
    });
  });

  // Unlike an empty Inbox, an empty Now playing is not a page worth visiting:
  // it can only say "Nothing playing", so the item says it first.
  it("disables Now playing, and only Now playing, when nothing is playing", () => {
    const host = document.createElement("div");
    host.innerHTML = renderToStaticMarkup(
      <Rail active="library" onNavigate={() => {}} nowPlayingDisabled />,
    );
    const disabled = Array.from(
      host.querySelectorAll<HTMLButtonElement>("button.rail-nav-item"),
    )
      .filter((b) => b.disabled)
      .map((b) => b.textContent);
    expect(disabled).toEqual(["Now playing"]);
  });

  it("leaves Now playing enabled by default", () => {
    const host = document.createElement("div");
    host.innerHTML = renderToStaticMarkup(
      <Rail active="library" onNavigate={() => {}} />,
    );
    expect(host.querySelector("button.rail-nav-item:disabled")).toBeNull();
  });

  describe("collapsed", () => {
    function collapsedRail(props: Partial<Parameters<typeof Rail>[0]> = {}) {
      const host = document.createElement("div");
      host.innerHTML = renderToStaticMarkup(
        <Rail
          active="library"
          onNavigate={() => {}}
          collapsed
          onToggleCollapsed={() => {}}
          {...props}
        />,
      );
      return host;
    }

    it("drops the wordmark and the labels, keeping an accessible name", () => {
      const host = collapsedRail();
      expect(host.querySelector(".rail-brand b")).toBeNull();
      const inbox = Array.from(
        host.querySelectorAll("button.rail-nav-item"),
      ).find((b) => b.getAttribute("aria-label") === "Inbox");
      expect(inbox).toBeDefined();
      // The label is gone from the text, not merely hidden by CSS — so the
      // aria-label above is the only thing naming the button.
      expect(inbox?.textContent).toBe("");
      expect(host.textContent).not.toContain("Peeq");
    });

    it("keeps the wordmark and the labels when expanded", () => {
      const host = document.createElement("div");
      host.innerHTML = renderToStaticMarkup(
        <Rail
          active="library"
          onNavigate={() => {}}
          onToggleCollapsed={() => {}}
        />,
      );
      expect(host.querySelector(".rail-brand b")?.textContent).toBe("Peeq");
      expect(host.textContent).toContain("Inbox");
    });

    it("says a count it cannot show as a number", () => {
      const host = collapsedRail({ pendingCount: 3 });
      const inbox = Array.from(
        host.querySelectorAll("button.rail-nav-item"),
      ).find((b) => (b.getAttribute("aria-label") ?? "").startsWith("Inbox"));
      // The pill has nowhere to go beside a centred icon, so the dot carries
      // "something is in there" and the aria-label carries how much.
      expect(inbox?.getAttribute("aria-label")).toBe("Inbox, 3");
      expect(inbox?.querySelector(".rail-nav-count")).toBeNull();
      expect(inbox?.querySelector(".rail-nav-dot")).not.toBeNull();
    });

    it("hides the status dock, which does not fit", () => {
      const host = collapsedRail({ cookieStatus: "valid" });
      expect(host.querySelector(".cookie-status")).toBeNull();
    });

    it("reports its state on the toggle", () => {
      expect(
        collapsedRail()
          .querySelector(".rail-collapse")
          ?.getAttribute("aria-expanded"),
      ).toBe("false");
      const host = document.createElement("div");
      host.innerHTML = renderToStaticMarkup(
        <Rail
          active="library"
          onNavigate={() => {}}
          onToggleCollapsed={() => {}}
        />,
      );
      const toggle = host.querySelector(".rail-collapse");
      expect(toggle?.getAttribute("aria-expanded")).toBe("true");
      expect(toggle?.getAttribute("aria-label")).toBe("Collapse sidebar");
    });

    // The toggle is a rail row like the destinations above it: same glyph
    // column, a word when there is room for one, the icon alone collapsed.
    it("reads as a rail row: a word expanded, the icon alone collapsed", () => {
      const host = document.createElement("div");
      host.innerHTML = renderToStaticMarkup(
        <Rail
          active="library"
          onNavigate={() => {}}
          onToggleCollapsed={() => {}}
        />,
      );
      const open = host.querySelector(".rail-collapse");
      expect(open?.textContent).toBe("Collapse");
      // It looks like a destination but is not one: .rail-nav-item is what
      // App and these tests read as "a destination" (and the active marker).
      expect(open?.classList.contains("rail-nav-item")).toBe(false);
      expect(open?.querySelector(".rail-nav-ic svg")).not.toBeNull();

      const shut = collapsedRail().querySelector(".rail-collapse");
      expect(shut?.classList.contains("rail-nav-item")).toBe(false);
      expect(shut?.textContent).toBe("");
      expect(shut?.getAttribute("aria-label")).toBe("Expand sidebar");
    });

    // The toggle used to own a 44px band at the top of the collapsed rail,
    // pushing Now playing — the first destination — down under a control.
    it("leads with Now playing, the toggle under the nav", () => {
      const host = collapsedRail({
        cookieStatus: "valid",
        ytdlp: { version: "1", latest: "2", update_available: true },
      });
      expect(host.querySelector(".rail-brand")).toBeNull();
      const first = host.querySelector(".rail")?.firstElementChild;
      expect(first?.classList.contains("rail-nav")).toBe(true);
      expect(
        host.querySelector("button.rail-nav-item")?.getAttribute("aria-label"),
      ).toBe("Now playing");
      expect(first?.nextElementSibling?.classList.contains("rail-toggle")).toBe(
        true,
      );
      // Both status rows have something to say, and still no foot: neither
      // fits 64px.
      expect(host.querySelector(".rail-foot")).toBeNull();
      expect(host.querySelector(".ytdlp-status")).toBeNull();
    });

    // The foot is bottom-pinned and its status rows arrive late and vanish
    // collapsed; a toggle among them moved with them. It sits between the nav
    // and the foot instead, never inside either.
    it("puts the toggle between the nav and the status dock", () => {
      const host = document.createElement("div");
      host.innerHTML = renderToStaticMarkup(
        <Rail
          active="library"
          onNavigate={() => {}}
          onToggleCollapsed={() => {}}
          cookieStatus="valid"
          ytdlp={{ version: "1", latest: "2", update_available: true }}
        />,
      );
      // Order of the rail's blocks, read by class membership so a modifier
      // class on any of them does not break it.
      const blocks = ["rail-brand", "rail-nav", "rail-toggle", "rail-foot"];
      const children = Array.from(host.querySelector(".rail")?.children ?? []);
      expect(children).toHaveLength(blocks.length);
      blocks.forEach((cls, i) =>
        expect(children[i]?.classList.contains(cls)).toBe(true),
      );
      expect(host.querySelectorAll(".rail-collapse")).toHaveLength(1);
      expect(host.querySelector(".rail-toggle .rail-collapse")).not.toBeNull();
      const rows = Array.from(host.querySelector(".rail-foot")?.children ?? []);
      expect(rows).toHaveLength(2);
      expect(rows[0]?.classList.contains("cookie-status")).toBe(true);
      expect(rows[1]?.classList.contains("ytdlp-status")).toBe(true);
    });

    // An empty foot is still padding plus the safe-area inset at the bottom.
    it("renders no foot while there is no status row to show", () => {
      const host = document.createElement("div");
      host.innerHTML = renderToStaticMarkup(
        <Rail
          active="library"
          onNavigate={() => {}}
          onToggleCollapsed={() => {}}
          ytdlp={{ version: "1", latest: "1", update_available: false }}
        />,
      );
      expect(host.querySelector(".rail-foot")).toBeNull();
      expect(host.querySelector(".rail-toggle .rail-collapse")).not.toBeNull();
    });

    it("leaves the active item's class untouched", () => {
      // Collapsed styling hangs off .rail.collapsed, never off a modifier on
      // the item — App and the tests both read this class as the active marker.
      const active = collapsedRail().querySelector(
        "button.rail-nav-item.active",
      );
      expect(Array.from(active?.classList ?? [])).toEqual([
        "rail-nav-item",
        "active",
      ]);
    });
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
      <Rail
        active="library"
        onNavigate={() => {}}
        pendingCount={0}
        ytdlp={ytdlp}
      />,
    );
  }

  it("names both versions when an update is waiting", () => {
    const html = railWith({
      version: "2026.07.01",
      latest: "2026.08.15",
      update_available: true,
    });
    expect(html).toContain("ytdlp-status warn");
    expect(html).toContain("update available");
    // Both halves matter: "an update exists" without saying from what is not
    // actionable, and the pair is what makes the size of the gap obvious.
    expect(html).toContain("01.07.2026");
    expect(html).toContain("15.08.2026");
  });

  it("stays silent when the installed version is current", () => {
    const html = railWith({
      version: "2026.08.15",
      latest: "2026.08.15",
      update_available: false,
    });
    expect(html).not.toContain("ytdlp-status");
  });

  // Before the fetch resolves the rail knows nothing, and must not flash an
  // indicator on every page load the way an optimistic default would.
  it("stays silent before the version has loaded", () => {
    expect(railWith(undefined)).not.toContain("ytdlp-status");
  });

  // update_available with no latest release is a contradiction the row cannot
  // render honestly — it would print "2026.07.01 → " with a dangling arrow.
  // Suppress the row rather than show half a comparison.
  it("stays silent when the latest release is unknown", () => {
    const html = railWith({ version: "2026.07.01", update_available: true });
    expect(html).not.toContain("ytdlp-status");
  });
});

// The dot on Settings marks where the update is installed. Unlike the foot row
// it survives a collapsed rail, so it is the one signal visible in both states.
describe("Rail yt-dlp update dot", () => {
  const waiting = { version: "1", latest: "2", update_available: true };

  function rail(
    collapsed: boolean,
    ytdlp?: Parameters<typeof Rail>[0]["ytdlp"],
  ) {
    const host = document.createElement("div");
    host.innerHTML = renderToStaticMarkup(
      <Rail
        active="library"
        onNavigate={() => {}}
        onToggleCollapsed={() => {}}
        collapsed={collapsed}
        ytdlp={ytdlp}
      />,
    );
    return host;
  }

  function settings(host: HTMLElement) {
    const btn = Array.from(host.querySelectorAll("button.rail-nav-item")).find(
      (b) =>
        (b.textContent ?? "").startsWith("Settings") ||
        (b.getAttribute("aria-label") ?? "").startsWith("Settings"),
    );
    if (!btn) throw new Error("no Settings item");
    return btn;
  }

  it.each([false, true])(
    "marks Settings while an update waits (collapsed=%s)",
    (collapsed) => {
      const host = rail(collapsed, waiting);
      expect(
        settings(host).querySelector(".rail-nav-dot.update"),
      ).not.toBeNull();
      // Only Settings: the update is installed there and nowhere else.
      expect(host.querySelectorAll(".rail-nav-dot.update")).toHaveLength(1);
    },
  );

  it.each([
    ["not loaded", undefined],
    ["up to date", { version: "1", latest: "1", update_available: false }],
    ["latest unknown", { version: "1", update_available: true }],
  ])("shows no dot when %s", (_, ytdlp) => {
    for (const collapsed of [false, true]) {
      expect(rail(collapsed, ytdlp).querySelector(".rail-nav-dot")).toBeNull();
    }
  });

  it("says the update in the collapsed item's name", () => {
    expect(settings(rail(true, waiting)).getAttribute("aria-label")).toBe(
      "Settings, yt-dlp update available",
    );
    expect(settings(rail(true)).getAttribute("aria-label")).toBe("Settings");
  });
});
