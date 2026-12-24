import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import {
  act,
  fireEvent,
  render,
  screen,
  waitFor,
  within,
} from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { StrictMode, useState, type ComponentProps } from "react";
import { Inbox } from "./Inbox";
import { stubWidth } from "../test/matchMedia";
import type { PendingItem, Video } from "../api/types";

function baseItem(overrides: Partial<PendingItem> = {}): PendingItem {
  return {
    video_id: "v1",
    channel_id: "c1",
    channel_name: "Channel One",
    title: "First pending video",
    duration_seconds: 125,
    url: "https://youtube.com/watch?v=v1",
    published_at: "2026-07-20",
    discovered_at: "2026-07-21 09:00:00",
    summary_status: "done",
    auto_summary: true,
    summary_gave_up: false,
    has_subtitles: true,
    ...overrides,
  };
}

const itemA = baseItem();
const itemB = baseItem({
  video_id: "v2",
  channel_id: "c2",
  channel_name: "Channel Two",
  title: "Second pending video",
});
const itemC = baseItem({ video_id: "v3", title: "Third pending video" });

function detail(overrides: Partial<Video> = {}): Video {
  return {
    id: "v1",
    title: "First pending video",
    summary: "Read summary of v1.",
    summary_status: "done",
    has_subtitles: true,
    key_points: [],
    ...overrides,
  } as Video;
}

vi.mock("../api/pending", () => ({
  listPending: vi.fn(),
  downloadPending: vi.fn(),
  ignorePending: vi.fn(),
  retryCaptions: vi.fn(),
}));
vi.mock("../api/videos", async (actual) => ({
  ...(await actual<typeof import("../api/videos")>()),
  getVideo: vi.fn(),
}));

import {
  downloadPending,
  ignorePending,
  listPending,
  retryCaptions,
} from "../api/pending";
import { getVideo } from "../api/videos";

beforeEach(() => {
  stubWidth(1440);
  vi.mocked(listPending).mockReset().mockResolvedValue([itemA, itemB, itemC]);
  vi.mocked(downloadPending).mockReset().mockResolvedValue(undefined);
  vi.mocked(ignorePending).mockReset().mockResolvedValue(undefined);
  vi.mocked(retryCaptions).mockReset().mockResolvedValue(undefined);
  vi.mocked(getVideo)
    .mockReset()
    .mockImplementation(async (id) =>
      detail({ id, summary: `Read summary of ${id}.` }),
    );
});
afterEach(() => vi.unstubAllGlobals());

const list = () => screen.findByRole("region", { name: "New uploads" });
const panel = () => screen.findByRole("region", { name: /^Summary of/ });
const row = async (title: string) =>
  (await screen.findByText(title)).closest("li") as HTMLElement;
const button = async (title: string, name: RegExp) =>
  within(await row(title)).getByRole("button", { name });
// Opens a card's summary, or closes it again.
const toggle = async (title: string) =>
  fireEvent.click(await button(title, new RegExp(title)));
const opened = () =>
  document.querySelector(".ibrow.on .ibtitle")?.textContent ?? null;
const titles = () =>
  Array.from(document.querySelectorAll(".ibtitle"), (e) => e.textContent);

describe("Inbox", () => {
  it("lists the uploads with posters proxied through the backend", async () => {
    render(<Inbox />);
    await list();
    expect(titles()).toEqual([
      "First pending video",
      "Second pending video",
      "Third pending video",
    ]);
    // Never the raw i.ytimg.com URL: the browser does not talk to YouTube.
    expect(
      Array.from(document.querySelectorAll("img"), (i) =>
        i.getAttribute("src"),
      ),
    ).toEqual([
      "/api/pending/v1/thumbnail",
      "/api/pending/v2/thumbnail",
      "/api/pending/v3/thumbnail",
    ]);
  });

  it("says so when the inbox is empty", async () => {
    vi.mocked(listPending).mockResolvedValue([]);
    render(<Inbox />);
    expect(await screen.findByText("Inbox is empty")).toBeInTheDocument();
  });

  it("reports a failed load instead of an empty inbox", async () => {
    vi.mocked(listPending).mockRejectedValue(new Error("pending is down"));
    const onCountChange = vi.fn();
    render(<Inbox onCountChange={onCountChange} />);
    expect(await screen.findByText("pending is down")).toBeInTheDocument();
    expect(screen.queryByText("Inbox is empty")).toBeNull();
    expect(onCountChange).toHaveBeenCalledWith(undefined);
  });

  it("reports each count change once, even under StrictMode", async () => {
    const user = userEvent.setup();
    const onCountChange = vi.fn();
    render(
      <StrictMode>
        <Inbox onCountChange={onCountChange} />
      </StrictMode>,
    );
    await list();
    await waitFor(() => expect(listPending).toHaveBeenCalledTimes(2));
    await waitFor(() => expect(onCountChange).toHaveBeenCalledWith(3));
    expect(onCountChange).toHaveBeenCalledTimes(1);
    onCountChange.mockClear();
    await user.click(await button("First pending video", /^Ignore/));
    await waitFor(() => expect(onCountChange).toHaveBeenCalledWith(2));
    expect(onCountChange).toHaveBeenCalledTimes(1);
  });
});

