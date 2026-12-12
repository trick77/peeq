import { describe, it, expect, vi, beforeEach } from "vitest";
import { renderHook, act, waitFor } from "@testing-library/react";
import {
  loadSettings,
  publishSettings,
  patchSettings,
  invalidateSettings,
  useSettings,
  resetSettingsStoreForTests,
} from "./settingsStore";
import { getSettings } from "./api";
import type { Settings } from "./api/types";

vi.mock("./api", () => ({ getSettings: vi.fn() }));

const base = {
  retention_days: 14,
  subtitles_default: false,
  direct_stream_enabled: false,
  format_preset: "best",
} as Settings;

beforeEach(() => {
  resetSettingsStoreForTests();
  vi.mocked(getSettings).mockReset();
  vi.mocked(getSettings).mockResolvedValue(base);
});

describe("settingsStore", () => {
  it("fetches once for however many callers ask while the request is out", async () => {
    const [a, b] = await Promise.all([loadSettings(), loadSettings()]);
    expect(a).toBe(b);
    await loadSettings();
    expect(getSettings).toHaveBeenCalledTimes(1);
  });

  it("a failed load is reported, and is not sticky", async () => {
    vi.mocked(getSettings).mockRejectedValueOnce(new Error("down"));
    await expect(loadSettings()).rejects.toThrow("down");
    const { result } = renderHook(() => useSettings());
    await waitFor(() => expect(result.current.settings).toEqual(base));
    expect(result.current.failed).toBe(false);
  });

  it("useSettings loads on mount and follows a published change", async () => {
    const { result } = renderHook(() => useSettings());
    await waitFor(() => expect(result.current.settings).toEqual(base));
    act(() => publishSettings({ ...base, retention_days: 30 }));
    expect(result.current.settings?.retention_days).toBe(30);
    expect(getSettings).toHaveBeenCalledTimes(1);
  });

  it("patchSettings applies an optimistic change on top of the cached value", async () => {
    await loadSettings();
    const { result } = renderHook(() => useSettings());
    act(() => patchSettings({ subtitles_default: true }));
    expect(result.current.settings?.subtitles_default).toBe(true);
    expect(result.current.settings?.retention_days).toBe(14);
  });

  it("invalidateSettings forgets the value, and the next reader fetches again", async () => {
    await loadSettings();
    const { result } = renderHook(() => useSettings());
    vi.mocked(getSettings).mockResolvedValue({ ...base, retention_days: 3 });
    act(() => invalidateSettings());
    await waitFor(() =>
      expect(result.current.settings?.retention_days).toBe(3),
    );
  });

  it("a fetch that lands after a publish does not overwrite the newer value", async () => {
    let resolveOld: (s: Settings) => void = () => {};
    vi.mocked(getSettings).mockReturnValueOnce(
      new Promise<Settings>((r) => {
        resolveOld = r;
      }),
    );
    const { result } = renderHook(() => useSettings());
    act(() => publishSettings({ ...base, subtitles_default: true }));
    resolveOld({ ...base, subtitles_default: false });
    await Promise.resolve();
    expect(result.current.settings?.subtitles_default).toBe(true);
  });
});
