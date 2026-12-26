import { useEffect, useRef, useState } from "react";
import { Button, Spinner, controlClass } from "../ui";
import { updateSettings } from "../api/settings";
import { pauseYoutube, resumeYoutube } from "../api/downloads";
import { publishSettings, refreshSettings } from "../settingsStore";
import type {
  Settings as SettingsType,
  SettingsPatch,
  YtdlpIPFamily,
} from "../api/types";
import { PRESETS } from "../formatPresets";
import { TextTabs } from "../components/TextTabs";
import { SettingRow, SwitchRow } from "./settings/SettingRow";
import { CookieRow } from "./settings/CookieRow";
import { ExtensionRow } from "./settings/ExtensionRow";
import { YtdlpRow } from "./settings/YtdlpRow";

export type SettingsTab = "youtube" | "downloads" | "playback";

const TABS: { id: SettingsTab; label: string }[] = [
  { id: "youtube", label: "YouTube" },
  { id: "downloads", label: "Downloads" },
  { id: "playback", label: "Playback" },
];

export type SettingsProps = {
  // Called after a change the shell's status lights read: a saved cookie, the
  // kill-switch flipped, or yt-dlp updated. Without it the rail light and the
  // queue banner stayed on their last value until the queue poll next ran —
  // and that poll only runs while something is in flight.
  onStatusChanged?: () => void;
  // Which group is showing. Owned by App, because the queue banner's "fix the
  // cookie" link has to reach the YouTube group from any other one.
  tab?: SettingsTab;
  onTabChange?: (tab: SettingsTab) => void;
};