describe("Inbox cards", () => {
  it("opens what peeq read of a video, and closes it again", async () => {
    vi.mocked(getVideo).mockResolvedValue(
      detail({
        summary: "One paragraph.\n\nAnother one.",
        key_points: [{ ts: 75, text: "The hull is angled." }],
        in_depth: "The long text.",
      }),
    );
    vi.mocked(listPending).mockResolvedValue([
      baseItem({
        category: "sports",
        subcategories: [
          {
            id: "sports/cycling",
            label: "Cycling",
            category: "sports",
            category_label: "Sports & Fitness",
          },
        ],
      }),
    ]);
    const onOpenChannel = vi.fn();
    const user = userEvent.setup();
    render(<Inbox onOpenChannel={onOpenChannel} />);
    await list();
    // Nothing is read until it is asked for.
    expect(getVideo).not.toHaveBeenCalled();
    await toggle("First pending video");
    const p = within(await panel());
    expect(await p.findByText("Another one.")).toBeInTheDocument();
    expect(p.getByText("The hull is angled.")).toBeInTheDocument();
    expect(p.getByText("1:15")).toBeInTheDocument();
    expect(p.getByText("Sports")).toBeInTheDocument();
    expect(p.getByText("Cycling")).toBeInTheDocument();
    expect(p.getByRole("link", { name: "Watch on YouTube" })).toHaveAttribute(
      "href",
      "https://youtube.com/watch?v=v1",
    );

    expect(p.queryByText("The long text.")).toBeNull();
    await user.click(p.getByRole("button", { name: "Read in depth" }));
    expect(p.getByText("The long text.")).toBeInTheDocument();

    expect(document.querySelector(".transcriptbare")).toBeNull();
    await user.click(p.getByRole("button", { name: "Transcript" }));
    expect(document.querySelector(".transcriptbare")).not.toBeNull();

    await user.click(await button("First pending video", /^Channel One$/));
    expect(onOpenChannel).toHaveBeenCalledWith("c1");
    expect(opened()).toBe("First pending video");
    await toggle("First pending video");
    expect(opened()).toBeNull();
    expect(screen.queryByRole("region", { name: /^Summary of/ })).toBeNull();
  });

  it("opens one at a time, by click and by J and K", async () => {
    render(<Inbox />);
    await list();
    // Nothing is open, so there is nothing for D to take.
    fireEvent.keyDown(document.body, { key: "d" });
    expect(downloadPending).not.toHaveBeenCalled();
    fireEvent.keyDown(document.body, { key: "k" });
    expect(opened()).toBeNull();
    fireEvent.keyDown(document.body, { key: "j" });
    expect(opened()).toBe("First pending video");
    expect(await screen.findByText("Read summary of v1.")).toBeInTheDocument();
    await toggle("Second pending video");
    expect(opened()).toBe("Second pending video");
    expect(await screen.findByText("Read summary of v2.")).toBeInTheDocument();
    expect(screen.queryByText("Read summary of v1.")).toBeNull();
    fireEvent.keyDown(document.body, { key: "j" });
    expect(opened()).toBe("Third pending video");
    fireEvent.keyDown(document.body, { key: "j" });
    expect(opened()).toBe("Third pending video");
    fireEvent.keyDown(document.body, { key: "k" });
    expect(opened()).toBe("Second pending video");
  });

  // D and I act on what is on screen, so nothing but the reader may change it.
  it("keeps the video being read when a newer one sorts in above", async () => {
    const { rerender } = render(<Inbox liveTick={0} />);
    await toggle("First pending video");
    expect(opened()).toBe("First pending video");
    vi.mocked(listPending).mockResolvedValue([
      baseItem({ video_id: "v9", title: "Newer", published_at: "2026-07-25" }),
      itemA,
    ]);
    rerender(<Inbox liveTick={1} />);
    await screen.findByText("Newer");
    expect(titles()[0]).toBe("Newer");
    expect(opened()).toBe("First pending video");
  });

  it("decides on the card, with or without its summary open", async () => {
    const user = userEvent.setup();
    render(<Inbox />);
    await user.click(await button("Second pending video", /^Ignore/));
    expect(ignorePending).toHaveBeenCalledWith("v2");
    await waitFor(() => expect(titles()).toHaveLength(2));
    expect(opened()).toBeNull();

    // Deciding another video leaves the open one alone.
    await toggle("First pending video");
    await user.click(await button("Third pending video", /^Download/));
    expect(downloadPending).toHaveBeenCalledWith("v3");
    await waitFor(() => expect(titles()).toHaveLength(1));
    expect(opened()).toBe("First pending video");
  });

  it("opens the next video after deciding the open one", async () => {
    const user = userEvent.setup();
    const onQueued = vi.fn();
    render(<Inbox onQueued={onQueued} />);
    await toggle("First pending video");
    await user.click(await button("First pending video", /^Download/));
    expect(downloadPending).toHaveBeenCalledWith("v1");
    await waitFor(() => expect(opened()).toBe("Second pending video"));
    expect(titles()).not.toContain("First pending video");
    expect(onQueued).toHaveBeenCalled();

    fireEvent.keyDown(document.body, { key: "j" });
    fireEvent.keyDown(document.body, { key: "i" });
    expect(ignorePending).toHaveBeenCalledWith("v3");
    // The last one has nothing after it, so the one before it is next.
    await waitFor(() => expect(opened()).toBe("Second pending video"));
  });

  // The open card scrolls away with the page, and the keys would go on deciding
  // it.
  it("decides by key only what is on screen and in hand", async () => {
    render(<Inbox />);
    await toggle("First pending video");
    const other = await button("Second pending video", /^Ignore/);
    fireEvent.keyDown(other, { key: "i" });
    expect(ignorePending).not.toHaveBeenCalled();

    const card = await row("First pending video");
    const box = (top: number, bottom: number) =>
      ({ top, bottom }) as unknown as DOMRect;
    const scroll = vi.fn();
    card.scrollIntoView = scroll;
    const end = card.nextElementSibling as HTMLElement;
    vi.spyOn(card, "getBoundingClientRect").mockReturnValue(box(-900, -500));
    const panelBox = vi
      .spyOn(end, "getBoundingClientRect")
      .mockReturnValue(box(-480, -200));
    fireEvent.keyDown(document.body, { key: "i" });
    expect(ignorePending).not.toHaveBeenCalled();
    expect(scroll).toHaveBeenCalled();

    panelBox.mockReturnValue(box(-480, 200));
    fireEvent.keyDown(document.body, { key: "i" });
    expect(ignorePending).toHaveBeenCalledWith("v1");
  });

  // Captions landing on an open card must not move the page under a click.
  it("does not scroll back to an open card whose text arrives later", async () => {
    const scroll = vi.fn();
    const proto = Element.prototype as { scrollIntoView?: unknown };
    const before = proto.scrollIntoView;
    proto.scrollIntoView = scroll;
    try {
      vi.mocked(listPending).mockResolvedValue([
        baseItem({ summary_status: "" }),
      ]);
      const { rerender } = render(<Inbox liveTick={0} />);
      await toggle("First pending video");
      await panel();
      expect(scroll).toHaveBeenCalled();
      scroll.mockClear();
      vi.mocked(listPending).mockResolvedValue([itemA]);
      rerender(<Inbox liveTick={1} />);
      await screen.findByText("Read summary of v1.");
      expect(scroll).not.toHaveBeenCalled();
    } finally {
      proto.scrollIntoView = before;
    }
  });

  // Without a summary the captions are the whole content; beside one they wait.
  it("opens the transcript only while it is all there is", async () => {
    vi.mocked(listPending).mockResolvedValue([
      baseItem({ summary_status: "no_transcript", has_subtitles: false }),
    ]);
    vi.mocked(getVideo).mockResolvedValue(
      detail({
        summary: "",
        summary_status: "no_transcript",
        has_subtitles: false,
      }),
    );
    const { rerender } = render(<Inbox liveTick={0} />);
    await toggle("First pending video");
    await screen.findByRole("button", { name: "Try again" });

    vi.mocked(listPending).mockResolvedValue([
      baseItem({ summary_status: "no_transcript", has_subtitles: true }),
    ]);
    vi.mocked(getVideo).mockResolvedValue(
      detail({ summary: "", summary_status: "no_transcript" }),
    );
    rerender(<Inbox liveTick={1} />);
    expect(
      await screen.findByRole("button", { name: "Hide transcript" }),
    ).toBeInTheDocument();

    vi.mocked(listPending).mockResolvedValue([itemA]);
    vi.mocked(getVideo).mockResolvedValue(detail());
    rerender(<Inbox liveTick={2} />);
    await screen.findByText("Read summary of v1.");
    expect(
      screen.getByRole("button", { name: "Transcript" }),
    ).toBeInTheDocument();
  });

  // A second press must not take the next video along unseen.
  it("takes one decision at a time", async () => {
    let done!: () => void;
    vi.mocked(downloadPending).mockImplementation(
      () => new Promise((r) => (done = () => r(undefined))),
    );
    render(<Inbox />);
    await toggle("First pending video");
    const download = await button("Second pending video", /^Download/);
    fireEvent.keyDown(document.body, { key: "d" });
    fireEvent.keyDown(document.body, { key: "d" });
    fireEvent.keyDown(document.body, { key: "d", repeat: true });
    expect(downloadPending).toHaveBeenCalledTimes(1);
    done();
    await waitFor(() => expect(download).toBeEnabled());
    // The second click of a double-click.
    fireEvent.click(download, { detail: 2 });
    expect(downloadPending).toHaveBeenCalledTimes(1);
  });

  it("leaves the keys to a field someone types in", async () => {
    const user = userEvent.setup();
    render(<Inbox onSearchChange={() => {}} />);
    await list();
    fireEvent.keyDown(document.body, { key: "/" });
    const field = screen.getByRole("searchbox");
    expect(field).toHaveFocus();
    await user.type(field, "did");
    expect(downloadPending).not.toHaveBeenCalled();
    expect(ignorePending).not.toHaveBeenCalled();
  });

  it("keeps a video whose download failed, and says why", async () => {
    const user = userEvent.setup();
    vi.mocked(downloadPending).mockRejectedValue(new Error("disk is full"));
    render(<Inbox />);
    await toggle("First pending video");
    await user.click(await button("First pending video", /^Download/));
    expect(await screen.findByText("disk is full")).toBeInTheDocument();
    expect(opened()).toBe("First pending video");
  });

  it("shows a summary that finishes while its video is open", async () => {
    const reading = baseItem({ summary_status: "running" });
    vi.mocked(listPending).mockResolvedValue([reading]);
    vi.mocked(getVideo).mockResolvedValue(
      detail({ summary: "", summary_status: "running" }),
    );
    const { rerender } = render(<Inbox liveTick={0} />);
    await toggle("First pending video");
    expect(
      await screen.findByText("Summarizing this video."),
    ).toBeInTheDocument();
    vi.mocked(listPending).mockResolvedValue([baseItem()]);
    vi.mocked(getVideo).mockResolvedValue(detail({ summary: "Now written." }));
    rerender(<Inbox liveTick={1} />);
    expect(await screen.findByText("Now written.")).toBeInTheDocument();
  });

  it("refetches a done event that arrives while the reading request is in flight", async () => {
    vi.mocked(listPending).mockResolvedValue([
      baseItem({ summary_status: "running" }),
    ]);
    const videos = queueVideos();
    const { rerender } = render(<Inbox summaryEvent={null} />);
    await toggle("First pending video");
    expect(videos.calls("v1")).toBe(1);

    rerender(<Inbox summaryEvent={{ videoId: "v1", status: "done" }} />);
    expect(videos.calls("v1")).toBe(1);
    await videos.answer(
      "v1",
      detail({ summary: "", summary_status: "running" }),
    );
    expect(videos.calls("v1")).toBe(2);

    await videos.answer("v1", detail({ summary: "Now written." }));
    expect(await screen.findByText("Now written.")).toBeInTheDocument();
  });

  it("animates when the open video's own text is replaced", async () => {
    vi.mocked(listPending).mockResolvedValue([
      baseItem({ summary_status: "running" }),
    ]);
    vi.mocked(getVideo).mockResolvedValue(
      detail({ summary: "", summary_status: "running" }),
    );
    const layout = stubLayout((text) => {
      if (text.includes("Now written.")) return 500;
      if (text.includes("Summarizing this video.")) return 300;
      return 250;
    });
    try {
      const { rerender } = render(<Inbox liveTick={0} />);
      await toggle("First pending video");
      expect(
        await screen.findByText("Summarizing this video."),
      ).toBeInTheDocument();
      expect(layout.animate).toHaveBeenCalled();
      layout.finish();

      vi.mocked(listPending).mockResolvedValue([baseItem()]);
      vi.mocked(getVideo).mockResolvedValue(
        detail({ summary: "Now written." }),
      );
      rerender(<Inbox liveTick={1} />);
      expect(await screen.findByText("Now written.")).toBeInTheDocument();
      expect(layout.animate).toHaveBeenCalled();
      const options = layout.animate.mock
        .calls[0]?.[1] as KeyframeAnimationOptions;
      expect(options.duration).toBe(160);
      expect(options.easing).toBe("ease-out");
      expect(layout.animate.mock.calls[0]?.[0]).toEqual([
        { height: "300px" },
        { height: "500px" },
      ]);
    } finally {
      layout.restore();
    }
  });

  // The in-depth text is stored after the summary, with no change of status.
  it("picks up the in-depth text on the second done event", async () => {
    const { rerender } = render(<Inbox />);
    await toggle("First pending video");
    await screen.findByText("Read summary of v1.");
    expect(screen.queryByRole("button", { name: "Read in depth" })).toBeNull();
    vi.mocked(getVideo).mockResolvedValue(detail({ in_depth: "Long." }));
    rerender(<Inbox summaryEvent={{ videoId: "v1", status: "done" }} />);
    expect(
      await screen.findByRole("button", { name: "Read in depth" }),
    ).toBeInTheDocument();
  });

  // The server refuses the retry for a channel that is not summarized.
  it("offers no caption retry on an opted-out channel", async () => {
    vi.mocked(listPending).mockResolvedValue([
      baseItem({
        summary_status: "no_transcript",
        has_subtitles: false,
        auto_summary: false,
      }),
    ]);
    render(<Inbox />);
    await toggle("First pending video");
    expect(
      within(await panel()).getByText(/does not summarize this channel/),
    ).toBeInTheDocument();
    expect(screen.queryByRole("button", { name: "Try again" })).toBeNull();
  });

  // Until the caption fetcher reaches a video it has no row, and asking for it
  // is a 404.
  it.each([
    [true, /Waiting for YouTube/],
    [false, /does not summarize this channel/],
  ])(
    "asks for no page of an unread video (auto_summary %s)",
    async (auto_summary, want) => {
      vi.mocked(listPending).mockResolvedValue([
        baseItem({ summary_status: "", auto_summary }),
      ]);
      render(<Inbox />);
      await toggle("First pending video");
      expect(within(await panel()).getByText(want)).toBeInTheDocument();
      expect(getVideo).not.toHaveBeenCalled();
    },
  );

  it("retries captions the fetcher gave up on", async () => {
    vi.mocked(listPending).mockResolvedValue([
      baseItem({ summary_status: "no_transcript", has_subtitles: false }),
    ]);
    vi.mocked(getVideo).mockResolvedValue(
      detail({
        summary: "",
        summary_status: "no_transcript",
        has_subtitles: false,
        caption_error: "HTTP Error 429",
      }),
    );
    const user = userEvent.setup();
    render(<Inbox />);
    await toggle("First pending video");
    expect(await screen.findByText("HTTP Error 429")).toBeInTheDocument();
    await user.click(screen.getByRole("button", { name: "Try again" }));
    expect(retryCaptions).toHaveBeenCalledWith("v1");
    // The list still says "No captions" until it is asked again.
    await waitFor(() => expect(listPending).toHaveBeenCalledTimes(2));
  });

  it("points a summary that gave up at its retry", async () => {
    vi.mocked(listPending).mockResolvedValue([
      baseItem({ summary_status: "error", summary_gave_up: true }),
    ]);
    vi.mocked(getVideo).mockResolvedValue(
      detail({ summary: "", summary_status: "error" }),
    );
    render(<Inbox />);
    await toggle("First pending video");
    expect(
      await screen.findByText(/retry it under Activity/),
    ).toBeInTheDocument();
    expect(screen.getByText("Summary failed")).toBeInTheDocument();
  });

  it("omits the date rather than showing when it was discovered", async () => {
    vi.mocked(listPending).mockResolvedValue([
      baseItem({ published_at: undefined }),
    ]);
    render(<Inbox />);
    expect((await row("First pending video")).textContent).not.toContain("ago");
  });
});

