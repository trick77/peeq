import { describe, it, expect, vi, beforeEach } from "vitest";
import { render, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { StrictMode } from "react";
import { Inbox } from "./Inbox";
import type { PendingItem } from "../api/types";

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

vi.mock("../api/pending", () => ({
  listPending: vi.fn(),
  downloadPending: vi.fn(),
  ignorePending: vi.fn(),
}));

import { listPending, downloadPending, ignorePending } from "../api/pending";

describe("Inbox", () => {
  beforeEach(() => {
    vi.mocked(listPending).mockReset();
    vi.mocked(downloadPending).mockReset();
    vi.mocked(ignorePending).mockReset();
    vi.mocked(listPending).mockResolvedValue([itemA, itemB]);
    vi.mocked(downloadPending).mockResolvedValue(undefined);
    vi.mocked(ignorePending).mockResolvedValue(undefined);
  });

  it("lists pending items with the thumbnail proxied through the backend", async () => {
    render(<Inbox />);
    expect(await screen.findByText("First pending video")).toBeInTheDocument();
    expect(screen.getByText("Second pending video")).toBeInTheDocument();
    const imgs = document.querySelectorAll(
      "img",
    ) as NodeListOf<HTMLImageElement>;
    expect(imgs).toHaveLength(2);
    // The card loads /api/pending/{id}/thumbnail, not the raw i.ytimg.com URL:
    // peeq fetches and caches the poster server-side so the browser never talks
    // to YouTube's CDN.
    expect(Array.from(imgs).map((i) => i.getAttribute("src"))).toEqual(
      expect.arrayContaining([
        "/api/pending/v1/thumbnail",
        "/api/pending/v2/thumbnail",
      ]),
    );
  });

  it("links the title to the video on YouTube, in a new tab", async () => {
    render(<Inbox />);
    const link = await screen.findByRole("link", {
      name: "First pending video",
    });
    expect(link).toHaveAttribute("href", "https://youtube.com/watch?v=v1");
    expect(link).toHaveAttribute("target", "_blank");
    expect(link).toHaveAttribute("rel", "noopener noreferrer");
  });

  it("clicking Download calls downloadPending and removes the row", async () => {
    const user = userEvent.setup();
    render(<Inbox />);
    await screen.findByText("First pending video");
    const row = screen
      .getByText("First pending video")
      .closest(".card") as HTMLElement;
    await user.click(within(row).getByRole("button", { name: /^download$/i }));
    await waitFor(() => {
      expect(downloadPending).toHaveBeenCalledWith("v1");
    });
    await waitFor(() => {
      expect(screen.queryByText("First pending video")).not.toBeInTheDocument();
    });
    expect(screen.getByText("Second pending video")).toBeInTheDocument();
  });

  it("clicking Ignore calls ignorePending and removes the row", async () => {
    const user = userEvent.setup();
    render(<Inbox />);
    await screen.findByText("Second pending video");
    const row = screen
      .getByText("Second pending video")
      .closest(".card") as HTMLElement;
    await user.click(within(row).getByRole("button", { name: /ignore/i }));
    await waitFor(() => {
      expect(ignorePending).toHaveBeenCalledWith("v2");
    });
    await waitFor(() => {
      expect(
        screen.queryByText("Second pending video"),
      ).not.toBeInTheDocument();
    });
    expect(screen.getByText("First pending video")).toBeInTheDocument();
  });

  it("clicking a channel name opens its page", async () => {
    const user = userEvent.setup();
    const onOpenChannel = vi.fn();
    render(<Inbox onOpenChannel={onOpenChannel} />);
    await screen.findByText("First pending video");

    const cardA = screen
      .getByText("First pending video")
      .closest(".card") as HTMLElement;
    await user.click(
      within(cardA).getByRole("button", { name: "Channel One" }),
    );

    expect(onOpenChannel).toHaveBeenCalledWith("c1");
  });

  // The count used to be pushed from inside a setItems updater — a parent
  // setState during this component's render, which React warns about and
  // StrictMode runs twice. It is an effect on the length now, so every
  // change is reported once, whatever React does with the updater.
  it("reports each count change exactly once, even under StrictMode", async () => {
    const user = userEvent.setup();
    const onCountChange = vi.fn();
    render(
      <StrictMode>
        <Inbox onCountChange={onCountChange} />
      </StrictMode>,
    );
    await screen.findByText("Second pending video");
    // StrictMode ran the mount effect twice, so the list was fetched twice…
    await waitFor(() => expect(listPending).toHaveBeenCalledTimes(2));
    // …and the count was still reported once.
    await waitFor(() => expect(onCountChange).toHaveBeenCalledWith(2));
    expect(onCountChange).toHaveBeenCalledTimes(1);
    onCountChange.mockClear();
    const row = screen
      .getByText("Second pending video")
      .closest(".card") as HTMLElement;
    await user.click(within(row).getByRole("button", { name: /ignore/i }));
    await waitFor(() => expect(onCountChange).toHaveBeenCalledWith(1));
    expect(onCountChange).toHaveBeenCalledTimes(1);
  });

  // Removing a card reflows the grid under a cursor that never moved, and the
  // browser then paints :hover on whatever control lands beneath it — the next
  // card's Download comes up lit as if it were the one just pressed. The lock
  // suppresses that paint; only a real pointer move lifts it, because a click
  // without one is the accidental second download this guards against.
  it("locks the grid's hover paint after Download, until the pointer moves", async () => {
    const user = userEvent.setup();
    render(<Inbox />);
    await screen.findByText("First pending video");
    const card = screen
      .getByText("First pending video")
      .closest(".card") as HTMLElement;
    await user.click(within(card).getByRole("button", { name: /download/i }));
    const grid = document.querySelector(".inbox-grid") as HTMLElement;
    await waitFor(() => {
      expect(grid.classList.contains("is-hover-locked")).toBe(true);
    });

    await user.pointer({ target: grid, coords: { x: 10, y: 10 } });

    await waitFor(() => {
      expect(grid.classList.contains("is-hover-locked")).toBe(false);
    });
  });

  it("shows the category and the primary subcategory, every label in the tooltip", async () => {
    const sub = (id: string, label: string) => ({
      id: `sports/${id}`,
      label,
      category: "sports",
      category_label: "Sports & Fitness",
    });
    vi.mocked(listPending).mockResolvedValue([
      baseItem({
        category: "sports",
        subcategories: [sub("cycling", "Cycling"), sub("racing", "Racing")],
      }),
    ]);
    const { container } = render(<Inbox />);
    expect(await screen.findByText("Sports · Cycling")).toBeInTheDocument();
    const pill = container.querySelector(".inbox-cat");
    expect(pill?.getAttribute("title")).toBe("Sports · Cycling, Racing");
  });

  it("shows an empty-state line when the inbox is empty", async () => {
    vi.mocked(listPending).mockResolvedValue([]);
    render(<Inbox />);
    expect(await screen.findByText("Your inbox is empty.")).toBeInTheDocument();
  });

  it("reports a failed load instead of an empty inbox", async () => {
    vi.mocked(listPending).mockRejectedValue(new Error("pending is down"));
    render(<Inbox />);
    expect(await screen.findByText("pending is down")).toBeInTheDocument();
    expect(screen.queryByText("Loading…")).toBeNull();
    expect(screen.queryByText("Your inbox is empty.")).toBeNull();
  });

  it("filters the grid to a single channel via its chip", async () => {
    const user = userEvent.setup();
    render(<Inbox />);
    await screen.findByText("First pending video");

    // Two channels → chips appear. Click Channel Two's chip.
    await user.click(screen.getByRole("button", { name: /Channel Two/ }));

    expect(screen.getByText("Second pending video")).toBeInTheDocument();
    expect(screen.queryByText("First pending video")).not.toBeInTheDocument();
  });

  it("Download all queues every visible item one at a time", async () => {
    const user = userEvent.setup();
    render(<Inbox />);
    await screen.findByText("First pending video");

    await user.click(screen.getByRole("button", { name: /^download all$/i }));

    await waitFor(() => {
      expect(downloadPending).toHaveBeenCalledWith("v1");
      expect(downloadPending).toHaveBeenCalledWith("v2");
    });
    await waitFor(() => {
      expect(screen.queryByText("First pending video")).not.toBeInTheDocument();
      expect(
        screen.queryByText("Second pending video"),
      ).not.toBeInTheDocument();
    });
  });

  it("Download all confirms before a large batch", async () => {
    const user = userEvent.setup();
    const many = Array.from({ length: 12 }, (_, i) =>
      baseItem({
        video_id: `m${i}`,
        title: `Bulk video ${i}`,
        channel_id: "c1",
        channel_name: "Channel One",
      }),
    );
    vi.mocked(listPending).mockResolvedValue(many);
    render(<Inbox />);
    await screen.findByText("Bulk video 0");

    // First click only arms the confirm — nothing is downloaded yet.
    await user.click(screen.getByRole("button", { name: /^download all$/i }));
    expect(downloadPending).not.toHaveBeenCalled();
    const confirm = await screen.findByRole("button", { name: /confirm/i });

    // Second click runs it.
    await user.click(confirm);
    await waitFor(() => {
      expect(downloadPending).toHaveBeenCalledTimes(12);
    });
  });

  it("fires onQueued after a Download so the queue can seed", async () => {
    const user = userEvent.setup();
    const onQueued = vi.fn();
    render(<Inbox onQueued={onQueued} />);
    await screen.findByText("First pending video");
    const row = screen
      .getByText("First pending video")
      .closest(".card") as HTMLElement;
    await user.click(within(row).getByRole("button", { name: /^download$/i }));
    await waitFor(() => expect(onQueued).toHaveBeenCalled());
  });

  it("surfaces a failure from Download and keeps the row", async () => {
    const user = userEvent.setup();
    vi.mocked(downloadPending).mockRejectedValue(new Error("disk is full"));
    render(<Inbox />);
    await screen.findByText("First pending video");
    const row = screen
      .getByText("First pending video")
      .closest(".card") as HTMLElement;
    await user.click(within(row).getByRole("button", { name: /^download$/i }));

    expect(await screen.findByText("disk is full")).toBeInTheDocument();
    // The row stays put — a failed download is still a decision to make.
    expect(screen.getByText("First pending video")).toBeInTheDocument();
  });

  it("omits the date rather than showing discovered_at when unpublished", async () => {
    const daysAgoISO = (n: number) =>
      new Date(Date.now() - n * 86400000).toISOString().slice(0, 10);
    vi.mocked(listPending).mockResolvedValue([
      baseItem({ published_at: undefined, discovered_at: daysAgoISO(23) }),
    ]);
    render(<Inbox />);
    await screen.findByText("First pending video");
    const by = document.querySelector(".card .by") as HTMLElement;
    expect(by.textContent).toContain("Channel One");
    // The item was discovered 23 days ago, but a discovery date must NOT be
    // rendered as a publish date — the whole reason the fields stay apart.
    expect(by.textContent).not.toContain("ago");
    expect(by.querySelector(".dot")).not.toBeInTheDocument();
  });

  describe("sort", () => {
    const older = baseItem({
      video_id: "v3",
      title: "Older video",
      duration_seconds: 10,
      published_at: "2026-07-01",
    });
    const newer = baseItem({
      video_id: "v4",
      title: "Anewer video",
      duration_seconds: 9000,
      published_at: "2026-07-23",
    });

    function titles(): string[] {
      return Array.from(document.querySelectorAll(".card h3")).map(
        (h) => h.textContent ?? "",
      );
    }

    // Nothing in the inbox has been downloaded, so the ONLY date these items
    // have is when they aired. The default must be air date, newest first.
    it("defaults to newest air date first", async () => {
      vi.mocked(listPending).mockResolvedValue([older, newer]);
      render(<Inbox />);
      await screen.findByText("Older video");
      expect(titles()).toEqual(["Anewer video", "Older video"]);
      expect((screen.getByLabelText("Sort") as HTMLSelectElement).value).toBe(
        "newest",
      );
    });

    it("reorders the grid when a different order is picked", async () => {
      const user = userEvent.setup();
      vi.mocked(listPending).mockResolvedValue([older, newer]);
      render(<Inbox />);
      await screen.findByText("Older video");

      await user.selectOptions(screen.getByLabelText("Sort"), "oldest");
      expect(titles()).toEqual(["Older video", "Anewer video"]);

      await user.selectOptions(screen.getByLabelText("Sort"), "longest");
      expect(titles()).toEqual(["Anewer video", "Older video"]);
    });
  });

  it("narrows the grid by the search", async () => {
    render(<Inbox search="second" />);
    expect(await screen.findByText("Second pending video")).toBeInTheDocument();
    expect(screen.queryByText("First pending video")).toBeNull();
  });

  describe("live refresh", () => {
    it("refetches when liveTick moves and shows the new item", async () => {
      const { rerender } = render(<Inbox liveTick={0} />);
      await screen.findByText("Second pending video");
      const itemC = baseItem({ video_id: "v3", title: "Freshly scanned" });
      vi.mocked(listPending).mockResolvedValue([itemA, itemB, itemC]);

      rerender(<Inbox liveTick={1} />);

      expect(await screen.findByText("Freshly scanned")).toBeInTheDocument();
      expect(listPending).toHaveBeenCalledTimes(2);
    });

    // A list fetched before a click must not resurrect the card the click
    // just removed: the stale answer is thrown away and asked again.
    it("a refetch that started before an Ignore does not bring the card back", async () => {
      const user = userEvent.setup();
      const { rerender } = render(<Inbox liveTick={0} />);
      await screen.findByText("Second pending video");

      let answer!: (list: PendingItem[]) => void;
      vi.mocked(listPending).mockImplementationOnce(
        () => new Promise((r) => (answer = r)),
      );
      rerender(<Inbox liveTick={1} />);
      await waitFor(() => expect(listPending).toHaveBeenCalledTimes(2));

      const card = screen
        .getByText("First pending video")
        .closest(".card") as HTMLElement;
      await user.click(within(card).getByRole("button", { name: "Ignore" }));
      await waitFor(() =>
        expect(screen.queryByText("First pending video")).toBeNull(),
      );

      vi.mocked(listPending).mockResolvedValue([itemB]);
      answer([itemA, itemB]);

      await waitFor(() => expect(listPending).toHaveBeenCalledTimes(3));
      expect(screen.queryByText("First pending video")).toBeNull();
    });
  });
});

// The summary marker and the card's click target — the two things the Inbox
// gained when peeq started reading videos before you decide on them.
describe("Inbox summaries", () => {
  beforeEach(() => {
    vi.mocked(listPending).mockReset();
    vi.mocked(downloadPending).mockReset();
    vi.mocked(ignorePending).mockReset();
    vi.mocked(downloadPending).mockResolvedValue(undefined);
    vi.mocked(ignorePending).mockResolvedValue(undefined);
  });

  // Three states, and the third is why the API sends two fields. An empty
  // summary_status means "not reached yet" on an opted-in channel and "never
  // will be" on an opted-out one; only the second should be silent.
  it("marks a read video, a pending one, and stays silent otherwise", async () => {
    vi.mocked(listPending).mockResolvedValue([
      baseItem({ video_id: "done", title: "Read already" }),
      baseItem({
        video_id: "wait",
        title: "Still reading",
        summary_status: "",
        auto_summary: true,
      }),
      baseItem({
        video_id: "busy",
        title: "Being read now",
        summary_status: "pending",
        auto_summary: true,
        has_subtitles: true,
      }),
      baseItem({
        video_id: "off",
        title: "Channel opted out",
        summary_status: "",
        auto_summary: false,
      }),
    ]);
    render(<Inbox onOpen={vi.fn()} />);

    const card = async (title: string) =>
      (await screen.findByText(title)).closest(".card") as HTMLElement;

    expect(
      within(await card("Read already")).getByRole("button", {
        name: "Read summary",
      }),
    ).toBeTruthy();
    expect(
      within(await card("Still reading")).getByText("Waiting for captions"),
    ).toBeTruthy();
    expect(
      within(await card("Being read now")).getByText("Summarizing…"),
    ).toBeTruthy();
    expect(
      within(await card("Channel opted out")).queryByText(/summary/i),
    ).toBeNull();
    expect(
      within(await card("Channel opted out")).queryByText(
        "Waiting for captions",
      ),
    ).toBeNull();
  });

  // A no_transcript video with no captions is one the fetcher gave up on. It
  // used to draw nothing and go inert, which made a failed fetch look like a
  // card nobody had read, permanently — nothing retries a settled video. Now
  // it says so and opens, because the page carries the reason and the retry.
  it("marks and opens a video whose captions never arrived", async () => {
    vi.mocked(listPending).mockResolvedValue([
      baseItem({
        video_id: "silent",
        title: "No captions ever",
        summary_status: "no_transcript",
        has_subtitles: false,
      }),
    ]);
    const onOpen = vi.fn();
    render(<Inbox onOpen={onOpen} />);

    const card = (await screen.findByText("No captions ever")).closest(
      "article",
    ) as HTMLElement;
    expect(card.className).not.toContain("is-inert");
    await userEvent.click(
      within(card).getByRole("button", { name: /No captions/ }),
    );

    expect(onOpen).toHaveBeenCalledWith("silent");
  });

  // Once nothing will retry it, silence is the wrong answer: the marker leads
  // to the Player, because that is where Reprocess lives.
  it("marks a summary that gave up and opens the player", async () => {
    vi.mocked(listPending).mockResolvedValue([
      baseItem({
        video_id: "bad",
        title: "Failed",
        summary_status: "error",
        summary_gave_up: true,
      }),
    ]);
    const onOpen = vi.fn();
    render(<Inbox onOpen={onOpen} />);

    await userEvent.click(
      await screen.findByRole("button", { name: /Summary failed/ }),
    );

    expect(onOpen).toHaveBeenCalledWith("bad");
  });

  it("opens the summary from the marker", async () => {
    vi.mocked(listPending).mockResolvedValue([itemA]);
    const onOpen = vi.fn();
    render(<Inbox onOpen={onOpen} />);
    await screen.findByText("First pending video");

    await userEvent.click(screen.getByRole("button", { name: "Read summary" }));

    expect(onOpen).toHaveBeenCalledWith("v1");
    // Once, not twice: the card's own click handler has to stand down for a
    // press that lands on a button inside it.
    expect(onOpen).toHaveBeenCalledTimes(1);
  });

  // A video the caption fetcher has not reached has no videos row, so its page
  // would 404. That is the common case on a fresh inbox, not an edge — and the
  // card must not offer a pointer to it either.
  it("does not open a video peeq has not read yet", async () => {
    vi.mocked(listPending).mockResolvedValue([
      baseItem({ video_id: "unread", summary_status: "", auto_summary: true }),
    ]);
    const onOpen = vi.fn();
    render(<Inbox onOpen={onOpen} />);

    const title = await screen.findByText("First pending video");
    const card = title.closest(".card") as HTMLElement;
    await userEvent.click(card.querySelector(".thumb") as HTMLElement);

    expect(onOpen).not.toHaveBeenCalled();
    expect(card.className).toContain("is-inert");
  });

  it("opens the video when the card is clicked", async () => {
    vi.mocked(listPending).mockResolvedValue([itemA]);
    const onOpen = vi.fn();
    render(<Inbox onOpen={onOpen} />);

    const title = await screen.findByText("First pending video");
    const poster = (title.closest("article") as HTMLElement).querySelector(
      ".thumb",
    ) as HTMLElement;
    await userEvent.click(poster);

    expect(onOpen).toHaveBeenCalledWith("v1");
  });

  // The guard that makes a whole-card click target safe. Without it, pressing
  // Ignore would also navigate to the page of the video you just dismissed.
  it("leaves the action bar its own clicks", async () => {
    vi.mocked(listPending).mockResolvedValue([itemA]);
    const onOpen = vi.fn();
    render(<Inbox onOpen={onOpen} />);
    await screen.findByText("First pending video");

    await userEvent.click(screen.getByRole("button", { name: /Ignore/ }));

    expect(ignorePending).toHaveBeenCalledWith("v1");
    expect(onOpen).not.toHaveBeenCalled();
  });
});

// The Inbox owns the on-screen order — search, channel chip and sort all shape
// it — so it is the only thing that can tell a video's page where it sits.
describe("Inbox order reporting", () => {
  beforeEach(() => {
    vi.mocked(listPending).mockReset();
    vi.mocked(listPending).mockResolvedValue([itemA, itemB]);
  });

  // A page that re-derived the order from the API would say "2 of 14" while the
  // grid behind it showed one result. Searching has to narrow it here too.
  it("reports only what a search leaves visible", async () => {
    const onOrderChange = vi.fn();
    render(<Inbox onOrderChange={onOrderChange} search="Second" />);

    await screen.findByText("Second pending video");
    await waitFor(() => expect(onOrderChange).toHaveBeenCalledWith(["v2"]));
  });
});
