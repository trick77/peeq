package settings

import (
	"context"
	"encoding/json"
	"errors"
	"path/filepath"
	"strings"
	"testing"

	"github.com/trick77/peeq/internal/activity"
	"github.com/trick77/peeq/internal/cookie"
	"github.com/trick77/peeq/internal/store"
)

func newTestStore(t *testing.T) *Store {
	t.Helper()
	db, err := store.Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatalf("open test db: %v", err)
	}
	if err := store.Migrate(t.Context(), db); err != nil {
		t.Fatalf("migrate test db: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })
	return New(db)
}

const validYouTubeCookie = "# Netscape HTTP Cookie File\n" +
	".youtube.com\tTRUE\t/\tTRUE\t1789000000\tSID\tabc\n" +
	".youtube.com\tTRUE\t/\tTRUE\t1789000000\t__Secure-3PSID\tdef\n"

func TestSetCookie_rejectsInvalidAcceptsValid(t *testing.T) {
	s := newTestStore(t)
	ctx := context.Background()
	err := s.SetCookie(ctx, "garbage", "valid")
	// The handler's 400-vs-500 split rides on this chain staying intact.
	if !errors.Is(err, cookie.ErrInvalid) {
		t.Fatalf("SetCookie error %v does not wrap cookie.ErrInvalid", err)
	}
	if status := s.CookieStatus(ctx); status != "absent" {
		t.Fatalf("CookieStatus after rejected SetCookie = %q, want absent", status)
	}

	if err := s.SetCookie(ctx, validYouTubeCookie, "valid"); err != nil {
		t.Fatalf("SetCookie: %v", err)
	}
	got, err := s.Get(ctx)
	if err != nil {
		t.Fatalf("Get: %v", err)
	}
	if got.CookieStatus != "valid" || got.CookieUpdatedAt == "" {
		t.Fatalf("after valid SetCookie: %+v", got)
	}
}

// TestUpdate_appliesPatch: defaults seed, a patch writes what it names, and
// the COALESCE leaves every omitted field alone — "" for the yt-dlp IP family
// is a real value (automatic), not "unchanged".
func TestUpdate_appliesPatch(t *testing.T) {
	s := newTestStore(t)
	ctx := context.Background()
	got, err := s.Get(ctx)
	if err != nil {
		t.Fatalf("Get: %v", err)
	}
	if got.CookieStatus != "absent" || got.FormatPreset != "apple-1080p" || got.RetentionDays != 14 ||
		got.YtdlpIPFamily != "" || got.SubtitlesDefault {
		t.Fatalf("defaults = %+v", got)
	}

	preset, retention, six, on := "custom", 30, "6", true
	if err := s.Update(ctx, Patch{FormatPreset: &preset, RetentionDays: &retention, YtdlpIPFamily: &six, SubtitlesDefault: &on}); err != nil {
		t.Fatalf("Update: %v", err)
	}
	days := 21
	if err := s.Update(ctx, Patch{RetentionDays: &days}); err != nil {
		t.Fatal(err)
	}
	if got, err = s.Get(ctx); err != nil {
		t.Fatal(err)
	}
	if got.FormatPreset != "custom" || got.RetentionDays != 21 || got.YtdlpIPFamily != "6" || !got.SubtitlesDefault {
		t.Fatalf("after patches = %+v", got)
	}
	if got.MinFreeGB != 5 {
		t.Fatalf("MinFreeGB = %d, want unchanged default 5", got.MinFreeGB)
	}

	auto := ""
	if err := s.Update(ctx, Patch{YtdlpIPFamily: &auto}); err != nil {
		t.Fatal(err)
	}
	if v := s.YtdlpIPFamily(ctx); v != "" {
		t.Fatalf("YtdlpIPFamily() = %q after reset, want empty", v)
	}
	// The column's CHECK is the last line behind the handler's validation.
	bad := "5"
	if err := s.Update(ctx, Patch{YtdlpIPFamily: &bad}); err == nil {
		t.Fatal("Update accepted ytdlp_ip_family = 5")
	}
}

func TestSetAndReadYoutubePaused(t *testing.T) {
	s := newTestStore(t)
	ctx := context.Background()

	if paused, reason, err := s.YoutubePaused(ctx); paused || reason != "" || err != nil {
		t.Fatalf("default = (%v,%q,%v), want (false,\"\",nil)", paused, reason, err)
	}
	if err := s.SetYoutubePaused(ctx, true, "extractor broke"); err != nil {
		t.Fatal(err)
	}
	paused, reason, _ := s.YoutubePaused(ctx)
	if !paused || reason != "extractor broke" {
		t.Fatalf("after set = (%v,%q), want (true,\"extractor broke\")", paused, reason)
	}
	st, _ := s.Get(ctx)
	if !st.YoutubePaused || st.YoutubePauseReason != "extractor broke" {
		t.Fatalf("Get() didn't reflect pause: %+v", st)
	}
	if err := s.SetYoutubePaused(ctx, false, ""); err != nil {
		t.Fatal(err)
	}
	if paused, _, _ := s.YoutubePaused(ctx); paused {
		t.Fatal("still paused after resume")
	}
}

func TestAPIToken_roundTripsAndReportsPresence(t *testing.T) {
	ctx := context.Background()
	st := newTestStore(t)

	if present, createdAt, err := st.APITokenInfo(ctx); err != nil || present || createdAt != "" {
		t.Fatalf("fresh row: present=%v createdAt=%q err=%v", present, createdAt, err)
	}
	if got := st.APITokenHash(ctx); got != "" {
		t.Fatalf("APITokenHash = %q on a fresh row, want empty", got)
	}

	createdAt, err := st.SetAPITokenHash(ctx, "hash-one")
	if err != nil || createdAt == "" {
		t.Fatalf("SetAPITokenHash = %q, %v", createdAt, err)
	}
	if got := st.APITokenHash(ctx); got != "hash-one" {
		t.Fatalf("APITokenHash = %q, want %q", got, "hash-one")
	}
	// The returned created_at equals what a read reports: the handler skips the read.
	present, readCreatedAt, err := st.APITokenInfo(ctx)
	if err != nil || !present || readCreatedAt != createdAt {
		t.Fatalf("APITokenInfo = %v, %q, %v; want true, %q", present, readCreatedAt, err, createdAt)
	}

	// Regeneration replaces the old hash.
	if _, err := st.SetAPITokenHash(ctx, "hash-two"); err != nil {
		t.Fatalf("SetAPITokenHash (regenerate): %v", err)
	}
	if got := st.APITokenHash(ctx); got != "hash-two" {
		t.Fatalf("APITokenHash after regenerate = %q, want %q", got, "hash-two")
	}
}

func TestGet_neverCarriesTheAPIToken(t *testing.T) {
	ctx := context.Background()
	st := newTestStore(t)
	if _, err := st.SetAPITokenHash(ctx, "hash-one"); err != nil {
		t.Fatalf("SetAPITokenHash: %v", err)
	}

	got, err := st.Get(ctx)
	if err != nil {
		t.Fatalf("Get: %v", err)
	}

	// The Settings struct is the JSON API's view. A token field here would
	// leak a credential into every GET /api/settings response.
	blob, err := json.Marshal(got)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	if strings.Contains(string(blob), "hash-one") {
		t.Fatalf("Settings JSON contains the token hash: %s", blob)
	}
	if strings.Contains(strings.ToLower(string(blob)), "api_token") {
		t.Fatalf("Settings JSON has an api_token field: %s", blob)
	}
}

// fakeRecorder captures the access rows SetCookie emits. Satisfies the
// activity.Recorder interface.
type fakeRecorder struct{ events []activity.Event }

func (f *fakeRecorder) Record(e activity.Event) { f.events = append(f.events, e) }

// TestSetCookie_recordsAccessTransitions proves the "silence rule": an access
// row is written only when cookie_status actually changes (old != new), with the
// right kind/outcome/summary per transition, and a no-op write emits nothing.
func TestSetCookie_recordsAccessTransitions(t *testing.T) {
	ctx := context.Background()
	s := newTestStore(t)
	rec := &fakeRecorder{}
	s.Activity = rec

	for _, step := range []struct{ text, status string }{
		{validYouTubeCookie, "valid"}, // absent -> valid: access restored
		{"", "blocked"},               // valid -> blocked
		{"", "blocked"},               // blocked -> blocked: no duplicate row
		{"", "stale"},                 // blocked -> stale: expired
		{validYouTubeCookie, "valid"}, // stale -> valid: restored again
		{validYouTubeCookie, "valid"}, // valid -> valid: nothing
		{"", "absent"},                // not an access-worthy transition: nothing
	} {
		if err := s.SetCookie(ctx, step.text, step.status); err != nil {
			t.Fatalf("SetCookie %s: %v", step.status, err)
		}
	}

	want := []activity.Event{
		{Kind: activity.KindAccess, Outcome: activity.OutcomeOK, Summary: "YouTube access restored"},
		{Kind: activity.KindAccess, Outcome: activity.OutcomeWarn, Summary: "YouTube blocked the request"},
		{Kind: activity.KindAccess, Outcome: activity.OutcomeWarn, Summary: "cookie expired"},
		{Kind: activity.KindAccess, Outcome: activity.OutcomeOK, Summary: "YouTube access restored"},
	}
	if len(rec.events) != len(want) {
		t.Fatalf("recorded %d access rows, want %d: %+v", len(rec.events), len(want), rec.events)
	}
	for i, w := range want {
		got := rec.events[i]
		if got.Kind != w.Kind || got.Outcome != w.Outcome || got.Summary != w.Summary {
			t.Fatalf("event %d = %+v, want %+v", i, got, w)
		}
	}
}
