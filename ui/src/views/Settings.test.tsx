import { loadSettings, resetSettingsStoreForTests } from "../settingsStore";
import { describe, it, expect, vi, beforeEach } from "vitest";
import {
  render,
  screen,
  waitFor,
  fireEvent,
  within,
} from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { Settings } from "./Settings";
import type { Settings as SettingsType } from "../api/types";

const baseSettings: SettingsType = {
  cookie_status: "valid",
  cookie_updated_at: "2026-07-18T10:00:00Z",
  format_preset: "apple-1080p",
  format_custom: "",
  limit_rate: "4.5M",
  throttle_base_seconds: 20,
  retention_days: 14,
  min_free_gb: 5,
  min_video_duration_seconds: 60,
  subtitles_default: false,
  direct_stream_enabled: false,
  ytdlp_ip_family: "",
  ytdlp_version: "2026.01.01",
  youtube_paused: false,
  youtube_pause_reason: "",
};

vi.mock("../api/settings", () => ({
  getSettings: vi.fn(),
  updateSettings: vi.fn(),
  putCookie: vi.fn(),
  getAPITokenStatus: vi.fn(),
  createAPIToken: vi.fn(),
}));
vi.mock("../api/ytdlp", () => ({
  getYtdlpVersion: vi.fn(),
  updateYtdlp: vi.fn(),
}));
vi.mock("../api/downloads", () => ({
  pauseYoutube: vi.fn(),
  resumeYoutube: vi.fn(),
}));

import {
  getSettings,
  putCookie,
  updateSettings,
  getAPITokenStatus,
} from "../api/settings";
import { pauseYoutube, resumeYoutube } from "../api/downloads";
import { getYtdlpVersion, updateYtdlp } from "../api/ytdlp";

