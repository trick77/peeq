import { useState } from "react";
import { describe, it, expect, vi, beforeEach } from "vitest";
import { render, screen, fireEvent, waitFor } from "@testing-library/react";
import "@testing-library/jest-dom/vitest";
import { Search } from "./Search";
import { useSearchState } from "../searchState";
import { HIGHLIGHT_END, HIGHLIGHT_START } from "../highlight";

vi.mock("../api/search", () => ({
  searchVideos: vi.fn(),
}));
vi.mock("../api/answer", () => ({
  streamAnswer: vi.fn(),
}));

import { searchVideos } from "../api/search";
import type { AnswerEvent } from "../api/answer";
import { streamAnswer } from "../api/answer";

const mockedSearchVideos = vi.mocked(searchVideos);
const mockedStreamAnswer = vi.mocked(streamAnswer);

// Harness is what App does: it owns the engine (useSearchState) and renders the
// view against it. Composing them here rather than faking the hook is what makes
// the persistence test below mean anything — leaving has to unmount Search while
// the state it was rendering stays alive.
function Harness({
  onOpen = vi.fn(),
  onOpenVideo = vi.fn(),
  onOpenChannel = vi.fn(),
}: {
  onOpen?: (id: string, s: number) => void;
  onOpenVideo?: (id: string) => void;
  onOpenChannel?: (id: string) => void;
}) {
  const search = useSearchState();
  const [away, setAway] = useState(false);
  return (
    <>
      {/* Stands in for navigating to a video and back. */}
      <button type="button" onClick={() => setAway((v) => !v)}>
        {away ? "return" : "leave"}
      </button>
      {away ? (
        <p>somewhere else</p>
      ) : (
        <Search
          search={search}
          onOpen={onOpen}
          onOpenVideo={onOpenVideo}
          onOpenChannel={onOpenChannel}
        />
      )}
    </>
  );
}

// The query box is matched by role rather than by placeholder text: the
// placeholder is mode-dependent copy now, and these tests should not break
// every time it is reworded.
const box = () => screen.getByRole("textbox");

function toFind() {
  fireEvent.click(screen.getByRole("button", { name: "Find" }));
}

function submit(q: string) {
  fireEvent.change(box(), { target: { value: q } });
  fireEvent.submit(screen.getByRole("search"));
}

function result(over: Partial<{ kind: string; snippet: string }> = {}) {
  return [
    {
      video: { id: "v1", title: "iPhone 27 review" } as never,
      matches: [
        {
          start_seconds: 560,
          snippet: over.snippet ?? "the new iPhone",
          distance: 0.1,
          kind: over.kind ?? "transcript",
        },
      ],
    },
  ];
}