// Settings — three groups, one row per setting. All three are mounted and the
// inactive ones hidden: a freshly generated token is shown exactly once, and
// a glance at another group must not throw it away.
export function Settings({
  onStatusChanged,
  tab: ownedTab,
  onTabChange,
}: SettingsProps = {}) {
  const [localTab, setLocalTab] = useState<SettingsTab>("youtube");
  const tab = ownedTab ?? localTab;
  const [settings, setSettingsState] = useState<SettingsType | null>(null);
  const [error, setError] = useState<string | null>(null);

  const [customFormat, setCustomFormat] = useState("");
  const [limitRate, setLimitRate] = useState("");
  const [throttleBase, setThrottleBase] = useState(20);
  const [retentionDays, setRetentionDays] = useState(14);
  const [minVideoDuration, setMinVideoDuration] = useState(0);
  // Mirrors settings.ytdlp_ip_family so a pick shows at once, not when the
  // PUT answers; a failed save puts the stored value back.
  const [ipFamily, setIPFamily] = useState<YtdlpIPFamily>("");

  // Every settings response this page receives is adopted here: shown, and
  // published to the store so the Library, the Player and the channel tabs
  // see the same value without a reload of their own.
  function adoptSettings(s: SettingsType) {
    setSettingsState(s);
    publishSettings(s);
  }

  useEffect(() => {
    // A fresh read, not the cached one: a cookie pasted from the extension
    // since the store last looked has to show up here.
    refreshSettings()
      .then((s) => {
        adoptSettings(s);
        setCustomFormat(s.format_custom);
        setLimitRate(s.limit_rate);
        setThrottleBase(s.throttle_base_seconds);
        setRetentionDays(s.retention_days);
        setMinVideoDuration(s.min_video_duration_seconds);
        setIPFamily(s.ytdlp_ip_family ?? "");
        setError(null);
      })
      .catch((e: Error) => setError(e.message));
  }, []);

  // save sends one settings change and adopts the answer. Every field on this
  // page saves through it.
  //
  // A patch that would change nothing is not sent. The fields commit on blur
  // and the retention slider on release, so without this merely tabbing
  // through the page PUT every field back unchanged — and the slider PUT twice
  // per touch, because a touch ends with both `touchend` and the mouse event
  // the browser synthesises after it.
  //
  // "Nothing" is judged against what the server WILL hold, not what it last
  // said: `sent` carries the values of saves still in flight. Without it the
  // second of those two events would be sent again, and — worse — a value put
  // back to its old self while its save was still on the wire would be taken
  // for unchanged and never sent.
  const sent = useRef<SettingsPatch>({});
  // Resolves false when the PUT failed, for a field that shows its pick
  // before the answer and has to take it back.
  async function save(patch: SettingsPatch): Promise<boolean> {
    if (!settings) return false;
    const expected: Record<string, unknown> = { ...settings, ...sent.current };
    const incoming: Record<string, unknown> = patch;
    if (Object.keys(incoming).every((k) => expected[k] === incoming[k]))
      return true;
    sent.current = { ...sent.current, ...patch };
    try {
      adoptSettings(await updateSettings(patch));
      setError(null);
      return true;
    } catch (err) {
      setError((err as Error).message);
      return false;
    } finally {
      // Forget only what this save put there: a later save of the same field
      // has replaced the value, and its own answer is still to come.
      const pending: Record<string, unknown> = { ...sent.current };
      for (const k of Object.keys(incoming)) {
        if (pending[k] === incoming[k]) delete pending[k];
      }
      sent.current = pending as SettingsPatch;
    }
  }

  const handlePickPreset = (id: string) =>
    save(
      id === "custom"
        ? { format_preset: id, format_custom: customFormat }
        : { format_preset: id },
    );
  // commitRetention is deliberately NOT called from the range input's onChange
  // (which fires on every integer step while dragging — up to ~80 PUTs for a
  // single drag from 14 to 90); onChange only updates the displayed value
  // locally, and this fires once the user releases the slider.
  const commitRetention = () => save({ retention_days: retentionDays });
  // A pick is one PUT; the mirror shows it meanwhile and is reverted to the
  // stored value if the PUT fails.
  async function handlePickIPFamily(next: YtdlpIPFamily) {
    const before = settings?.ytdlp_ip_family ?? "";
    setIPFamily(next);
    if (!(await save({ ytdlp_ip_family: next }))) setIPFamily(before);
  }

  async function handleToggleYoutubePause(paused: boolean) {
    try {
      if (paused) await pauseYoutube();
      else await resumeYoutube();
      adoptSettings(await refreshSettings());
      onStatusChanged?.();
    } catch (err) {
      setError((err as Error).message);
    }
  }

  if (error && !settings) {
    return <div className="errline">{error}</div>;
  }
  if (!settings) {
    return (
      <p className="loadline">
        <Spinner size="15px" />
        Loading
      </p>
    );
  }

  const preset = PRESETS.find((p) => p.id === settings.format_preset);

  return (
    <div className="settings">
      <TextTabs
        className="ruled"
        label="Settings"
        tabs={TABS}
        value={tab}
        onChange={onTabChange ?? setLocalTab}
      />
      {error ? <div className="errline">{error}</div> : null}

      <div hidden={tab !== "youtube"}>
        <SwitchRow
          title="Pause all YouTube activity"
          help="Stops downloads, channel scans and metadata fetches until you turn it off."
          checked={settings.youtube_paused}
          onChange={(next) => void handleToggleYoutubePause(next)}
          wide={
            settings.youtube_paused && settings.youtube_pause_reason ? (
              <div className="warnline">
                <span style={{ flex: 1 }}>{settings.youtube_pause_reason}</span>
                <Button
                  type="button"
                  small
                  onClick={() => void handleToggleYoutubePause(false)}
                >
                  Resume
                </Button>
              </div>
            ) : null
          }
        />
        <CookieRow
          settings={settings}
          onSaved={(s) => {
            adoptSettings(s);
            onStatusChanged?.();
          }}
        />
        <ExtensionRow />
        <SettingRow
          title="Delay between calls"
          help="Never less than 20 seconds, whatever you enter."
        >
          <label className="setunit">
            <input
              className={controlClass}
              type="number"
              min={0}
              step={1}
              value={throttleBase}
              onChange={(e) => setThrottleBase(Number(e.target.value))}
              onBlur={() => save({ throttle_base_seconds: throttleBase })}
              aria-label="Delay between YouTube calls in seconds"
            />
            seconds
          </label>
        </SettingRow>
        <SettingRow
          title="IP version"
          help={
            <>
              Pick one if YouTube answers every video with &ldquo;This content
              isn&rsquo;t available&rdquo;. It blocks by address, often only one
              of the two.
            </>
          }
        >
          <select
            className={controlClass}
            value={ipFamily}
            onChange={(e) =>
              void handlePickIPFamily(e.target.value as YtdlpIPFamily)
            }
            aria-label="IP version for YouTube"
          >
            <option value="">Automatic</option>
            <option value="4">IPv4 only</option>
            <option value="6">IPv6 only</option>
          </select>
        </SettingRow>
        <YtdlpRow onUpdated={onStatusChanged} />
      </div>

      <div hidden={tab !== "downloads"}>
        <SettingRow
          title="Format"
          help="AirPlay 1080p plays on a TV. VP9 4K is sharper, but a TV refuses it."
          wide={
            settings.format_preset === "custom" ? (
              <input
                className={`${controlClass} setmono`}
                type="text"
                value={customFormat}
                onChange={(e) => setCustomFormat(e.target.value)}
                onBlur={() =>
                  save({ format_preset: "custom", format_custom: customFormat })
                }
                placeholder="bestvideo+bestaudio/best"
                aria-label="Custom format string"
              />
            ) : null
          }
        >
          <select
            className={controlClass}
            value={settings.format_preset}
            onChange={(e) => void handlePickPreset(e.target.value)}
            aria-label="Download format"
            // The yt-dlp selector behind the name, for whoever needs to know
            // exactly what is asked for.
            title={preset?.id === "custom" ? undefined : preset?.format}
          >
            {PRESETS.map((p) => (
              <option key={p.id} value={p.id}>
                {p.label}
              </option>
            ))}
          </select>
        </SettingRow>
        <SettingRow
          title="Speed limit"
          help="For example 4.5M. Leave it empty for no limit."
        >
          <input
            className={controlClass}
            type="text"
            value={limitRate}
            onChange={(e) => setLimitRate(e.target.value)}
            onBlur={() => save({ limit_rate: limitRate })}
            placeholder="No limit"
            aria-label="Download speed limit"
          />
        </SettingRow>
        <SettingRow
          title="Skip short videos"
          help="Channel scans ignore videos shorter than this. 0 keeps everything."
        >
          <label className="setunit">
            <input
              className={controlClass}
              type="number"
              min={0}
              step={1}
              value={minVideoDuration}
              onChange={(e) => setMinVideoDuration(Number(e.target.value))}
              onBlur={() =>
                save({ min_video_duration_seconds: minVideoDuration })
              }
              aria-label="Skip channel videos shorter than, in seconds"
            />
            seconds
          </label>
        </SettingRow>
        {/* What goes and what stays is spelled out because "remove" alone
            reads as the whole video going away. The cost of a short retention
            is a re-download, not a lost summary. */}
        <SettingRow
          title="Remove watched files"
          help="Only the video file goes. Summary, transcript and search stay, and you can download it again. Unwatched videos and favorites are never touched."
        >
          <label className="setunit wrap">
            <input
              type="range"
              min={1}
              max={90}
              value={retentionDays}
              onChange={(e) => setRetentionDays(Number(e.target.value))}
              onMouseUp={commitRetention}
              onTouchEnd={commitRetention}
              onKeyUp={commitRetention}
              aria-label="Retention days"
            />
            <span>
              after {retentionDays} day{retentionDays === 1 ? "" : "s"}
            </span>
          </label>
        </SettingRow>
      </div>

      <div hidden={tab !== "playback"}>
        <SwitchRow
          title="Show subtitles by default"
          help="The subtitles button in the player changes this too."
          checked={settings.subtitles_default}
          onChange={(next) => void save({ subtitles_default: next })}
        />
        <SwitchRow
          title="Direct links for AirPlay"
          help="Your TV opens the video through a private link that works without logging in for 12 hours. Turning this off ends every link at once. Only AirPlay 1080p downloads play on a TV."
          checked={settings.direct_stream_enabled}
          onChange={(next) => void save({ direct_stream_enabled: next })}
        />
      </div>
    </div>
  );
}
