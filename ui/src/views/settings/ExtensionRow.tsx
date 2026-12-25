import { useEffect, useState } from "react";
import { useTransient } from "../../hooks/useTransient";
import { Icon } from "../../icons";
import { Button } from "../../ui";
import { createAPIToken, getAPITokenStatus } from "../../api/settings";
import { formatAgo } from "../../format";
import { SettingRow } from "./SettingRow";

// ExtensionRow manages the token the browser extension sends the cookie with.
export function ExtensionRow() {
  // undefined until the server answers: a button that generates without asking
  // must not be offered while a token might exist, it would revoke that one.
  const [present, setPresent] = useState<boolean | undefined>(undefined);
  const [createdAt, setCreatedAt] = useState("");
  // freshToken holds the plaintext returned by createAPIToken. It lives only
  // here: peeq stores a hash, so leaving this page loses it for good.
  const [freshToken, setFreshToken] = useState<string | null>(null);
  const [confirming, setConfirming] = useState(false);
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState<string | null>(null);
  const copiedTick = useTransient<true>(1600);
  const copied = copiedTick.value === true;

  // unread: the status read failed. That is not "no token", so `present` stays
  // undefined and the row offers the read again instead of a generate.
  const [unread, setUnread] = useState(false);
  const [attempt, setAttempt] = useState(0);

  useEffect(() => {
    let stale = false;
    getAPITokenStatus()
      .then((status) => {
        if (stale) return;
        setUnread(false);
        setPresent(status.present);
        setCreatedAt(status.created_at ?? "");
      })
      .catch(() => {
        if (!stale) setUnread(true);
      });
    return () => {
      stale = true;
    };
  }, [attempt]);

  async function handleCreate() {
    setBusy(true);
    setError(null);
    try {
      const created = await createAPIToken();
      setFreshToken(created.token);
      setPresent(true);
      setCreatedAt(created.created_at);
      setConfirming(false);
    } catch (err) {
      setError((err as Error).message ?? "Failed to create the token.");
    } finally {
      setBusy(false);
    }
  }

  async function handleCopy() {
    if (!freshToken) return;
    try {
      await navigator.clipboard.writeText(freshToken);
    } catch {
      // Clipboard access can be denied; the token is selectable on screen.
    }
    copiedTick.show(true);
  }

  const help = unread ? (
    <>
      <span className="setbad">Couldn't check for a token.</span> The Peeq
      browser extension sends your cookie for you.
    </>
  ) : present ? (
    <>
      <span
        className="setok"
        title={createdAt ? new Date(createdAt).toLocaleString() : undefined}
      >
        Token set up{createdAt ? ` ${formatAgo(createdAt)}` : ""}.
      </span>{" "}
      The Peeq browser extension sends your cookie for you. A new token stops
      the current one.
    </>
  ) : (
    <>
      Generate a token and the Peeq browser extension sends your cookie for you.
      The token can only write the cookie, it cannot read your library.
    </>
  );

  return (
    <SettingRow
      title="Browser extension"
      help={help}
      wide={
        freshToken ? (
          <div className="reveal">
            <div className="rhead">
              <Icon name="warning" size="15px" />
              Copy this now — it won't be shown again
            </div>
            <div className="tokenfield">
              <code>{freshToken}</code>
              <div className="acts">
                <Button
                  type="button"
                  variant="ghost"
                  icon
                  aria-label={copied ? "Token copied" : "Copy token"}
                  title={copied ? "Copied" : "Copy"}
                  style={copied ? { color: "var(--color-online)" } : undefined}
                  onClick={handleCopy}
                >
                  <Icon name={copied ? "check" : "copy"} size="16px" />
                </Button>
              </div>
            </div>
            <div className="field-row">
              <Button
                type="button"
                variant="secondary"
                onClick={() => setFreshToken(null)}
              >
                Done
              </Button>
            </div>
          </div>
        ) : confirming ? (
          <div className="warnline">
            <Icon
              name="warning"
              size="16px"
              style={{ color: "var(--color-danger)" }}
            />
            <span style={{ flex: 1 }}>
              Generate a new token? Your extension will stop sending cookies
              until you paste the new one.
            </span>
            <Button
              type="button"
              variant="danger"
              small
              busy={busy}
              onClick={handleCreate}
            >
              Generate
            </Button>
            <Button
              type="button"
              variant="secondary"
              small
              onClick={() => setConfirming(false)}
            >
              Cancel
            </Button>
            {error ? <span className="setbad">{error}</span> : null}
          </div>
        ) : error ? (
          <div className="errline">{error}</div>
        ) : null
      }
    >
      {unread ? (
        <Button
          type="button"
          variant="secondary"
          onClick={() => {
            setUnread(false);
            setAttempt((n) => n + 1);
          }}
        >
          Try again
        </Button>
      ) : freshToken || present === undefined ? null : present ? (
        <Button
          type="button"
          variant="secondary"
          disabled={confirming || busy}
          onClick={() => setConfirming(true)}
        >
          Generate a new token
        </Button>
      ) : (
        <Button type="button" busy={busy} onClick={handleCreate}>
          {busy ? "Generating" : "Generate token"}
        </Button>
      )}
    </SettingRow>
  );
}