describe("Search", () => {
  beforeEach(() => {
    mockedSearchVideos.mockReset();
    mockedStreamAnswer.mockReset();
    // Default: a stream that never emits, so Find-mode tests are unaffected.
    mockedStreamAnswer.mockReturnValue(new Promise(() => {}));
  });

  it("shows results and navigates to a moment", async () => {
    mockedSearchVideos.mockResolvedValue(result());
    const onOpen = vi.fn();
    render(<Harness onOpen={onOpen} />);

    toFind();
    submit("iphone");

    expect(await screen.findByText("iPhone 27 review")).toBeInTheDocument();
    fireEvent.click(screen.getByText(/the new iPhone/));
    expect(onOpen).toHaveBeenCalledWith("v1", 560);
  });

  it("marks the matched terms inside a snippet", async () => {
    mockedSearchVideos.mockResolvedValue(
      result({
        snippet: `…replace the ${HIGHLIGHT_START}electrolytes${HIGHLIGHT_END} you lose…`,
      }),
    );
    const { container } = render(<Harness onOpen={vi.fn()} />);
    toFind();
    submit("electrolytes");

    await screen.findByText("iPhone 27 review");
    const mark = container.querySelector("mark");
    expect(mark).toBeInTheDocument();
    expect(mark).toHaveTextContent("electrolytes");
    // The delimiters themselves must never reach the DOM.
    expect(container.textContent).not.toContain(HIGHLIGHT_START);
    expect(container.textContent).not.toContain(HIGHLIGHT_END);
  });

  // Ask makes ONE request. Its moments are the ones the answer cited, which
  // the answer stream already carries, so a second /api/search would spend
  // another embedding call to build a list this view no longer shows.
  it("lands on ask and spends a single request on it", async () => {
    mockedSearchVideos.mockResolvedValue([]);
    render(<Harness onOpen={vi.fn()} />);
    expect(screen.getByRole("button", { name: "Ask" })).toHaveAttribute(
      "aria-pressed",
      "true",
    );
    submit("battery life");
    await waitFor(() => expect(mockedStreamAnswer).toHaveBeenCalled());
    expect(mockedSearchVideos).not.toHaveBeenCalled();
  });

  it("searches with find once find is selected", async () => {
    mockedSearchVideos.mockResolvedValue([]);
    render(<Harness onOpen={vi.fn()} />);
    toFind();
    submit("battery life");
    await waitFor(() =>
      expect(mockedSearchVideos).toHaveBeenCalledWith("battery life", "find"),
    );
  });

  // Find and Ask are tabs, not two settings of one box. Each keeps its own
  // text, so switching cannot reinterpret the other tab's query — and in
  // particular cannot spend a model call on words typed for a keyword search.
  it("keeps a separate query per mode and does not search on a switch", async () => {
    mockedSearchVideos.mockResolvedValue([]);
    render(<Harness onOpen={vi.fn()} />);

    fireEvent.change(box(), { target: { value: "a whole question?" } });
    toFind();
    expect(box()).toHaveValue("");
    expect(mockedSearchVideos).not.toHaveBeenCalled();

    fireEvent.change(box(), { target: { value: "keyword terms" } });
    fireEvent.click(screen.getByRole("button", { name: "Ask" }));
    expect(box()).toHaveValue("a whole question?");
    expect(mockedSearchVideos).not.toHaveBeenCalled();

    toFind();
    expect(box()).toHaveValue("keyword terms");
  });

  it("clears stale results when a later search fails", async () => {
    mockedSearchVideos.mockResolvedValueOnce(result());
    render(<Harness onOpen={vi.fn()} />);
    toFind();
    submit("iphone");
    expect(await screen.findByText("iPhone 27 review")).toBeInTheDocument();

    mockedSearchVideos.mockRejectedValueOnce(new Error("search backend down"));
    submit("battery");

    expect(await screen.findByText(/search backend down/i)).toBeInTheDocument();
    expect(screen.queryByText("iPhone 27 review")).not.toBeInTheDocument();
  });

  // The reason the engine lives above the view: opening one of the videos a
  // search found used to throw the search away, and finding four promising
  // results and watching two of them is the normal way to use this page.
  it("keeps the query and the results after leaving the view and coming back", async () => {
    mockedSearchVideos.mockResolvedValue(result());
    render(<Harness />);
    toFind();
    submit("iphone");
    expect(await screen.findByText("iPhone 27 review")).toBeInTheDocument();

    fireEvent.click(screen.getByRole("button", { name: "leave" }));
    expect(screen.queryByText("iPhone 27 review")).not.toBeInTheDocument();

    fireEvent.click(screen.getByRole("button", { name: "return" }));
    expect(screen.getByText("iPhone 27 review")).toBeInTheDocument();
    expect(box()).toHaveValue("iphone");
    // Coming back re-renders what was already fetched; it does not re-fetch.
    expect(mockedSearchVideos).toHaveBeenCalledTimes(1);
  });

  it("puts the whole search away with Clear results", async () => {
    mockedSearchVideos.mockResolvedValue(result());
    render(<Harness />);
    toFind();
    submit("iphone");
    expect(await screen.findByText("iPhone 27 review")).toBeInTheDocument();

    fireEvent.click(screen.getByRole("button", { name: "Clear results" }));

    expect(screen.queryByText("iPhone 27 review")).not.toBeInTheDocument();
    expect(screen.queryByText("Matches")).not.toBeInTheDocument();
    expect(
      screen.queryByRole("button", { name: "Clear results" }),
    ).not.toBeInTheDocument();
  });
});