function deferred<T>() {
  let resolve!: (value: T) => void;
  let reject!: (error: Error) => void;
  const promise = new Promise<T>((res, rej) => {
    resolve = res;
    reject = rej;
  });
  return { promise, resolve, reject };
}

// jsdom lays nothing out. This gives the panel and its clip the height of the
// text they hold, never below the panel's own min-height, and puts every card
// in a row of its own, 100 px apart. Animations end when the test says so.
function stubLayout(heightOf: (text: string) => number) {
  const rect = vi
    .spyOn(HTMLElement.prototype, "getBoundingClientRect")
    .mockImplementation(function (this: HTMLElement) {
      const sized =
        this.classList.contains("ibpanel") || this.classList.contains("clip");
      const height = sized
        ? Math.max(
            heightOf(this.textContent ?? ""),
            parseFloat(this.style.minHeight) || 0,
          )
        : 0;
      return new DOMRect(0, 0, 0, height);
    });
  const top = vi
    .spyOn(HTMLElement.prototype, "offsetTop", "get")
    .mockImplementation(function (this: HTMLElement) {
      const rows = Array.from(document.querySelectorAll(".ibrow"));
      const card = this.classList.contains("ibpanel")
        ? this.previousElementSibling
        : this;
      return 100 * rows.indexOf(card as Element);
    });
  type FakeAnim = {
    cancel: () => void;
    onfinish: (() => void) | null;
    oncancel: (() => void) | null;
  };
  let anims: FakeAnim[] = [];
  const animate = vi.fn(
    (
      _keyframes: Keyframe[] | PropertyIndexedKeyframes,
      _options?: number | KeyframeAnimationOptions,
    ) => {
      const a: FakeAnim = { cancel() {}, onfinish: null, oncancel: null };
      anims.push(a);
      return a;
    },
  );
  const hadAnimate = "animate" in HTMLElement.prototype;
  const prevAnimate = HTMLElement.prototype.animate;
  HTMLElement.prototype.animate =
    animate as unknown as typeof HTMLElement.prototype.animate;
  return {
    animate,
    finish() {
      act(() => {
        for (const a of anims) a.onfinish?.();
      });
      anims = [];
      animate.mockClear();
    },
    restore() {
      rect.mockRestore();
      top.mockRestore();
      if (hadAnimate) HTMLElement.prototype.animate = prevAnimate;
      else Reflect.deleteProperty(HTMLElement.prototype, "animate");
    },
  };
}

