import type { ComponentProps } from "react";
import { describe, it, expect, vi } from "vitest";
import { render, screen, fireEvent, within } from "@testing-library/react";
import "@testing-library/jest-dom/vitest";
import { AnswerPanel, type AnswerState } from "./AnswerPanel";

// Four retrieved passages, of which an answer typically uses some. The panel
// shows what it used — see answerSources.ts. Passages 1 and 4 come from the SAME
// video, which is the ordinary case: retrieval hands the model up to three
// passages per video.
const sources = [
  {
    n: 1,
    video_id: "v1",
    title: "Why Athletes Cramp",
    channel_name: "Peter Attia MD",
    start_seconds: 872,
    kind: "transcript",
    snippet: "the electrolytes you replace",
  },
  {
    n: 2,
    video_id: "v2",
    title: "Hydration Protocols",
    channel_name: "Huberman Lab",
    start_seconds: 0,
    kind: "summary",
    snippet: "a whole-video summary",
  },
  {
    n: 3,
    video_id: "v3",
    title: "Sodium and Sport",
    channel_name: "Attia",
    start_seconds: 40,
    kind: "transcript",
    snippet: "sodium losses in sweat",
  },
  {
    n: 4,
    video_id: "v1",
    title: "Why Athletes Cramp",
    channel_name: "Peter Attia MD",
    start_seconds: 1140,
    kind: "transcript",
    snippet: "and the cramp comes back",
  },
];

// The videos frame of the same stream. A source carries channel_name but no
// channel_id, so the panel looks the id up here to make the channel navigate.
const videos = [
  {
    id: "v1",
    title: "Why Athletes Cramp",
    channel_id: "c1",
    channel_name: "Peter Attia MD",
    duration_seconds: 1200,
    has_thumbnail: true,
    status: "downloaded",
  },
  {
    id: "v2",
    title: "Hydration Protocols",
    channel_id: "c2",
    channel_name: "Huberman Lab",
    duration_seconds: 1200,
    has_thumbnail: true,
    status: "downloaded",
  },
  {
    id: "v3",
    title: "Sodium and Sport",
    channel_id: "c3",
    channel_name: "Attia",
    duration_seconds: 1200,
    has_thumbnail: true,
    status: "downloaded",
  },
];

function state(over: Partial<AnswerState> = {}): AnswerState {
  return { status: "done", text: "", sources, videos, ...over };
}

// Panel supplies the handlers every test would otherwise repeat; anything a
// test passes explicitly wins.
function Panel(
  props: Partial<ComponentProps<typeof AnswerPanel>> & { state: AnswerState },
) {
  return (
    <AnswerPanel
      onOpen={vi.fn()}
      onOpenVideo={vi.fn()}
      onOpenChannel={vi.fn()}
      {...props}
    />
  );
}

