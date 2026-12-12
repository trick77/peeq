import { describe, it, expect, vi, beforeEach } from "vitest";
import { render, screen, fireEvent, waitFor } from "@testing-library/react";
import { Share } from "./Share";
import type { PublicVideo } from "../api/share";

// A UTC expiry `days` from now, in the backend's 'YYYY-MM-DD HH:MM:SS' shape.
function expiryIn(days: number): string {
  return new Date(Date.now() + days * 86_400_000)
    .toISOString()
    .slice(0, 19)
    .replace("T", " ");
}

const mockVideo: PublicVideo = {
  title: "How the CIA writes a threat assessment",
  channel_name: "Lex Clips",
  duration_seconds: 2467,
  summary: "A former analyst walks through finished intelligence.",
  summary_status: "done",
  chapters: [],
  key_points: [{ ts: 191, text: "Why confidence is a discipline." }],
  has_thumbnail: false,
  has_subtitles: false,
  audio_language: "en",
  expires_at: "",
};

vi.mock("../api/share", () => ({
  getSharedVideo: vi.fn(),
  shareStreamUrl: (t: string) => `/api/s/${t}/stream`,
  shareThumbnailUrl: (t: string) => `/api/s/${t}/thumbnail`,
  shareSubtitlesUrl: (t: string) => `/api/s/${t}/subtitles`,
}));

import { getSharedVideo } from "../api/share";

beforeEach(() => {
  vi.clearAllMocks();
});

describe("Share (public page)", () => {
  it("renders the video, summary and highlights for a live link", async () => {
    vi.mocked(getSharedVideo).mockResolvedValue(mockVideo);
    render(<Share token="3xK9raPb" />);

    expect(
      await screen.findByRole("heading", {
        name: /how the cia writes a threat assessment/i,
      }),
    ).toBeInTheDocument();
    expect(screen.getByText("Lex Clips")).toBeInTheDocument();
    expect(screen.getByText(/former analyst/i)).toBeInTheDocument();
    expect(
      screen.getByText(/why confidence is a discipline/i),
    ).toBeInTheDocument();
    // The recipient can save the captions (see the transcript tests below), but
    // never the video itself: no ?download=1 link, nothing that turns the media
    // file into a file. That half of "stream-only" still holds.
    for (const a of document.querySelectorAll("a[href]")) {
      expect(a.getAttribute("href")).not.toMatch(/download=1/);
    }
  });

  it("seeks the player when a highlight is clicked, and shows the expiry footer", async () => {
    vi.mocked(getSharedVideo).mockResolvedValue({
      ...mockVideo,
      has_thumbnail: true,
      has_subtitles: true,
      expires_at: expiryIn(6),
    });
    render(<Share token="3xK9raPb" />);

    // Footer reflects the future expiry.
    expect(
      await screen.findByText(/this link expires in 6 days/i),
    ).toBeInTheDocument();

    // Clicking a highlight seeks the <video> element to its timestamp.
    const seekSpy = vi
      .spyOn(window.HTMLMediaElement.prototype, "play")
      .mockResolvedValue(undefined);
    const highlight = screen.getByRole("button", {
      name: /why confidence is a discipline/i,
    });
    fireEvent.click(highlight);
    expect(seekSpy).toHaveBeenCalled();
  });

  it("shows the expired dead-end when the link is not active (404)", async () => {
    vi.mocked(getSharedVideo).mockRejectedValue(new Error("not found"));
    render(<Share token="dead" />);

    expect(
      await screen.findByRole("heading", { name: /this link has expired/i }),
    ).toBeInTheDocument();
    // Nothing about the video leaks on the dead-end.
    expect(screen.queryByText("Lex Clips")).not.toBeInTheDocument();
  });

  it("shows the expired dead-end when there is no token at all", async () => {
    render(<Share token={null} />);
    expect(
      await screen.findByRole("heading", { name: /this link has expired/i }),
    ).toBeInTheDocument();
    expect(getSharedVideo).not.toHaveBeenCalled();
  });

  // Same workaround the Player carries: iPadOS 27 (public beta 1) Safari
  // refuses to load the media at all when a <track> child is present during
  // resource selection, leaving the page on the poster. See
  // tubearchivist/tubearchivist#1196.
  it("mounts the subtitle track only after loadedmetadata", async () => {
    vi.mocked(getSharedVideo).mockResolvedValue({
      ...mockVideo,
      has_subtitles: true,
    });
    render(<Share token="3xK9raPb" />);

    await screen.findByRole("heading", {
      name: /how the cia writes a threat assessment/i,
    });
    expect(document.querySelector("video track")).toBeNull();

    fireEvent.loadedMetadata(
      document.querySelector("video") as HTMLVideoElement,
    );
    await waitFor(() =>
      expect(document.querySelector("video track")).not.toBeNull(),
    );
    expect(document.querySelector("video track")).toHaveAttribute(
      "src",
      "/api/s/3xK9raPb/subtitles",
    );
  });
});