describe("Search — the Ask answer", () => {
  beforeEach(() => {
    mockedSearchVideos.mockReset();
    mockedStreamAnswer.mockReset();
  });

  function toAsk() {
    fireEvent.click(screen.getByRole("button", { name: "Ask" }));
  }

  // The evidence Ask renders: two retrieved passages from two videos. What the
  // answer cites out of these is what the page shows.
  const askSources = [
    {
      n: 1,
      video_id: "v1",
      title: "Why Athletes Cramp",
      start_seconds: 872,
      kind: "transcript",
      snippet: "the electrolytes you replace",
    },
    {
      n: 2,
      video_id: "v2",
      title: "Hydration Protocols",
      start_seconds: 60,
      kind: "transcript",
      snippet: "how much sodium to drink",
    },
  ];
  const askVideos = [
    {
      id: "v1",
      title: "Why Athletes Cramp",
      channel_id: "c1",
      channel_name: "Attia",
      duration_seconds: 3600,
      has_thumbnail: true,
      status: "downloaded",
    },
    {
      id: "v2",
      title: "Hydration Protocols",
      channel_id: "c2",
      channel_name: "Huberman",
      duration_seconds: 1800,
      has_thumbnail: true,
      status: "downloaded",
    },
  ];

  it("holds the moments and the sources until the answer settles", async () => {
    let emit: ((e: AnswerEvent) => void) | null = null;
    mockedStreamAnswer.mockImplementation(
      (_q, onEvent) =>
        new Promise(() => {
          emit = onEvent;
        }),
    );
    render(<Harness onOpen={vi.fn()} />);
    submit("electrolytes");

    await screen.findByText(/Understanding your question/);
    emit!({
      type: "sources",
      sources: askSources,
      videos: askVideos,
      coverage: [],
    });
    emit!({ type: "token", text: "Yes — Attia covers it[1]." });

    // Mid-stream: the answer text is there, its evidence is not.
    await waitFor(() =>
      expect(document.querySelector(".answer-body")?.textContent).toContain(
        "Yes —",
      ),
    );
    expect(screen.queryByText("Why Athletes Cramp")).not.toBeInTheDocument();
    expect(document.querySelector(".answer-sources")).toBeNull();

    emit!({ type: "done" });
    // The title now appears twice — once as a source row, once as a card.
    expect(await screen.findAllByText("Why Athletes Cramp")).toHaveLength(2);
    expect(document.querySelector(".answer-sources")).not.toBeNull();
  });

  // Retrieval reaches far more videos than a six-sentence answer can cite, and
  // the citation list alone made Ask look like it knew less than the search box
  // beside it.
  describe("also in your library", () => {
    const uncited = {
      id: "v9",
      title: "Cramp Myths, Debunked",
      channel_id: "c9",
      channel_name: "Dr. Becky",
      duration_seconds: 900,
      has_thumbnail: true,
      status: "downloaded",
    };

    // Emits a whole settled answer that cites v1 only, with `coverage` on it.
    function answerWith(coverage: object[], text = "Attia covers it[1].") {
      mockedStreamAnswer.mockImplementation(async (_q, onEvent) => {
        onEvent({
          type: "sources",
          sources: askSources,
          videos: askVideos,
          coverage: coverage as never,
        });
        if (text) onEvent({ type: "token", text });
        onEvent({ type: "done" });
      });
    }

    it("shows what retrieval found and the answer did not cite", async () => {
      answerWith([...askVideos, uncited]);
      render(<Harness onOpen={vi.fn()} />);
      submit("electrolytes");

      expect(
        await screen.findByText("Also in your library"),
      ).toBeInTheDocument();
      // The answer cited [1] only, so v2 is retrieved-but-uncited too and joins
      // the fourth video down here.
      const tier = document.querySelectorAll(".result.compact");
      expect(tier).toHaveLength(2);
      const titles = [...tier].map(
        (c) => c.querySelector(".rtitle")!.textContent,
      );
      expect(titles).toEqual(["Hydration Protocols", "Cramp Myths, Debunked"]);
      // v1 WAS cited, so it is a full card above and must not repeat down here.
      expect(titles).not.toContain("Why Athletes Cramp");
    });

    // It opens the video rather than seeking. A retrieved chunk does sit behind
    // each card, but the model never vouched for it, so a timestamp would assert
    // more than is known.
    it("opens the video without seeking", async () => {
      const onOpenVideo = vi.fn();
      const onOpen = vi.fn();
      answerWith([...askVideos, uncited]);
      render(<Harness onOpen={onOpen} onOpenVideo={onOpenVideo} />);
      submit("electrolytes");

      fireEvent.click(await screen.findByText("Cramp Myths, Debunked"));
      expect(onOpenVideo).toHaveBeenCalledWith("v9");
      expect(onOpen).not.toHaveBeenCalled();
    });
  });

  it("streams tokens into the panel and links a citation", async () => {
    mockedStreamAnswer.mockImplementation(async (_q, onEvent) => {
      onEvent({
        type: "sources",
        sources: askSources,
        videos: askVideos,
        coverage: [],
      });
      onEvent({ type: "token", text: "Yes — Attia covers it[1]." });
      onEvent({ type: "done" });
    });
    const onOpen = vi.fn();
    render(<Harness onOpen={onOpen} />);
    toAsk();
    submit("electrolytes");

    const cite = await screen.findByRole("button", {
      name: /Source 1: Why Athletes Cramp/,
    });
    fireEvent.click(cite);
    expect(onOpen).toHaveBeenCalledWith("v1", 872);
  });

  // The reported bug: retrieval hands the model twelve passages, it uses six,
  // and the page listed all twelve — videos that never mentioned the topic,
  // under an answer whose first citation was [2].
  it("shows only the moments the answer cited", async () => {
    mockedStreamAnswer.mockImplementation(async (_q, onEvent) => {
      onEvent({
        type: "sources",
        sources: askSources,
        videos: askVideos,
        coverage: [],
      });
      onEvent({ type: "token", text: "Attia covers it[1]." });
      onEvent({ type: "done" });
    });
    render(<Harness onOpen={vi.fn()} />);
    submit("electrolytes");

    await screen.findAllByText("Why Athletes Cramp");
    expect(screen.queryByText("Hydration Protocols")).not.toBeInTheDocument();
    expect(screen.getByText(/1 video/)).toBeInTheDocument();
  });

  // Leaving Ask mid-generation does not throw the answer away. The model call
  // is already paid for, so it runs to completion and is there when the reader
  // comes back.
  it("finishes an answer the reader left mid-generation", async () => {
    let emit: (e: AnswerEvent) => void = () => {};
    let finish: () => void = () => {};
    mockedStreamAnswer.mockImplementation(
      (_q, onEvent) =>
        new Promise((resolve) => {
          emit = onEvent;
          finish = resolve;
          onEvent({
            type: "sources",
            sources: askSources,
            videos: askVideos,
            coverage: [],
          });
        }),
    );
    mockedSearchVideos.mockResolvedValue([]);
    render(<Harness onOpen={vi.fn()} />);
    submit("electrolytes");
    await screen.findByText(/Thinking about \d+ videos?/);

    // Off to a video and back, which unmounts the view entirely.
    fireEvent.click(screen.getByRole("button", { name: "leave" }));
    expect(screen.getByText("somewhere else")).toBeInTheDocument();

    // The stream was not aborted, so it keeps arriving while nobody is looking.
    emit({ type: "token", text: "Yes, twice[1]." });
    emit({ type: "done" });
    finish();

    fireEvent.click(screen.getByRole("button", { name: "return" }));
    await waitFor(() =>
      expect(document.querySelector(".answer-body")?.textContent).toContain(
        "Yes, twice",
      ),
    );
    expect(
      screen.queryByText(/Understanding your question/),
    ).not.toBeInTheDocument();
  });

  // A failed answer has cited nothing, so there is nothing to stand behind. The
  // page says the answer failed and stops there rather than falling back to the
  // whole retrieved set.
  it("shows no moments when the stream fails outright", async () => {
    mockedStreamAnswer.mockRejectedValue(new Error("stream failed: 503"));
    render(<Harness onOpen={vi.fn()} />);
    toAsk();
    submit("electrolytes");

    await waitFor(() =>
      expect(
        screen.queryByText(/Understanding your question/),
      ).not.toBeInTheDocument(),
    );
    expect(screen.queryByText("Matches")).not.toBeInTheDocument();
    // ...and it does not go quiet either: nothing else on the page would
    // report this.
    expect(await screen.findByText(/stream failed: 503/)).toBeInTheDocument();
  });
});

