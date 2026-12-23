import { useState, type FormEvent } from "react";
import { Button, controlClass } from "../../ui";
import { putCookie } from "../../api/settings";
import { formatAgo } from "../../format";
import { cookieStatusLabel } from "../../shell/CookieStatus";
import type { Settings } from "../../api/types";
import { SettingRow } from "./SettingRow";

// looksLikeNetscapeCookie is a client-side sanity check only — the
// authoritative check is cookie.Validate on the backend (see
// PUT /api/settings/cookie), whose error is surfaced separately below.
function looksLikeNetscapeCookie(text: string): boolean {
  const trimmed = text.trim();
  if (trimmed === "") return false;
  return trimmed
    .split("\n")
    .some(
      (line) => line.includes(".youtube.com") && line.split("\t").length >= 7,
    );
}

// CookieRow says how the YouTube cookie is doing and takes a new one. The
// backend never echoes the cookie, so the field always starts empty. A working
// cookie keeps the field folded away; without one the field is the point of
// the page, so it is open and cannot be closed.
export function CookieRow({
  settings,
  onSaved,
}: {
  settings: Settings;
  onSaved: (s: Settings) => void;
}) {
  const [opened, setOpened] = useState(false);
  const [text, setText] = useState("");
  const [saving, setSaving] = useState(false);
  const [error, setError] = useState<string | null>(null);

  const healthy = settings.cookie_status === "valid";
  const open = opened || !healthy;
  const looksValid = looksLikeNetscapeCookie(text);

  async function handleSave(e: FormEvent) {
    e.preventDefault();
    setSaving(true);
    setError(null);
    try {
      const s = await putCookie(text);
      setText("");
      setOpened(false);
      onSaved(s);
    } catch (err) {
      setError((err as Error).message ?? "Failed to save cookie.");
    } finally {
      setSaving(false);
    }
  }

  const updated = settings.cookie_updated_at
    ? `, updated ${formatAgo(settings.cookie_updated_at)}`
    : "";

  return (
    <SettingRow
      title="YouTube cookie"
      help={
        healthy ? (
          <>
            <span
              className="setok"
              title={
                settings.cookie_updated_at
                  ? new Date(settings.cookie_updated_at).toLocaleString()
                  : undefined
              }
            >
              Active{updated}.
            </span>{" "}
            Peeq keeps it fresh on its own.
          </>
        ) : (
          <>
            <span className="setbad">
              Cookie {cookieStatusLabel(settings.cookie_status)}.
            </span>{" "}
            {settings.cookie_status === "blocked"
              ? "YouTube refuses requests from this server, and a new cookie alone rarely changes that. The queue waits."
              : "Peeq never touches YouTube without a valid cookie, so the queue waits until you paste a new one."}
          </>
        )
      }
      wide={
        open ? (
          <form onSubmit={handleSave}>
            <textarea
              className={`${controlClass} cookiebox`}
              spellCheck={false}
              value={text}
              onChange={(e) => setText(e.target.value)}
              placeholder={
                "# Netscape HTTP Cookie File\n.youtube.com\tTRUE\t/\tTRUE\t...\tSID\t..."
              }
              aria-label="YouTube cookie"
            />
            <p className="sethelp">
              Paste your browser&rsquo;s YouTube cookie in Netscape format. It
              is never shown again.
            </p>
            <div className="field-row">
              <Button type="submit" busy={saving} disabled={text.trim() === ""}>
                {saving ? "Saving" : "Save cookie"}
              </Button>
              {text.trim() !== "" ? (
                <span className={looksValid ? "setok" : "setbad"}>
                  {looksValid
                    ? "Looks like a valid Netscape cookie file."
                    : "Doesn't look like a Netscape cookie file yet."}
                </span>
              ) : null}
            </div>
            {error ? <div className="errline">{error}</div> : null}
          </form>
        ) : null
      }
    >
      {healthy ? (
        <Button
          type="button"
          variant="secondary"
          aria-expanded={open}
          onClick={() => setOpened((o) => !o)}
        >
          {open ? "Close" : "Replace cookie"}
        </Button>
      ) : null}
    </SettingRow>
  );
}