// The shared player skips exactly what the owner's player skips. A recipient has
// no account and no settings, so unless the segments ride along on the public
// payload there is no way to skip an ad on a shared video at all.
describe("Share SponsorBlock", () => {
  it("plays through a marked segment and skips only the ad", async () => {
    vi.mocked(getSharedVideo).mockResolvedValue({
      ...mockVideo,
      duration_seconds: 100,
      sponsorblock_segments: [
        { category: "intro", start_time: 0, end_time: 8 },
        { category: "sponsor", start_time: 10, end_time: 25 },
      ],
    });
    render(<Share token="3xK9raPb" />);
    const videoEl = await waitFor(() => {
      const el = document.querySelector("video");
      if (!el) throw new Error("video element not mounted yet");
      return el;
    });
    Object.defineProperty(videoEl, "currentTime", { value: 3, writable: true });
    fireEvent.timeUpdate(videoEl);
    // Inside the intro and untouched: cutting it would remove video unasked.
    expect(videoEl.currentTime).toBe(3);

    videoEl.currentTime = 11;
    fireEvent.timeUpdate(videoEl);
    expect(videoEl.currentTime).toBe(25);
    expect(await screen.findByText(/Skipped ad/)).toBeInTheDocument();
  });
});

describe("Share transcript panel", () => {
  const VTT = [
    "WEBVTT",
    "",
    "00:00:12.000 --> 00:00:15.000",
    "Confidence is a discipline, not a feeling.",
    "",
    "00:01:04.000 --> 00:01:07.000",
    "Sourcing is what separates the two.",
    "",
  ].join("\n");

  function renderWithCaptions() {
    vi.mocked(getSharedVideo).mockResolvedValue({
      ...mockVideo,
      has_subtitles: true,
    });
    return render(<Share token="3xK9raPb" />);
  }

  beforeEach(() => {
    vi.stubGlobal(
      "fetch",
      vi.fn().mockResolvedValue({ ok: true, text: async () => VTT }),
    );
  });

  it("fetches the token-gated VTT on first expand and renders click-to-seek cues", async () => {
    renderWithCaptions();

    // Collapsed: nothing fetched yet.
    fireEvent.click(await screen.findByRole("button", { name: /transcript/i }));

    expect(await screen.findByText(/not a feeling/i)).toBeInTheDocument();
    // The share route, never the session-gated /api/videos/<id>/subtitles.
    expect(fetch).toHaveBeenCalledWith("/api/s/3xK9raPb/subtitles");

    const playSpy = vi
      .spyOn(window.HTMLMediaElement.prototype, "play")
      .mockResolvedValue(undefined);
    // The timestamp is the jump; the words are words. Clicking the line does
    // nothing, which is what makes the transcript readable and selectable.
    fireEvent.click(screen.getByText(/sourcing is what separates/i));
    expect(playSpy).not.toHaveBeenCalled();

    fireEvent.click(screen.getByRole("button", { name: /Play from 1:04/ }));
    expect(playSpy).toHaveBeenCalled();
  });

  it("offers caption downloads named from the title — never the id or the token", async () => {
    renderWithCaptions();
    fireEvent.click(await screen.findByRole("button", { name: /transcript/i }));
    await screen.findByText(/not a feeling/i);

    const vtt = screen.getByText(".vtt").closest("a");
    expect(vtt).toHaveAttribute("href", "/api/s/3xK9raPb/subtitles");
    const name = vtt?.getAttribute("download") ?? "";
    expect(name).toBe("How_the_CIA_writes_a_threat_assessment.vtt");
    expect(name).not.toContain("3xK9raPb");

    // Still no way to save the video file itself.
    for (const a of document.querySelectorAll("a[href]")) {
      expect(a.getAttribute("href")).not.toMatch(/download=1/);
    }
  });

  it("drops a parsed transcript when the token changes", async () => {
    const { rerender } = renderWithCaptions();
    fireEvent.click(await screen.findByRole("button", { name: /transcript/i }));
    await screen.findByText(/not a feeling/i);

    // A different link must never show the previous video's cues, collapsed or
    // not — the panel goes back to its closed, empty state.
    rerender(<Share token="someOtherToken" />);
    await waitFor(() =>
      expect(screen.queryByText(/not a feeling/i)).not.toBeInTheDocument(),
    );
  });
});
