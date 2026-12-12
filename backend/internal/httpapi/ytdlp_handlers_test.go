package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"testing"
	"time"

	"github.com/trick77/peeq/internal/activity"
)

// fakeYTDLPVersioner is a YTDLPVersioner double so tests never shell out to
// a real yt-dlp binary.
type fakeYTDLPVersioner struct {
	version    string
	updated    string
	versionErr error
	updateErr  error

	latest    string
	checkedAt time.Time
	checkErr  string
}

func (f *fakeYTDLPVersioner) Version(context.Context) (string, error) {
	return f.version, f.versionErr
}

func (f *fakeYTDLPVersioner) UpdateLatest(context.Context) (string, error) {
	return f.updated, f.updateErr
}

func (f *fakeYTDLPVersioner) Latest(context.Context) (string, time.Time, string) {
	return f.latest, f.checkedAt, f.checkErr
}

// getYTDLPVersion is the shared arrange/act for the version endpoint: wire
// the double, call, and decode.
func getYTDLPVersion(t *testing.T, f *fakeYTDLPVersioner) ytdlpVersionResponse {
	t.Helper()
	deps := testDeps(t)
	deps.YTDLP = f
	h := New(deps)
	cookie := loginAndGetCookie(t, h)

	rec := doReq(t, h, cookie, http.MethodGet, "/api/ytdlp/version", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /api/ytdlp/version status = %d, body = %s", rec.Code, rec.Body.String())
	}
	var got ytdlpVersionResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	return got
}

// TestYTDLPVersion_behindLatest_reportsUpdateAvailable is the signal the nav
// rail's indicator is drawn from.
func TestYTDLPVersion_behindLatest_reportsUpdateAvailable(t *testing.T) {
	checked := time.Date(2026, 7, 30, 8, 0, 0, 0, time.UTC)
	got := getYTDLPVersion(t, &fakeYTDLPVersioner{
		version: "2026.07.01", latest: "2026.08.15", checkedAt: checked,
	})

	want := ytdlpVersionResponse{
		Version:         "2026.07.01",
		Latest:          "2026.08.15",
		UpdateAvailable: true,
		CheckedAt:       "2026-07-30T08:00:00Z",
	}
	if got != want {
		t.Fatalf("version response = %+v, want %+v", got, want)
	}
}

// TestYTDLPVersion_aheadOfLatest_reportsNoUpdate covers a nightly or
// self-built binary NEWER than the last stable release. Comparing for
// inequality rather than order would nag that user forever to "update" to an
// older build.
func TestYTDLPVersion_aheadOfLatest_reportsNoUpdate(t *testing.T) {
	got := getYTDLPVersion(t, &fakeYTDLPVersioner{version: "2026.09.02", latest: "2026.08.15"})
	if got.UpdateAvailable {
		t.Fatalf("update_available = true for an installed version ahead of latest: %+v", got)
	}
}

// TestYTDLPVersion_checkFailed_reportsErrorAndKeepsLatest covers an
// unreachable GitHub. The stale latest is still returned — it is the best
// information available — and the error rides along so the page can say the
// answer has stopped refreshing rather than implying all is well.
func TestYTDLPVersion_checkFailed_reportsErrorAndKeepsLatest(t *testing.T) {
	checked := time.Date(2026, 7, 28, 6, 0, 0, 0, time.UTC)
	got := getYTDLPVersion(t, &fakeYTDLPVersioner{
		version: "2026.07.01", latest: "2026.08.15", checkedAt: checked,
		checkErr: "dial tcp: lookup api.github.com: no such host",
	})

	if got.CheckError == "" {
		t.Fatalf("check_error dropped: %+v", got)
	}
	if got.Latest != "2026.08.15" || !got.UpdateAvailable {
		t.Fatalf("a failed check discarded the last known release: %+v", got)
	}
}

// TestYTDLPVersion_versionUnreadable_stillReportsLatest covers a missing or
// broken yt-dlp binary. Failing the whole response there would take the
// release check's answer down with it, and both callers swallow the error —
// so the Settings note would sit on "Checking for newer releases." forever,
// which is the exact silent failure this endpoint exists to surface. The
// empty version must also not read as "behind".
func TestYTDLPVersion_versionUnreadable_stillReportsLatest(t *testing.T) {
	got := getYTDLPVersion(t, &fakeYTDLPVersioner{
		versionErr: errors.New("no such file"),
		latest:     "2026.08.15",
		checkedAt:  time.Date(2026, 7, 30, 8, 0, 0, 0, time.UTC),
	})

	if got.Version != "" {
		t.Fatalf("version = %q, want empty for an unreadable binary", got.Version)
	}
	if got.Latest != "2026.08.15" {
		t.Fatalf("an unreadable binary took the release answer with it: %+v", got)
	}
	if got.UpdateAvailable {
		t.Fatalf("update_available = true with nothing installed: %+v", got)
	}
}