describe("Settings", () => {
  beforeEach(() => {
    vi.mocked(getSettings).mockReset();
    resetSettingsStoreForTests();
    vi.mocked(putCookie).mockReset();
    vi.mocked(updateSettings).mockReset();
    vi.mocked(pauseYoutube).mockReset();
    vi.mocked(resumeYoutube).mockReset();
    vi.mocked(getAPITokenStatus).mockReset();
    vi.mocked(updateYtdlp).mockReset();
    vi.mocked(getYtdlpVersion).mockReset();
    vi.mocked(getYtdlpVersion).mockResolvedValue({
      version: "2026.01.01",
      latest: "2026.01.01",
      update_available: false,
      checked_at: new Date().toISOString(),
    });
    vi.mocked(getSettings).mockResolvedValue(baseSettings);
    vi.mocked(putCookie).mockResolvedValue({
      ...baseSettings,
      cookie_status: "valid",
    });
    vi.mocked(updateSettings).mockResolvedValue(baseSettings);
    vi.mocked(pauseYoutube).mockResolvedValue(undefined);
    vi.mocked(resumeYoutube).mockResolvedValue(undefined);
    vi.mocked(getAPITokenStatus).mockResolvedValue({ present: false });
  });

  it("shows the cookie status from GET, never the cookie body", async () => {
    render(<Settings />);
    const cookieHeading = await screen.findByText("YouTube cookie");
    const cookieSection = cookieHeading.closest("section") as HTMLElement;
    expect(within(cookieSection).getByText(/Active/)).toBeInTheDocument();
    // Nothing resembling a pasted cookie value should ever render.
    expect(screen.queryByText(/SID/)).toBeNull();
    // A working cookie needs no field, so it stays folded until asked for.
    expect(screen.queryByLabelText("YouTube cookie")).toBeNull();
    fireEvent.click(screen.getByRole("button", { name: "Replace cookie" }));
    expect(screen.getByLabelText("YouTube cookie")).toHaveValue("");
  });

  it("opens the cookie field by itself when the cookie is not valid", async () => {
    vi.mocked(getSettings).mockResolvedValue({
      ...baseSettings,
      cookie_status: "stale",
    });
    render(<Settings />);
    expect(await screen.findByLabelText("YouTube cookie")).toBeInTheDocument();
    expect(screen.getByText("Cookie expired.")).toBeInTheDocument();
    expect(screen.queryByRole("button", { name: "Close" })).toBeNull();
  });

  it("saving the cookie posts it and folds the field away", async () => {
    const user = userEvent.setup();
    render(<Settings />);
    await user.click(
      await screen.findByRole("button", { name: "Replace cookie" }),
    );
    await user.type(
      screen.getByLabelText("YouTube cookie"),
      ".youtube.com\tTRUE\t/\tTRUE\t123\tSID\tabc",
    );
    await user.click(screen.getByRole("button", { name: /Save cookie/i }));

    await waitFor(() => {
      expect(putCookie).toHaveBeenCalledWith(
        ".youtube.com\tTRUE\t/\tTRUE\t123\tSID\tabc",
      );
    });
    await waitFor(() =>
      expect(screen.queryByLabelText("YouTube cookie")).toBeNull(),
    );
  });

  it("shows one group at a time and keeps a half-typed cookie across them", async () => {
    const user = userEvent.setup();
    render(<Settings />);
    await user.click(
      await screen.findByRole("button", { name: "Replace cookie" }),
    );
    await user.type(screen.getByLabelText("YouTube cookie"), "half");
    await user.click(screen.getByRole("button", { name: "Downloads" }));
    expect(
      screen.getByRole("combobox", { name: "Download format" }),
    ).toBeVisible();
    expect(screen.getByLabelText("YouTube cookie")).not.toBeVisible();
    await user.click(screen.getByRole("button", { name: "YouTube" }));
    expect(screen.getByLabelText("YouTube cookie")).toHaveValue("half");
  });

  it("saves a picked format, and a custom one with its string", async () => {
    const user = userEvent.setup();
    vi.mocked(updateSettings).mockImplementation((patch) =>
      Promise.resolve({ ...baseSettings, ...patch } as SettingsType),
    );
    render(<Settings tab="downloads" />);
    const select = await screen.findByRole("combobox", {
      name: "Download format",
    });
    await user.selectOptions(select, "custom");
    const field = await screen.findByLabelText("Custom format string");
    await user.type(field, "best");
    await user.tab();
    await waitFor(() =>
      expect(updateSettings).toHaveBeenLastCalledWith({
        format_preset: "custom",
        format_custom: "best",
      }),
    );
  });

  it("saves the speed limit, the shortest length and the retention", async () => {
    render(<Settings tab="downloads" />);
    const rate = await screen.findByLabelText("Download speed limit");
    fireEvent.change(rate, { target: { value: "2M" } });
    fireEvent.blur(rate);
    const min = screen.getByLabelText(
      "Skip channel videos shorter than, in seconds",
    );
    fireEvent.change(min, { target: { value: "90" } });
    fireEvent.blur(min);
    const days = screen.getByLabelText("Retention days");
    fireEvent.change(days, { target: { value: "30" } });
    expect(updateSettings).toHaveBeenCalledTimes(2);
    fireEvent.mouseUp(days);
    await waitFor(() => expect(updateSettings).toHaveBeenCalledTimes(3));
    expect(vi.mocked(updateSettings).mock.calls.map((c) => c[0])).toEqual([
      { limit_rate: "2M" },
      { min_video_duration_seconds: 90 },
      { retention_days: 30 },
    ]);
  });

  it("says so when a save fails", async () => {
    vi.mocked(updateSettings).mockRejectedValue(new Error("disk is read-only"));
    render(<Settings tab="playback" />);
    fireEvent.click(
      await screen.findByRole("switch", { name: /show subtitles/i }),
    );
    expect(await screen.findByText("disk is read-only")).toBeInTheDocument();
  });

  it("renders the current throttle_base_seconds value and saves it on blur", async () => {
    const user = userEvent.setup();
    render(<Settings />);
    const input = (await screen.findByLabelText(
      "Delay between YouTube calls in seconds",
    )) as HTMLInputElement;
    expect(input.value).toBe("20");

    await user.clear(input);
    await user.type(input, "45");
    await user.tab();

    await waitFor(() => {
      expect(updateSettings).toHaveBeenCalledWith({
        throttle_base_seconds: 45,
      });
    });
  });

  it("keeps the picked IP family while its save is in flight, and reverts it on failure", async () => {
    const user = userEvent.setup();
    let reject!: (e: Error) => void;
    vi.mocked(updateSettings).mockImplementationOnce(
      () => new Promise((_, rej) => (reject = rej)),
    );
    render(<Settings />);
    const select = await screen.findByRole("combobox", {
      name: /ip version for youtube/i,
    });

    await user.selectOptions(select, "6");
    // No snap back to the stored value while the PUT is pending.
    expect(select).toHaveValue("6");

    reject(new Error("failed to save settings"));
    await waitFor(() => expect(select).toHaveValue(""));
  });

  it("toggles direct playback links", async () => {
    const user = userEvent.setup();
    vi.mocked(updateSettings).mockResolvedValue({
      ...baseSettings,
      direct_stream_enabled: true,
    });
    render(<Settings tab="playback" />);
    const toggle = await screen.findByRole("switch", {
      name: /direct links/i,
    });
    // Off by default: an install that never touches this has no auth-free
    // media route at all.
    expect(toggle).not.toBeChecked();

    await user.click(toggle);

    await waitFor(() => {
      expect(updateSettings).toHaveBeenCalledWith({
        direct_stream_enabled: true,
      });
    });
    await waitFor(() => expect(toggle).toBeChecked());
  });

  it("toggles the YouTube kill-switch", async () => {
    vi.mocked(getSettings).mockResolvedValue({
      ...baseSettings,
      youtube_paused: false,
      youtube_pause_reason: "",
    });
    render(<Settings />);
    const toggle = await screen.findByRole("switch", {
      name: /pause all youtube/i,
    });
    fireEvent.click(toggle);
    await waitFor(() => expect(pauseYoutube).toHaveBeenCalled());
  });

  it("resumes from the pause reason", async () => {
    vi.mocked(getSettings).mockResolvedValue({
      ...baseSettings,
      youtube_paused: true,
      youtube_pause_reason: "Too many failures.",
    });
    render(<Settings />);
    fireEvent.click(await screen.findByRole("button", { name: "Resume" }));
    await waitFor(() => expect(resumeYoutube).toHaveBeenCalled());
  });

  it.each([
    [
      { version: "2026.01.01", check_error: "dial tcp" },
      "Couldn't reach GitHub to check for newer releases.",
    ],
    [
      {
        version: "2026.01.01",
        check_error: "dial tcp",
        latest: "2026.02.02",
        checked_at: new Date().toISOString(),
      },
      "Couldn't reach GitHub to check for newer releases. Last known release 02.02.2026, seen today.",
    ],
    [{ version: "2026.01.01" }, "Checking for newer releases."],
    [
      {
        version: "2026.01.01",
        latest: "2026.02.02",
        update_available: true,
        checked_at: new Date().toISOString(),
      },
      "02.02.2026 is available, checked today.",
    ],
  ])("reports the yt-dlp check %#", async (version, note) => {
    vi.mocked(getYtdlpVersion).mockResolvedValue(version as never);
    render(<Settings />);
    expect(await screen.findByText(note)).toBeInTheDocument();
  });

  it("says when yt-dlp was already current, and when the update failed", async () => {
    vi.mocked(updateYtdlp)
      .mockResolvedValueOnce({ version: "2026.01.01", updated: false } as never)
      .mockRejectedValueOnce(new Error("no space left"));
    render(<Settings />);
    const update = await screen.findByRole("button", { name: "Update" });
    fireEvent.click(update);
    expect(
      await screen.findByText("Already on the latest version."),
    ).toBeInTheDocument();
    fireEvent.click(await screen.findByRole("button", { name: "Update" }));
    expect(await screen.findByText("no space left")).toBeInTheDocument();
  });

  it("names both versions when the yt-dlp update moves the version", async () => {
    vi.mocked(updateYtdlp).mockResolvedValue({
      version: "2026.08.15",
      previous_version: "2026.01.01",
      updated: true,
    });
    render(<Settings />);
    fireEvent.click(await screen.findByRole("button", { name: /^Update$/ }));

    expect(
      await screen.findByText("Updated 01.01.2026 → 15.08.2026."),
    ).toBeInTheDocument();
  });

  it("shows the auto-pause reason when auto-engaged", async () => {
    vi.mocked(getSettings).mockResolvedValue({
      ...baseSettings,
      youtube_paused: true,
      youtube_pause_reason: "Auto-paused after repeated extractor failures.",
    });
    render(<Settings />);
    expect(
      await screen.findByText(/auto-paused after repeated/i),
    ).toBeInTheDocument();
  });

  it("publishes every saved response to the shared store", async () => {
    vi.mocked(updateSettings).mockResolvedValue({
      ...baseSettings,
      direct_stream_enabled: true,
    });
    render(<Settings tab="playback" />);
    const toggle = await screen.findByRole("switch", {
      name: /direct links/i,
    });
    fireEvent.click(toggle);
    await waitFor(() => expect(updateSettings).toHaveBeenCalled());
    // getSettings still answers the old value, so a true here can only have
    // come from the publish, not from a re-read.
    await waitFor(async () =>
      expect((await loadSettings()).direct_stream_enabled).toBe(true),
    );
  });

  it("tells the shell when the cookie was saved, so the rail light updates", async () => {
    const onStatusChanged = vi.fn();
    render(<Settings onStatusChanged={onStatusChanged} />);
    const user = userEvent.setup();
    await user.click(
      await screen.findByRole("button", { name: "Replace cookie" }),
    );
    await user.type(
      screen.getByLabelText("YouTube cookie"),
      ".youtube.com\tTRUE\t/\tTRUE\t123\tSID\tabc",
    );
    await user.click(screen.getByRole("button", { name: /Save cookie/i }));
    await waitFor(() => expect(putCookie).toHaveBeenCalled());
    await waitFor(() => expect(onStatusChanged).toHaveBeenCalledTimes(1));
  });
});