// Holds every getVideo answer back until the test releases it.
function queueVideos() {
  type Pending = ReturnType<typeof deferred<Video>>;
  const pending = new Map<string, Pending[]>();
  vi.mocked(getVideo)
    .mockReset()
    .mockImplementation((id) => {
      const d = deferred<Video>();
      const q = pending.get(id) ?? [];
      q.push(d);
      pending.set(id, q);
      return d.promise;
    });
  async function settle(id: string, run: (d: Pending) => void): Promise<void> {
    const q = pending.get(id);
    if (!q?.length) throw new Error(`no pending getVideo for ${id}`);
    await act(async () => {
      run(q.shift()!);
      await Promise.resolve();
    });
  }
  return {
    calls: (id: string) =>
      vi.mocked(getVideo).mock.calls.filter(([x]) => x === id).length,
    answer: (id: string, video: Video) => settle(id, (d) => d.resolve(video)),
    reject: (id: string, error: Error) => settle(id, (d) => d.reject(error)),
  };
}

describe("Inbox summary panel", () => {
  it("keeps one panel and dims the old text while the next card loads", async () => {
    const videos = queueVideos();
    render(<Inbox />);
    await list();
    await toggle("First pending video");
    const li = document.querySelector("li.ibpanel") as HTMLElement;
    expect(li).not.toBeNull();
    await videos.answer("v1", detail());
    expect(await screen.findByText("Read summary of v1.")).toBeInTheDocument();
    // The J neighbour was prefetched as soon as the first card was picked.
    expect(videos.calls("v2")).toBe(1);

    await toggle("Second pending video");
    expect(opened()).toBe("Second pending video");
    expect(document.querySelector("li.ibpanel")).toBe(li);
    const p = await panel();
    expect(p).toHaveTextContent("Read summary of v1.");
    expect(screen.queryByText(/Loading/)).toBeNull();
    expect(li).toHaveClass("is-stale");
    expect(li).toHaveAttribute("aria-busy", "true");
    expect(p).toHaveAttribute("inert");

    await videos.answer(
      "v2",
      detail({ id: "v2", summary: "Read summary of v2." }),
    );
    await waitFor(() => expect(p).toHaveTextContent("Read summary of v2."));
    expect(p).not.toHaveTextContent("Read summary of v1.");
    expect(li).not.toHaveClass("is-stale");
    expect(li).not.toHaveAttribute("aria-busy");
    expect(p).not.toHaveAttribute("inert");
  });

  it("dims on the next card when the open one is decided by key", async () => {
    const videos = queueVideos();
    render(<Inbox />);
    await list();
    await toggle("First pending video");
    const li = document.querySelector("li.ibpanel") as HTMLElement;
    await videos.answer("v1", detail());
    expect(await screen.findByText("Read summary of v1.")).toBeInTheDocument();

    fireEvent.keyDown(document.body, { key: "d" });
    await waitFor(() => expect(opened()).toBe("Second pending video"));
    expect(document.querySelector("li.ibpanel")).toBe(li);
    const p = await panel();
    expect(p).toHaveTextContent("Read summary of v1.");
    expect(p).toHaveAttribute("inert");
    expect(li).toHaveClass("is-stale");
    expect(screen.queryByText(/Loading/)).toBeNull();

    await videos.answer(
      "v2",
      detail({ id: "v2", summary: "Read summary of v2." }),
    );
    await waitFor(() => expect(p).toHaveTextContent("Read summary of v2."));
    expect(li).not.toHaveClass("is-stale");
    expect(p).not.toHaveAttribute("inert");
  });

  it("shows a reopened video at once without dimming", async () => {
    const videos = queueVideos();
    render(<Inbox />);
    await list();
    await toggle("First pending video");
    await videos.answer("v1", detail());
    expect(await screen.findByText("Read summary of v1.")).toBeInTheDocument();
    await toggle("First pending video");
    expect(screen.queryByRole("region", { name: /^Summary of/ })).toBeNull();

    await toggle("First pending video");
    const li = document.querySelector("li.ibpanel") as HTMLElement;
    const p = await panel();
    expect(p).toHaveTextContent("Read summary of v1.");
    expect(li).not.toHaveClass("is-stale");
    expect(li).not.toHaveAttribute("aria-busy");
    expect(p).not.toHaveAttribute("inert");
    // A fresh request is out behind the cached text.
    expect(videos.calls("v1")).toBe(2);

    await videos.answer("v1", detail({ summary: "Changed while away." }));
    expect(await screen.findByText("Changed while away.")).toBeInTheDocument();
    expect(li).not.toHaveClass("is-stale");
  });

  it("shows J and K neighbours from the prefetch without dimming", async () => {
    const videos = queueVideos();
    render(<Inbox />);
    await list();
    await toggle("First pending video");
    await videos.answer("v1", detail());
    expect(await screen.findByText("Read summary of v1.")).toBeInTheDocument();
    expect(videos.calls("v2")).toBe(1);
    await videos.answer(
      "v2",
      detail({ id: "v2", summary: "Read summary of v2." }),
    );

    fireEvent.keyDown(document.body, { key: "j" });
    const li = document.querySelector("li.ibpanel") as HTMLElement;
    const p = await panel();
    expect(p).toHaveTextContent("Read summary of v2.");
    expect(li).not.toHaveClass("is-stale");
    expect(li).not.toHaveAttribute("aria-busy");
    expect(p).not.toHaveAttribute("inert");
    // Selecting it silently revalidates behind the cached text.
    expect(videos.calls("v2")).toBe(2);

    fireEvent.keyDown(document.body, { key: "k" });
    const back = await panel();
    expect(back).toHaveTextContent("Read summary of v1.");
    expect(document.querySelector("li.ibpanel")).toBe(li);
    expect(li).not.toHaveClass("is-stale");
    expect(back).not.toHaveAttribute("inert");
  });

  it("never shows a response for any card but the chosen one", async () => {
    const videos = queueVideos();
    render(<Inbox />);
    await list();
    await toggle("First pending video");
    await toggle("Second pending video");
    await toggle("Third pending video");
    const p = await panel();

    await videos.answer(
      "v3",
      detail({ id: "v3", summary: "Read summary of v3." }),
    );
    await waitFor(() => expect(p).toHaveTextContent("Read summary of v3."));
    await videos.answer(
      "v2",
      detail({ id: "v2", summary: "Read summary of v2." }),
    );
    expect(p).toHaveTextContent("Read summary of v3.");
    expect(screen.queryByText("Read summary of v2.")).toBeNull();
    await videos.answer(
      "v1",
      detail({ id: "v1", summary: "Read summary of v1." }),
    );
    expect(p).toHaveTextContent("Read summary of v3.");
    expect(screen.queryByText("Read summary of v1.")).toBeNull();
    expect(screen.queryByText("Read summary of v2.")).toBeNull();
  });

  it("shows the list note at once and requests nothing", async () => {
    vi.mocked(listPending).mockResolvedValue([
      baseItem({ summary_status: "", auto_summary: true }),
    ]);
    const videos = queueVideos();
    render(<Inbox />);
    await toggle("First pending video");
    const p = await panel();
    expect(within(p).getByText(/Waiting for YouTube/)).toBeInTheDocument();
    expect(getVideo).not.toHaveBeenCalled();
    expect(videos.calls("v1")).toBe(0);
    expect(document.querySelector("li.ibpanel")).not.toHaveClass("is-stale");
  });

  it("shows the error line, and asks again when the card is reselected", async () => {
    const videos = queueVideos();
    render(<Inbox />);
    await list();
    await toggle("First pending video");
    await videos.reject("v1", new Error("video is gone"));
    const p = await panel();
    expect(within(p).getByText("video is gone")).toHaveClass("errline");
    expect(
      within(p).getByRole("link", { name: "Watch on YouTube" }),
    ).toBeInTheDocument();
    expect(document.querySelector("li.ibpanel")).not.toHaveClass("is-stale");

    await toggle("First pending video");
    await toggle("First pending video");
    expect(videos.calls("v1")).toBe(2);
    expect(screen.queryByText("video is gone")).toBeNull();
    expect(await panel()).not.toHaveTextContent("video is gone");

    await videos.answer("v1", detail({ summary: "Back again." }));
    expect(await screen.findByText("Back again.")).toBeInTheDocument();
  });
});