describe("AnswerPanel", () => {
  it("renders partial text while streaming", () => {
    render(
      <Panel
        state={state({ status: "generating", text: "Yes — twice, and" })}
      />,
    );
    // Text is split into fade segments, so match on the container.
    expect(document.querySelector(".answer-body")?.textContent).toContain(
      "Yes — twice, and",
    );
  });

  // The wait has three parts and each label is true only of its own. One label
  // across the whole wait could not say that retrieval had already succeeded,
  // which is what made five seconds of the model thinking read like a stall.
  it("names the wait phase it is actually in", () => {
    const { rerender } = render(
      <Panel state={state({ status: "understanding", text: "" })} />,
    );
    expect(screen.getByText("Understanding your question")).toBeInTheDocument();

    rerender(<Panel state={state({ status: "retrieving", text: "" })} />);
    expect(screen.getByText("Searching your library")).toBeInTheDocument();

    rerender(<Panel state={state({ status: "generating", text: "" })} />);
    expect(
      screen.getByText(`Thinking about ${videos.length} videos`),
    ).toBeInTheDocument();
  });

  it("counts the sources the answer cited, not the ones retrieved", () => {
    render(
      <Panel state={state({ text: "Attia says so[1], and again[3]." })} />,
    );
    // Four were retrieved; two videos were used.
    expect(screen.getByText("2 sources")).toBeInTheDocument();
  });

  // The renumbering signal. The answer cites [3] first, so it renders as 1 —
  // and the accessible name has to agree with the numeral, or a screen-reader
  // user is sent to a row that is not there.
  it("renumbers citations from 1 in order of first mention", () => {
    const onOpen = vi.fn();
    render(
      <Panel
        state={state({ text: "Sodium matters[3], and so does water[1]." })}
        onOpen={onOpen}
      />,
    );
    const first = screen.getByRole("button", { name: /Source 1: Sodium and/ });
    expect(first).toHaveTextContent("1");

    fireEvent.click(first);
    expect(onOpen).toHaveBeenCalledWith("v3", 40);
  });

  // A row stands for the whole video — it may cover several cited moments — so
  // it opens the video where the viewer left it rather than seeking to whichever
  // moment happened to be cited first.
  it("lists the cited sources as rows that open the video on click", () => {
    const onOpen = vi.fn();
    const onOpenVideo = vi.fn();
    render(
      <Panel
        state={state({ text: "One[1] and two[2]." })}
        onOpen={onOpen}
        onOpenVideo={onOpenVideo}
      />,
    );
    const rows = document.querySelectorAll(".answer-sources .srcrow");
    expect(rows).toHaveLength(2);
    fireEvent.click(rows[0]);
    expect(onOpenVideo).toHaveBeenCalledWith("v1");
    expect(onOpen).not.toHaveBeenCalled();
  });

  // Passages 1 and 4 are two moments of the same video. It is ONE source: one
  // row, one numeral — however many of its passages the answer leaned on.
  it("lists a video cited twice as a single source", () => {
    render(
      <Panel state={state({ text: "Early on[1], and later[4]; also[3]." })} />,
    );
    const list = document.querySelector(".answer-sources") as HTMLElement;
    expect(list.querySelectorAll(".srcrow")).toHaveLength(2);
    expect(within(list).getAllByText("Why Athletes Cramp")).toHaveLength(1);
  });

  // The channel name is a SIBLING of the moment button: clicking it must not
  // also open the video.
  it("navigates to the channel from a source row without opening the video", () => {
    const onOpen = vi.fn();
    const onOpenVideo = vi.fn();
    const onOpenChannel = vi.fn();
    render(
      <Panel
        state={state({ text: "One[1]." })}
        onOpen={onOpen}
        onOpenVideo={onOpenVideo}
        onOpenChannel={onOpenChannel}
      />,
    );
    const line = document.querySelector(
      ".answer-sources .srcline",
    ) as HTMLElement;
    fireEvent.click(
      within(line).getByRole("button", { name: "Peter Attia MD" }),
    );
    expect(onOpenChannel).toHaveBeenCalledWith("c1");
    expect(onOpen).not.toHaveBeenCalled();
    expect(onOpenVideo).not.toHaveBeenCalled();
  });

  it("reports a failed answer without listing uncited passages", () => {
    render(<Panel state={state({ text: "", failed: true })} />);
    expect(screen.getByText(/Couldn't write an answer/)).toBeInTheDocument();
    expect(document.querySelectorAll(".srcrow")).toHaveLength(0);
  });

  // The reported bug: the model bolds a video title and the reader sees the
  // asterisks.
  it("renders leaked markdown as elements, not syntax", () => {
    render(
      <Panel
        state={state({
          text: 'The **"Why Athletes Cramp"** talk runs `npm test`.\n## Next\nMore.',
        })}
      />,
    );
    const body = document.querySelector(".answer-body")!;
    expect(body.querySelector("strong:not(.answer-lead)")?.textContent).toBe(
      '"Why Athletes Cramp"',
    );
    expect(body.querySelector("code")?.textContent).toBe("npm test");
    expect(body.textContent).not.toContain("*");
    expect(body.textContent).not.toContain("`");
    expect(body.textContent).not.toContain("#");
  });
});

// The scope row: the only thing on the page that can tell a reader their search
// was narrowed. The prose reads perfectly either way, so silence here is the
// failure mode the row exists to prevent.
describe("AnswerPanel scope", () => {
  it("strikes a constraint that was relaxed, and does not show it as applied", () => {
    render(
      <Panel
        state={state({
          text: "Here is the rest[1].",
          filters: ["unwatched"],
          relaxed: ["unwatched"],
        })}
      />,
    );
    const chips = document.querySelectorAll(".answer-scope .chip");
    expect(chips).toHaveLength(1);
    expect(chips[0]).toHaveTextContent("unwatched");
    expect(chips[0].className).toContain("dropped");
  });
});

describe("AnswerPanel counts", () => {
  it("states the count, the channels and the runtime", () => {
    render(
      <Panel
        state={state({
          text: "Three of them[1].",
          counts: { videos: 3, duration_seconds: 5400, channels: 2 },
        })}
      />,
    );
    const count = document.querySelector(".answer-count")!;
    expect(count.textContent).toContain("3 videos");
    expect(count.textContent).toContain("across 2 channels");
    expect(count.textContent).toContain("1:30:00");
  });
});

describe("AnswerPanel trace", () => {
  const stages = [
    { key: "understand", ms: 1200, tool: "glm-5.3-flash", kind: "model" },
    { key: "keyword", ms: 40, tool: "sqlite FTS5", kind: "local" },
    { key: "merge", ms: 8, kind: "code" },
    { key: "answer", ms: 4800, tool: "glm-5.3-flash", kind: "model" },
  ];

  it("opens on click and closes again", () => {
    render(<Panel state={state({ text: "Yes[1].", trace: stages })} />);
    const toggle = screen.getByRole("button", {
      name: /how this was answered/i,
    });
    expect(document.querySelector(".trace-body")).toBeNull();

    fireEvent.click(toggle);
    expect(document.querySelectorAll(".trace-row")).toHaveLength(4);

    fireEvent.click(toggle);
    expect(document.querySelector(".trace-body")).toBeNull();
  });

  // formatDuration would render every one of these as "0:00" — it takes seconds
  // and prints clock time. A trace of "0:00" rows says nothing.
  it("renders durations as step times, not clock times", () => {
    render(<Panel state={state({ text: "Yes[1].", trace: stages })} />);
    fireEvent.click(
      screen.getByRole("button", { name: /how this was answered/i }),
    );
    const times = [...document.querySelectorAll(".trace-ms")].map(
      (n) => n.textContent,
    );
    expect(times).toEqual(["1.2s", "40ms", "8ms", "4.8s"]);
  });
});
