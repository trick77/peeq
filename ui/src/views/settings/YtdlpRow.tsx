import { useEffect, useState } from "react";
import { Button } from "../../ui";
import {
  getYtdlpVersion,
  updateYtdlp,
  type YtdlpVersion,
} from "../../api/ytdlp";
import { formatAgo, formatYtdlpVersion } from "../../format";
import { SettingRow } from "./SettingRow";

// checkNote says what peeq knows about newer yt-dlp releases, and how that
// knowledge is doing.
//
// The rail's update indicator can only appear when a check SUCCEEDED and
// found something, so on its own it leaves a hole: a check failing forever —
// no network, a blocked API, a rate limit — looks exactly like being up to
// date. This line is where that failure is admitted, next to the Update
// button that can act on it. It always renders, so the absence of a warning
// here means something.
function checkNote(v: YtdlpVersion | null): string {
  if (!v) return "Checking for newer releases.";
  if (v.check_error) {
    // The error string itself is a Go network/HTTP error — accurate but not
    // useful here. What the reader needs is that the answer beside it has
    // stopped refreshing, and how stale it therefore is.
    const when = v.checked_at ? `, seen ${formatAgo(v.checked_at)}` : "";
    const known = v.latest
      ? ` Last known release ${formatYtdlpVersion(v.latest)}${when}.`
      : "";
    return `Couldn't reach GitHub to check for newer releases.${known}`;
  }
  if (!v.latest) return "Checking for newer releases.";
  if (v.update_available) {
    return `${formatYtdlpVersion(v.latest)} is available, checked ${formatAgo(v.checked_at)}.`;
  }
  return `Up to date, checked ${formatAgo(v.checked_at)}.`;
}

export function YtdlpRow({ onUpdated }: { onUpdated?: () => void }) {
  const [ytdlp, setYtdlp] = useState<YtdlpVersion | null>(null);
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState<string | null>(null);
  // note is the Update button's receipt. Without it a no-op update — the
  // common case — leaves the page visually identical to a dead button. It
  // persists until the next click rather than fading, so the answer is still
  // there when you look back at it.
  const [note, setNote] = useState<string | null>(null);

  useEffect(() => {
    getYtdlpVersion()
      .then(setYtdlp)
      .catch(() => {});
  }, []);

  async function handleUpdate() {
    setBusy(true);
    setError(null);
    setNote(null);
    try {
      const res = await updateYtdlp();
      // The installed version moved, so whatever the last check concluded about
      // being behind is now settled — clear it here rather than waiting for the
      // next scheduled check, or the page would keep offering an update it just
      // performed. `latest` is left alone: it is still the newest release.
      // Falling back to a bare report rather than keeping null: the version
      // fetch failing is precisely when a user presses Update, and dropping
      // the result would leave the display reading "unknown" straight after a
      // successful install.
      setYtdlp((prev) => ({
        ...prev,
        version: res.version,
        update_available: false,
      }));
      onUpdated?.();
      if (res.updated && res.previous_version) {
        setNote(
          `Updated ${formatYtdlpVersion(res.previous_version)} → ${formatYtdlpVersion(res.version)}.`,
        );
      } else if (res.updated) {
        setNote(`Installed ${formatYtdlpVersion(res.version)}.`);
      } else {
        setNote("Already on the latest version.");
      }
    } catch (err) {
      setError((err as Error).message ?? "Update failed.");
    } finally {
      setBusy(false);
    }
  }

  return (
    <SettingRow
      title="yt-dlp"
      help={
        <>
          {/* The raw version is the release tag: kept on hover for a bug
              report or a search of yt-dlp's releases. */}
          <span title={ytdlp?.version}>
            Version{" "}
            {ytdlp?.version ? formatYtdlpVersion(ytdlp.version) : "unknown"}.
          </span>{" "}
          <span>{checkNote(ytdlp)}</span>
          {note ? <p className="setok">{note}</p> : null}
          {error ? <p className="setbad">{error}</p> : null}
        </>
      }
    >
      <Button
        type="button"
        variant="secondary"
        busy={busy}
        onClick={handleUpdate}
      >
        {busy ? "Updating" : "Update"}
      </Button>
    </SettingRow>
  );
}