describe("Inbox summary panel height", () => {
  const items = [1, 2, 3, 4, 5].map((n) =>
    baseItem({ video_id: `v${n}`, title: `Video ${n}` }),
  );
  const heights: Record<string, number> = {
    "Text 1.": 200,
    "Text 2.": 300,
    "Text 4.": 250,
    "Text 5.": 600,
  };
  const text = (n: number) => detail({ id: `v${n}`, summary: `Text ${n}.` });
  const li = () => document.querySelector("li.ibpanel") as HTMLElement;
  let layout: ReturnType<typeof stubLayout>;
  let videos: ReturnType<typeof queueVideos>;
  beforeEach(() => {
    vi.mocked(listPending).mockResolvedValue(items);
    videos = queueVideos();
    layout = stubLayout(
      (t) =>
        Object.entries(heights).find(([k]) => t.includes(k))?.[1] ??
        (t.includes("Watch on YouTube") ? 120 : 260),
    );
  });
  afterEach(() => layout.restore());

  // Opens the last card with its 600 px text, all at rest.
  async function openLast() {
    render(<Inbox />);
    await toggle("Video 5");
    await videos.answer("v5", text(5));
    layout.finish();
  }

  it("holds its height in a higher row until the next choice", async () => {
    await openLast();
    await toggle("Video 1");
    expect(li()).toHaveClass("is-stale");
    expect(li().style.minHeight).toBe("600px");
    await videos.answer("v1", text(1));
    expect(await panel()).toHaveTextContent("Text 1.");
    expect(li().style.minHeight).toBe("600px");
    expect(layout.animate).not.toHaveBeenCalled();

    // A lower row: the room goes once that card's text is in, gliding.
    await toggle("Video 4");
    expect(li()).toHaveClass("is-stale");
    expect(li().style.minHeight).toBe("600px");
    await videos.answer("v4", text(4));
    expect(li().style.minHeight).toBe("");
    expect(layout.animate.mock.calls[0]?.[0]).toEqual([
      { height: "600px" },
      { height: "250px" },
    ]);
  });

  it("takes a known text's height at once in a higher row", async () => {
    render(<Inbox />);
    await toggle("Video 1");
    await videos.answer("v1", text(1));
    await toggle("Video 5");
    await videos.answer("v5", text(5));
    layout.finish();

    await toggle("Video 1");
    expect(await panel()).toHaveTextContent("Text 1.");
    expect(li().style.minHeight).toBe("");
    expect(layout.animate).not.toHaveBeenCalled();
  });

  it("keeps the room of the first placeholder under a shorter text", async () => {
    render(<Inbox />);
    await toggle("Video 1");
    expect(li()).toHaveClass("is-skel");
    await videos.answer("v1", text(1));
    expect(await panel()).toHaveTextContent("Text 1.");
    expect(li().style.minHeight).toBe("260px");
    expect(layout.animate).not.toHaveBeenCalled();
  });

  it("lets go of the held height when the window is resized", async () => {
    await openLast();
    await toggle("Video 1");
    expect(li().style.minHeight).toBe("600px");
    // A toolbar or a keyboard sliding in changes the height alone.
    fireEvent(window, new Event("resize"));
    expect(li().style.minHeight).toBe("600px");
    vi.stubGlobal("innerWidth", window.innerWidth - 200);
    fireEvent(window, new Event("resize"));
    expect(li().style.minHeight).toBe("");
  });

  it("holds the taller placeholder when the summary is done meanwhile", async () => {
    vi.mocked(listPending).mockResolvedValue([
      baseItem({ summary_status: "running" }),
    ]);
    const { rerender } = render(<Inbox liveTick={0} />);
    await toggle("First pending video");
    expect(li().style.minHeight).toBe("120px");
    vi.mocked(listPending).mockResolvedValue([baseItem()]);
    rerender(<Inbox liveTick={1} />);
    await waitFor(() => expect(li().style.minHeight).toBe("260px"));
  });

  it("does not take an outdated page for the text of a higher card", async () => {
    vi.mocked(listPending).mockResolvedValue([
      baseItem({ video_id: "v1", title: "Video 1", summary_status: "running" }),
      ...items.slice(1),
    ]);
    const { rerender } = render(<Inbox liveTick={0} />);
    fireEvent.focus(await button("Video 1", /Video 1/));
    await videos.answer(
      "v1",
      detail({ id: "v1", summary: "", summary_status: "running" }),
    );
    await toggle("Video 5");
    await videos.answer("v5", text(5));
    layout.finish();
    vi.mocked(listPending).mockResolvedValue(items);
    rerender(<Inbox liveTick={1} />);
    await waitFor(() => expect(screen.queryByText("Summarizing")).toBeNull());

    await toggle("Video 1");
    expect(li()).toHaveClass("is-stale");
    expect(li().style.minHeight).toBe("600px");
    await videos.answer("v1", text(1));
    expect(await panel()).toHaveTextContent("Text 1.");
  });

  it("holds one line and the rail where no summary is written yet", async () => {
    vi.mocked(listPending).mockResolvedValue([
      baseItem({ summary_status: "running", category: "tech" }),
      itemB,
    ]);
    render(<Inbox />);
    await toggle("First pending video");
    const p = await panel();
    expect(p.querySelector(".skel")).toHaveClass("is-line");
    expect(within(p).getByLabelText("Category")).toBeInTheDocument();
    expect(within(p).getByText("Watch on YouTube")).toBeInTheDocument();

    await toggle("Second pending video");
    expect(p.querySelector(".skel")).not.toHaveClass("is-line");
    expect(li().style.minHeight).toBe("260px");
    expect(within(p).queryByText("Watch on YouTube")).toBeNull();
  });
});

