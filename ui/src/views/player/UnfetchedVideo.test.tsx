import { describe, it, expect, vi, beforeEach } from "vitest";
import { render, screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { UnfetchedVideo } from "./UnfetchedVideo";
import type { Video } from "../../api/types";

vi.mock("../../api/pending", () => ({
  downloadPending: vi.fn(),
  ignorePending: vi.fn(),
  retryCaptions: vi.fn(),
}));

import {
  downloadPending,
  ignorePending,
  retryCaptions,
} from "../../api/pending";

function video(overrides: Partial<Video> = {}): Video {
  return {
    id: "v1",
    title: "Why this dam was built to fail on purpose",
    channel_id: "c1",
    channel_name: "Practical Engineering",
    duration_seconds: 1122,
    published_at: "2026-07-28",
    status: "new",
    summary: "First paragraph about fuse plugs.\n\nSecond paragraph.",
    summary_status: "done",
    has_subtitles: true,
    ...overrides,
  } as Video;
}

describe("UnfetchedVideo", () => {
  beforeEach(() => {
    vi.mocked(retryCaptions).mockReset();
    vi.mocked(retryCaptions).mockResolvedValue(undefined);
    vi.mocked(downloadPending).mockReset();
    vi.mocked(ignorePending).mockReset();
    vi.mocked(downloadPending).mockResolvedValue(undefined);
    vi.mocked(ignorePending).mockResolvedValue(undefined);
  });

  it("renders the summary as paragraphs and offers both decisions", async () => {
    render(<UnfetchedVideo video={video()} />);

    expect(screen.getByText("First paragraph about fuse plugs.")).toBeTruthy();
    expect(screen.getByText("Second paragraph.")).toBeTruthy();
    expect(screen.getByRole("button", { name: /Download/ })).toBeTruthy();
    expect(screen.getByRole("button", { name: /Ignore/ })).toBeTruthy();
  });

  // There is no media, so nothing on this page may imply there is. A <video>
  // element here would try to load a stream that cannot exist.
  it("renders no media element", () => {
    const { container } = render(<UnfetchedVideo video={video()} />);
    expect(container.querySelector("video")).toBeNull();
  });

  it("queues a download and says so without navigating away", async () => {
    const onQueued = vi.fn();
    render(<UnfetchedVideo video={video()} onQueued={onQueued} />);

    await userEvent.click(screen.getByRole("button", { name: /Download/ }));

    expect(downloadPending).toHaveBeenCalledWith("v1");
    expect(onQueued).toHaveBeenCalled();
    expect(await screen.findByText("Queued for download.")).toBeTruthy();
  });

  // Ignoring deletes the row and the summary server-side, so the page's subject
  // is gone: the caller has to be told to leave.
  it("tells the caller to leave after an ignore", async () => {
    const onDismissed = vi.fn();
    render(<UnfetchedVideo video={video()} onDismissed={onDismissed} />);

    await userEvent.click(screen.getByRole("button", { name: /Ignore/ }));

    expect(ignorePending).toHaveBeenCalledWith("v1");
    expect(onDismissed).toHaveBeenCalled();
  });

  // A cold link has nowhere to leave to. The page then has to say the ignore
  // happened, not sit there with both buttons dead.
  it("says an ignore happened when there is nowhere to leave to", async () => {
    render(<UnfetchedVideo video={video()} />);

    await userEvent.click(screen.getByRole("button", { name: /Ignore/ }));

    expect(ignorePending).toHaveBeenCalledWith("v1");
    expect(await screen.findByText("Removed from your inbox.")).toBeTruthy();
  });

  // Nothing else revisits a settled video, so the page is where the retry is.
  it("retries the caption fetch and then reads as waiting", async () => {
    const onPendingChanged = vi.fn();
    render(
      <UnfetchedVideo
        video={video({
          summary: "",
          summary_status: "no_transcript",
          has_subtitles: false,
        })}
        onPendingChanged={onPendingChanged}
      />,
    );

    await userEvent.click(screen.getByRole("button", { name: /Try again/ }));

    expect(retryCaptions).toHaveBeenCalledWith("v1");
    expect(await screen.findByText(/Waiting for YouTube/)).toBeTruthy();
    expect(screen.queryByRole("button", { name: /Try again/ })).toBeNull();
    expect(onPendingChanged).toHaveBeenCalled();
  });

  it("says so when the retry is refused, and stays retryable", async () => {
    vi.mocked(retryCaptions).mockRejectedValue(
      new Error("captions cannot be retried for this video"),
    );
    render(
      <UnfetchedVideo
        video={video({
          summary: "",
          summary_status: "no_transcript",
          has_subtitles: false,
        })}
      />,
    );

    await userEvent.click(screen.getByRole("button", { name: /Try again/ }));

    expect(await screen.findByText(/cannot be retried/)).toBeTruthy();
    expect(screen.getByRole("button", { name: /Try again/ })).toBeEnabled();
  });

  it("navigates to the channel when onOpenChannel is provided", async () => {
    const onOpenChannel = vi.fn();
    render(<UnfetchedVideo video={video()} onOpenChannel={onOpenChannel} />);

    await userEvent.click(
      screen.getByRole("button", { name: "Practical Engineering" }),
    );

    expect(onOpenChannel).toHaveBeenCalledWith("c1");
  });
});

// The stepper is what makes reading a backlog bearable: open, read, decide,
// next, without returning to the grid between each one.
describe("UnfetchedVideo stepper", () => {
  beforeEach(() => {
    vi.mocked(downloadPending).mockReset();
    vi.mocked(ignorePending).mockReset();
    vi.mocked(downloadPending).mockResolvedValue(undefined);
    vi.mocked(ignorePending).mockResolvedValue(undefined);
  });

  const order = ["a1", "v1", "z9"];

  it("shows the position and steps both ways", async () => {
    const onOpenInboxVideo = vi.fn();
    render(
      <UnfetchedVideo
        video={video()}
        inboxOrder={order}
        onOpenInboxVideo={onOpenInboxVideo}
      />,
    );

    expect(screen.getByText("2 of 3")).toBeTruthy();

    await userEvent.click(screen.getByRole("button", { name: /Prev/ }));
    expect(onOpenInboxVideo).toHaveBeenLastCalledWith("a1");

    await userEvent.click(screen.getByRole("button", { name: /Next/ }));
    expect(onOpenInboxVideo).toHaveBeenLastCalledWith("z9");
  });

  // Deciding moves you on — that is the point of opening these one after
  // another. Going back to the grid after every decision is precisely the round
  // trip the stepper exists to avoid.
  it("advances to the next video after a decision", async () => {
    const onOpenInboxVideo = vi.fn();
    const onDismissed = vi.fn();
    render(
      <UnfetchedVideo
        video={video()}
        inboxOrder={order}
        onOpenInboxVideo={onOpenInboxVideo}
        onDismissed={onDismissed}
      />,
    );

    await userEvent.click(screen.getByRole("button", { name: /Download/ }));

    expect(downloadPending).toHaveBeenCalledWith("v1");
    expect(onOpenInboxVideo).toHaveBeenCalledWith("z9");
    expect(onDismissed).not.toHaveBeenCalled();
  });

  // The last video has nowhere to advance to, so an ignore has to leave: its
  // row and summary are deleted server-side, and the page's subject is gone.
  it("leaves when the last video is ignored", async () => {
    const onDismissed = vi.fn();
    render(
      <UnfetchedVideo
        video={video({ id: "z9" })}
        inboxOrder={order}
        onOpenInboxVideo={vi.fn()}
        onDismissed={onDismissed}
      />,
    );

    await userEvent.click(screen.getByRole("button", { name: /Ignore/ }));

    expect(ignorePending).toHaveBeenCalledWith("z9");
    expect(onDismissed).toHaveBeenCalled();
  });
});