// The trace frame arrives LAST — after the answer, just before `done` — so it
// is the one piece of answer state that has to survive the rebuild in
// runAnswer's .finally(). A field threaded into only the handler's setAnswer is
// dropped at the exact moment the panel starts rendering it.
describe("the answer trace surviving settle", () => {
  it("is still there once the stream has finished", async () => {
    mockedStreamAnswer.mockImplementation(async (_q, onEvent) => {
      onEvent({
        type: "sources",
        sources: [
          {
            n: 1,
            video_id: "v1",
            title: "Why Athletes Cramp",
            start_seconds: 872,
            kind: "transcript",
            snippet: "the electrolytes you replace",
          },
        ],
        videos: [],
        coverage: [],
      });
      onEvent({ type: "token", text: "Attia covers it[1]." });
      onEvent({
        type: "trace",
        stages: [
          { key: "understand", ms: 1200, tool: "glm-5.3-flash", kind: "model" },
          { key: "answer", ms: 4800, tool: "glm-5.3-flash", kind: "model" },
        ],
      });
      onEvent({ type: "done" });
    });

    render(<Harness onOpen={vi.fn()} />);
    submit("electrolytes");

    const toggle = await screen.findByRole("button", {
      name: /how this was answered/i,
    });
    fireEvent.click(toggle);
    expect(document.querySelectorAll(".trace-row")).toHaveLength(2);
  });
});