describe("Inbox prefetch on pointing at a card", () => {
  it("asks once per video, by pointer or focus", async () => {
    const videos = queueVideos();
    render(<Inbox />);
    const third = await button("Third pending video", /Third/);
    fireEvent.pointerEnter(third);
    await waitFor(() => expect(videos.calls("v3")).toBe(1));
    fireEvent.focus(third);
    fireEvent.click(third);
    expect(videos.calls("v3")).toBe(1);
    fireEvent.focus(await button("First pending video", /First/));
    expect(videos.calls("v1")).toBe(1);
  });

  it("asks for nothing when the pointer only passes", async () => {
    const videos = queueVideos();
    render(<Inbox />);
    const first = await button("First pending video", /First/);
    const third = await button("Third pending video", /Third/);
    vi.useFakeTimers();
    try {
      fireEvent.pointerEnter(first);
      fireEvent.pointerLeave(first);
      fireEvent.pointerEnter(third);
      vi.runAllTimers();
      expect(videos.calls("v1")).toBe(0);
      expect(videos.calls("v3")).toBe(1);
    } finally {
      vi.useRealTimers();
    }
  });

  it("asks for nothing where there is no page", async () => {
    const videos = queueVideos();
    vi.mocked(listPending).mockResolvedValue([
      baseItem({ summary_status: "", has_subtitles: false }),
    ]);
    render(<Inbox />);
    fireEvent.focus(await button("First pending video", /First/));
    expect(videos.calls("v1")).toBe(0);
  });
});

