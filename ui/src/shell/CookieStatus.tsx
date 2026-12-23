import type { CookieStatus as CookieStatusValue } from "../api/enums";

// FRIENDLY_STATUS_LABELS maps every cookie status the backend sends to the
// label shown in the rail.
//
// It is typed as a TOTAL Record over CookieStatusValue, so the compiler now
// demands an entry for each. It previously listed an "expired" status the
// backend has never sent and omitted "stale", which it does send — yt-dlp
// writes "stale" when a cookie has aged out, and the rail rendered the bare
// word "stale" instead of a label. Naming the enum in Go (#196) and typing
// this map is what turns that into a build error rather than something a user
// discovers.
//
// "stale" and "blocked" deliberately read differently: stale means sign in
// again and re-export, blocked means YouTube is refusing this client and
// re-exporting will not help.
const FRIENDLY_STATUS_LABELS: Record<CookieStatusValue, string> = {
  valid: "active",
  absent: "missing",
  stale: "expired",
  blocked: "blocked",
};

// cookieStatusLabel names a status in words.
//
// Indexed as a plain string map on purpose: status arrives off the wire, so
// an unrecognized value must still render (as itself) rather than crash. The
// Record<CookieStatusValue, string> annotation above is what makes the
// compiler demand an entry for every KNOWN status; this widening only relaxes
// the lookup, never the totality check.
export function cookieStatusLabel(status: string): string {
  const labels: Record<string, string> = FRIENDLY_STATUS_LABELS;
  return labels[status] ?? status;
}

// CookieStatus — the rail-foot warning about the YouTube cookie. Only for a
// cookie that needs something: a working one is the normal state, and a
// permanent green light teaches the eye to skip the row. It leads to
// Settings, where the cookie is replaced. `compact` is the icon-only rail.
export function CookieStatus({
  status,
  onOpen,
  compact = false,
}: {
  status: string;
  onOpen?: () => void;
  compact?: boolean;
}) {
  if (status === "valid") return null;
  const label = cookieStatusLabel(status);
  return (
    <button
      type="button"
      className={`cookie-status warn${compact ? " compact" : ""}`}
      onClick={onOpen}
      aria-label={compact ? `YouTube cookie ${label}` : undefined}
      title={compact ? `YouTube cookie ${label}` : undefined}
    >
      <span className="led" aria-hidden="true" />
      {compact ? null : (
        <span>
          YouTube cookie <b>{label}</b>
        </span>
      )}
    </button>
  );
}