// recordingActivity is a capturing ActivityWriter.
type recordingActivity struct{ events []activity.Event }

func (r *recordingActivity) Record(e activity.Event) { r.events = append(r.events, e) }

// postYTDLPUpdate wires the doubles, presses Update, and returns what the
// handler recorded.
func postYTDLPUpdate(t *testing.T, f *fakeYTDLPVersioner) *recordingActivity {
	t.Helper()
	rec := &recordingActivity{}
	deps := testDeps(t)
	deps.YTDLP = f
	deps.ActivityWrite = rec
	h := New(deps)
	cookie := loginAndGetCookie(t, h)

	res := doReq(t, h, cookie, http.MethodPost, "/api/ytdlp/update", nil)
	if res.Code != http.StatusOK {
		t.Fatalf("POST /api/ytdlp/update status = %d, body = %s", res.Code, res.Body.String())
	}
	return rec
}

// TestYTDLPUpdate_versionChanged_recordsTheInstall covers the receipt for the
// event this whole feature is built around: the extractor every download
// depends on just changed. The ticker used to write this row because a timer
// performed the install; now that a button does, the handler owes it, or the
// change is nowhere durable and a later behaviour shift cannot be dated.
func TestYTDLPUpdate_versionChanged_recordsTheInstall(t *testing.T) {
	rec := postYTDLPUpdate(t, &fakeYTDLPVersioner{version: "2026.07.01", updated: "2026.08.15"})

	if len(rec.events) != 1 {
		t.Fatalf("recorded %d events, want exactly 1: %+v", len(rec.events), rec.events)
	}
	got := rec.events[0]
	if got.Kind != activity.KindYtdlp || got.Outcome != activity.OutcomeOK {
		t.Fatalf("event = %s/%s, want %s/%s", got.Kind, got.Outcome, activity.KindYtdlp, activity.OutcomeOK)
	}
	if got.Summary != "Updated to 15.08.2026" {
		t.Fatalf("summary = %q, want %q", got.Summary, "Updated to 15.08.2026")
	}
}

// The silence rule: a press that reinstalls the same version moved nothing, so
// a user who taps Update repeatedly must not fill the agenda with it.
func TestYTDLPUpdate_versionUnchanged_recordsNothing(t *testing.T) {
	rec := postYTDLPUpdate(t, &fakeYTDLPVersioner{version: "2026.08.15", updated: "2026.08.15"})

	if len(rec.events) != 0 {
		t.Fatalf("a no-op update recorded %d events, want 0: %+v", len(rec.events), rec.events)
	}
}

// TestYTDLPUpdate_versionChanged_reportsUpdated covers the Update button's
// receipt for a real upgrade: the pre-update version comes back alongside the
// new one so the page can say what moved.
func TestYTDLPUpdate_versionChanged_reportsUpdated(t *testing.T) {
	deps := testDeps(t)
	deps.YTDLP = &fakeYTDLPVersioner{version: "2026.07.01", updated: "2026.08.15"}
	h := New(deps)
	cookie := loginAndGetCookie(t, h)

	rec := doReq(t, h, cookie, http.MethodPost, "/api/ytdlp/update", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("POST /api/ytdlp/update status = %d, body = %s", rec.Code, rec.Body.String())
	}
	var got ytdlpUpdateResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	want := ytdlpUpdateResponse{Version: "2026.08.15", PreviousVersion: "2026.07.01", Updated: true}
	if got != want {
		t.Fatalf("update response = %+v, want %+v", got, want)
	}
}

// TestYTDLPUpdate_error_returns500 covers the update-failure path (e.g. a
// network error downloading the release) surfacing as a 500 rather than a
// silently-swallowed success.
func TestYTDLPUpdate_error_returns500(t *testing.T) {
	deps := testDeps(t)
	deps.YTDLP = &fakeYTDLPVersioner{updateErr: errors.New("download failed")}
	h := New(deps)
	cookie := loginAndGetCookie(t, h)

	rec := doReq(t, h, cookie, http.MethodPost, "/api/ytdlp/update", nil)
	if rec.Code != http.StatusInternalServerError {
		t.Fatalf("POST /api/ytdlp/update (error) status = %d, want 500, body = %s", rec.Code, rec.Body.String())
	}
}