describe("Inbox list tools", () => {
  // The search text lives in App.
  function Host(props: ComponentProps<typeof Inbox>) {
    const [search, setSearch] = useState("");
    return <Inbox {...props} search={search} onSearchChange={setSearch} />;
  }

  it("narrows to one channel, and lets go once it is empty", async () => {
    const user = userEvent.setup();
    render(<Inbox />);
    await list();
    await user.selectOptions(
      screen.getByLabelText("Channel"),
      "Channel Two (1)",
    );
    expect(titles()).toEqual(["Second pending video"]);
    await user.click(await button("Second pending video", /^Ignore/));
    await waitFor(() =>
      expect(titles()).toEqual(["First pending video", "Third pending video"]),
    );
    expect(screen.getByLabelText("Channel")).toHaveValue("all");
  });

  it("searches, reports the order, and clears on close", async () => {
    const user = userEvent.setup();
    const onOrderChange = vi.fn();
    render(<Host onOrderChange={onOrderChange} />);
    await list();
    const toggle = screen.getByRole("button", { name: "Search and sort" });
    await user.click(toggle);
    await user.type(screen.getByRole("searchbox"), "second");
    expect(titles()).toEqual(["Second pending video"]);
    // The reading page steps through exactly what is on screen here.
    expect(onOrderChange).toHaveBeenLastCalledWith(["v2"]);
    await user.type(screen.getByRole("searchbox"), "zzz");
    expect(screen.getByText(/matches “secondzzz”/)).toBeInTheDocument();
    await user.click(toggle);
    expect(titles()).toHaveLength(3);
    expect(screen.queryByRole("searchbox")).toBeNull();
  });

  it("shows the search kept from an earlier visit, and keeps it when emptied", async () => {
    const { rerender } = render(<Inbox search="second" />);
    await list();
    const field = screen.getByRole("searchbox");
    expect(field).toHaveValue("second");
    rerender(<Inbox search="" />);
    expect(screen.getByRole("searchbox")).toBe(field);
  });

  it("opens on the newest air date and sorts otherwise on request", async () => {
    const user = userEvent.setup();
    vi.mocked(listPending).mockResolvedValue([
      baseItem({
        video_id: "a",
        title: "Older",
        duration_seconds: 9000,
        published_at: "2026-07-01",
      }),
      baseItem({ video_id: "b", title: "Newer", published_at: "2026-07-23" }),
    ]);
    render(<Inbox />);
    await list();
    expect(titles()).toEqual(["Newer", "Older"]);
    await user.click(screen.getByRole("button", { name: "Search and sort" }));
    await user.selectOptions(screen.getByLabelText("Sort"), "longest");
    expect(titles()).toEqual(["Older", "Newer"]);
  });

  it("downloads all that is on screen, one at a time", async () => {
    const user = userEvent.setup();
    render(<Inbox search="pending video" />);
    await list();
    await user.click(screen.getByRole("button", { name: "Download all" }));
    expect(await screen.findByText("Inbox is empty")).toBeInTheDocument();
    expect(vi.mocked(downloadPending).mock.calls.map((c) => c[0])).toEqual([
      "v1",
      "v2",
      "v3",
    ]);
  });

  it("asks before a large batch", async () => {
    const user = userEvent.setup();
    vi.mocked(listPending).mockResolvedValue(
      Array.from({ length: 12 }, (_, i) =>
        baseItem({ video_id: `m${i}`, title: `Bulk ${i}` }),
      ),
    );
    render(<Inbox />);
    await list();
    await user.click(screen.getByRole("button", { name: "Download all" }));
    expect(downloadPending).not.toHaveBeenCalled();
    await user.click(
      screen.getByRole("button", { name: "Confirm 12 downloads" }),
    );
    await waitFor(() => expect(downloadPending).toHaveBeenCalledTimes(12));
  });
});

