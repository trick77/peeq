import { describe, it, expect, vi, beforeEach, afterEach } from "vitest";
import { render, screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { TranscriptCard } from "./TranscriptCard";

const VTT =
  "WEBVTT\n\n" +
  "00:00:05.000 --> 00:00:07.000\nFuse plugs are meant to wash away.\n\n" +
  "00:01:12.000 --> 00:01:15.000\nTeton emptied in six hours.\n";

async function open() {
  await userEvent.click(screen.getByRole("button", { name: /Transcript/ }));
  await screen.findByText(/Fuse plugs/);
}

describe("TranscriptCard", () => {
  beforeEach(() => {
    vi.stubGlobal(
      "fetch",
      vi.fn().mockResolvedValue({ ok: true, text: async () => VTT }),
    );
  });
  afterEach(() => {
    vi.unstubAllGlobals();
  });

  // Nothing is fetched until the panel is opened: a transcript is a file the
  // page does not otherwise need, on every video page in the app.
  it("loads nothing until it is opened", async () => {
    render(
      <TranscriptCard vttUrl="/api/videos/v1/subtitles" filenameBase="v" />,
    );
    expect(fetch).not.toHaveBeenCalled();
    await open();
    expect(fetch).toHaveBeenCalledWith("/api/videos/v1/subtitles");
  });

  // The .vtt is named from the title alone — never the video id or a share
  // token.
  it("names the .vtt download from the title", async () => {
    render(
      <TranscriptCard
        vttUrl="/api/videos/v1/subtitles"
        filenameBase="my_video"
      />,
    );
    await open();
    const vtt = screen.getByRole("link", { name: /\.vtt/ });
    expect(vtt.getAttribute("href")).toBe("/api/videos/v1/subtitles");
    expect(vtt.getAttribute("download")).toBe("my_video.vtt");
  });

  it("puts the de-duplicated text on the clipboard", async () => {
    const writeText = vi.fn().mockResolvedValue(undefined);
    vi.stubGlobal("navigator", { ...navigator, clipboard: { writeText } });

    render(
      <TranscriptCard vttUrl="/api/videos/v1/subtitles" filenameBase="v" />,
    );
    await open();
    await userEvent.click(screen.getByRole("button", { name: /Copy text/ }));

    expect(writeText).toHaveBeenCalledWith(
      "Fuse plugs are meant to wash away.\nTeton emptied in six hours.",
    );
  });

  // Reading is not jumping: clicking the line used to move the video.
  it("seeks from the timestamp, not from the words", async () => {
    const seek = vi.fn();
    render(
      <TranscriptCard
        vttUrl="/api/videos/v1/subtitles"
        filenameBase="v"
        seek={seek}
      />,
    );
    await open();
    await userEvent.click(screen.getByText(/Fuse plugs/));
    expect(seek).not.toHaveBeenCalled();

    await userEvent.click(
      screen.getByRole("button", { name: /Play from 0:05/ }),
    );
    expect(seek).toHaveBeenCalledWith(5);
  });

  // The counter used to read matching lines over TOTAL lines ("1 / 5413").
  it("counts and steps through find matches, wrapping", async () => {
    render(
      <TranscriptCard
        vttUrl="/api/videos/v1/subtitles"
        filenameBase="v"
        seek={vi.fn()}
      />,
    );
    await open();
    await userEvent.type(
      screen.getByPlaceholderText(/Find in transcript/),
      "e",
    );
    expect(screen.getByText("1 / 2")).toBeInTheDocument();

    await userEvent.click(screen.getByRole("button", { name: "Next match" }));
    expect(screen.getByText("2 / 2")).toBeInTheDocument();
    await userEvent.click(screen.getByRole("button", { name: "Next match" }));
    expect(screen.getByText("1 / 2")).toBeInTheDocument();
  });

  // The share page keeps this component mounted across a token change, so a
  // cached transcript must never outlive the URL it came from.
  it("drops a loaded transcript when the URL changes", async () => {
    const { rerender } = render(
      <TranscriptCard vttUrl="/api/s/tokenA/subtitles" filenameBase="v" />,
    );
    await open();

    vi.mocked(fetch).mockResolvedValue({
      ok: true,
      text: async () =>
        "WEBVTT\n\n00:00:01.000 --> 00:00:02.000\nA different video entirely.\n",
    } as Response);
    rerender(
      <TranscriptCard vttUrl="/api/s/tokenB/subtitles" filenameBase="v" />,
    );

    await waitFor(() =>
      expect(screen.queryByText(/Fuse plugs/)).not.toBeInTheDocument(),
    );
    expect(await screen.findByText(/A different video entirely/)).toBeTruthy();
  });

  it("says so when the transcript cannot be loaded", async () => {
    vi.mocked(fetch).mockResolvedValue({ ok: false } as Response);
    render(
      <TranscriptCard vttUrl="/api/videos/v1/subtitles" filenameBase="v" />,
    );
    await userEvent.click(screen.getByRole("button", { name: /Transcript/ }));
    expect(await screen.findByText("Failed to load transcript.")).toBeTruthy();
  });
});