describe("Inbox live refresh", () => {
  it("refetches when liveTick moves", async () => {
    const { rerender } = render(<Inbox liveTick={0} />);
    await list();
    vi.mocked(listPending).mockResolvedValue([
      itemA,
      baseItem({ video_id: "v9", title: "Freshly scanned" }),
    ]);
    rerender(<Inbox liveTick={1} />);
    expect(await screen.findByText("Freshly scanned")).toBeInTheDocument();
    expect(listPending).toHaveBeenCalledTimes(2);
  });

  // A list fetched before a decision must not bring back what it removed: the
  // stale answer is thrown away and asked for again.
  it("ignores a list that is older than a decision", async () => {
    const user = userEvent.setup();
    const { rerender } = render(<Inbox liveTick={0} />);
    await list();
    let answer!: (list: PendingItem[]) => void;
    vi.mocked(listPending).mockImplementationOnce(
      () => new Promise((r) => (answer = r)),
    );
    rerender(<Inbox liveTick={1} />);
    await waitFor(() => expect(listPending).toHaveBeenCalledTimes(2));
    await user.click(await button("First pending video", /^Ignore/));
    await waitFor(() => expect(titles()).toHaveLength(2));
    vi.mocked(listPending).mockResolvedValue([itemB, itemC]);
    answer([itemA, itemB, itemC]);
    await waitFor(() => expect(listPending).toHaveBeenCalledTimes(3));
    expect(titles()).not.toContain("First pending video");
  });
});

// A phone, or a window too narrow for two cards.
describe("Inbox without room for cards", () => {
  beforeEach(() => stubWidth(390));

  it("opens the reading page and decides in the row", async () => {
    const user = userEvent.setup();
    const onOpen = vi.fn();
    render(<Inbox onOpen={onOpen} />);
    const second = await row("Second pending video");
    await user.click(within(second).getByRole("button", { name: /Second/ }));
    expect(onOpen).toHaveBeenCalledWith("v2");
    expect(opened()).toBeNull();
    await user.click(within(second).getByRole("button", { name: "Ignore" }));
    expect(ignorePending).toHaveBeenCalledWith("v2");
    expect(onOpen).toHaveBeenCalledTimes(1);
    await waitFor(() => expect(titles()).toHaveLength(2));
  });

  it("leads a video peeq has not read to YouTube", async () => {
    vi.mocked(listPending).mockResolvedValue([
      baseItem({ summary_status: "" }),
    ]);
    render(<Inbox />);
    const link = within(await row("First pending video")).getByRole("link");
    expect(link).toHaveAttribute("href", "https://youtube.com/watch?v=v1");
    expect(link).toHaveAttribute("rel", "noopener noreferrer");
    expect(link).toHaveTextContent("Waiting for captions");
  });

  it("takes no second decision while one is out", async () => {
    vi.mocked(ignorePending).mockReturnValue(new Promise(() => {}));
    const user = userEvent.setup();
    render(<Inbox />);
    const ignore = async (title: string) =>
      within(await row(title)).getByRole("button", { name: "Ignore" });
    await user.click(await ignore("First pending video"));
    expect(await ignore("Second pending video")).toBeDisabled();
  });

  // The next row slides under a pointer that has not moved, and would be
  // painted as if its Download were the one just pressed.
  it("holds the hover paint until the pointer moves", async () => {
    const user = userEvent.setup();
    render(<Inbox />);
    await user.click(
      within(await row("First pending video")).getByRole("button", {
        name: "Download",
      }),
    );
    const ul = document.querySelector(".iblist ul") as HTMLElement;
    await waitFor(() => expect(ul).toHaveClass("is-hover-locked"));
    fireEvent.pointerMove(ul);
    expect(ul).not.toHaveClass("is-hover-locked");
  });
});
