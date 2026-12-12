package httpapi

import (
	"bytes"
	"database/sql"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/trick77/peeq/internal/jobs"
	"github.com/trick77/peeq/internal/media"
	"github.com/trick77/peeq/internal/rag"
	"github.com/trick77/peeq/internal/settings"
	"github.com/trick77/peeq/internal/videos"
	"github.com/trick77/ship/kit/auth"
)

// videosTestDeps builds Deps wired for the videos API: dev auth plus a
// videos store and a MediaDir rooted in a fresh temp dir, sharing one test
// database.
func videosTestDeps(t *testing.T) (Deps, string) {
	t.Helper()
	db := openTestDB(t)
	mediaDir := t.TempDir()
	return Deps{
		Sessions: testSessions(t),
		Settings: settings.New(db),
		Videos:   videos.New(db),
		MediaDir: mediaDir,
		DevAuthClaims: auth.Claims{
			Subject:           "dev-tester",
			PreferredUsername: "dev",
			Email:             "dev@example.local",
			Name:              "Dev Tester",
		},
	}, mediaDir
}

func doReq(t *testing.T, h http.Handler, cookie *http.Cookie, method, path string, body []byte) *httptest.ResponseRecorder {
	t.Helper()
	var reader *bytes.Reader
	if body != nil {
		reader = bytes.NewReader(body)
	} else {
		reader = bytes.NewReader(nil)
	}
	req := httptest.NewRequest(method, path, reader)
	req.AddCookie(cookie)
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

// videosTestDepsDB is videosTestDeps but also returns the backing *sql.DB,
// so a test can drop a table or install a blocking trigger to force a
// store-level error out of an otherwise normal handler flow (Videos/Jobs
// are concrete stores, not interfaces).
func videosTestDepsDB(t *testing.T) (Deps, string, *sql.DB) {
	t.Helper()
	db := openTestDB(t)
	mediaDir := t.TempDir()
	return Deps{
		Sessions: testSessions(t),
		Settings: settings.New(db),
		Videos:   videos.New(db),
		MediaDir: mediaDir,
		DevAuthClaims: auth.Claims{
			Subject:           "dev-tester",
			PreferredUsername: "dev",
			Email:             "dev@example.local",
			Name:              "Dev Tester",
		},
	}, mediaDir, db
}

// TestVideosResume_autoMarksWatchedAtNinetyPercent exercises the HTTP layer
// of the decided watched rule: POST resume at >=90% marks watched via the
// API, and a later re-watch doesn't reset watched_at.
func TestVideosResume_autoMarksWatchedAtNinetyPercent(t *testing.T) {
	deps, _ := videosTestDeps(t)
	if err := deps.Videos.Upsert(videos.Video{ID: "v1", URL: "u", DurationSeconds: 100}); err != nil {
		t.Fatalf("seed video: %v", err)
	}
	h := New(deps)
	cookie := loginAndGetCookie(t, h)

	body, _ := json.Marshal(map[string]float64{"position": 95})
	rec := doReq(t, h, cookie, http.MethodPost, "/api/videos/v1/resume", body)
	if rec.Code != http.StatusOK {
		t.Fatalf("POST resume status = %d, body = %s", rec.Code, rec.Body.String())
	}

	got, err := deps.Videos.Get("v1")
	if err != nil || got == nil {
		t.Fatalf("get video: %v", err)
	}
	if !got.Watched {
		t.Fatalf("watched = false, want true after resume >= 90%%")
	}
}

// TestVideosResume_staleStateVersionConflicts is issue #97 through the full
// HTTP stack: tab A marks the video watched, tab B's next throttled resume POST
// still carries the version it read on open, and must be refused rather than
// writing its stale position over the deliberately zeroed one.
func TestVideosResume_staleStateVersionConflicts(t *testing.T) {
	deps, _ := videosTestDeps(t)
	if err := deps.Videos.Upsert(videos.Video{ID: "v1", URL: "u", DurationSeconds: 600}); err != nil {
		t.Fatalf("seed video: %v", err)
	}
	h := New(deps)
	cookie := loginAndGetCookie(t, h)

	// What tab B read when it opened the video.
	rec := doReq(t, h, cookie, http.MethodGet, "/api/videos/v1", nil)
	var opened videoDTO
	if err := json.Unmarshal(rec.Body.Bytes(), &opened); err != nil {
		t.Fatalf("decode video: %v", err)
	}
	if opened.StateVersion == 0 {
		t.Fatalf("state_version missing from the video DTO")
	}

	// Tab A marks it watched.
	body, _ := json.Marshal(map[string]bool{"watched": true})
	rec = doReq(t, h, cookie, http.MethodPost, "/api/videos/v1/watched", body)
	if rec.Code != http.StatusOK {
		t.Fatalf("POST watched status = %d, body = %s", rec.Code, rec.Body.String())
	}
	var toggled watchedResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &toggled); err != nil {
		t.Fatalf("decode watched response: %v", err)
	}
	if toggled.StateVersion != opened.StateVersion+1 {
		t.Fatalf("watched response state_version = %d, want %d", toggled.StateVersion, opened.StateVersion+1)
	}

	// Tab B pings with the version it is still holding.
	body, _ = json.Marshal(map[string]any{"position": 300, "state_version": opened.StateVersion})
	rec = doReq(t, h, cookie, http.MethodPost, "/api/videos/v1/resume", body)
	if rec.Code != http.StatusConflict {
		t.Fatalf("stale resume status = %d, want 409, body = %s", rec.Code, rec.Body.String())
	}

	// The row must be untouched — the 409 alone doesn't prove that.
	rec = doReq(t, h, cookie, http.MethodGet, "/api/videos/v1", nil)
	var after videoDTO
	if err := json.Unmarshal(rec.Body.Bytes(), &after); err != nil {
		t.Fatalf("decode video: %v", err)
	}
	if !after.Watched {
		t.Fatalf("watched = false, want true — the stale ping must not undo the toggle")
	}
	if after.ResumePositionSeconds != 0 {
		t.Fatalf("resume_position_seconds = %v, want 0", after.ResumePositionSeconds)
	}
}

// TestVideosDelete_tombstonesRowAndUnlinksFile is the central delete
// guarantee: DELETE removes the media file from disk but keeps the row
// (tombstoned), its poster and its transcript.
func TestVideosDelete_tombstonesRowAndUnlinksFile(t *testing.T) {
	deps, mediaDir := videosTestDeps(t)
	videoDir := filepath.Join(mediaDir, "chan1", "v1")
	if err := os.MkdirAll(videoDir, 0o755); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	mediaPath := filepath.Join(videoDir, "v1.mp4")
	if err := os.WriteFile(mediaPath, []byte("fake video bytes"), 0o644); err != nil {
		t.Fatalf("write media file: %v", err)
	}
	thumbPath := filepath.Join(videoDir, "v1.jpg")
	if err := os.WriteFile(thumbPath, []byte("fake thumbnail bytes"), 0o644); err != nil {
		t.Fatalf("write thumbnail file: %v", err)
	}
	vttPath := filepath.Join(videoDir, "v1.en.vtt")
	if err := os.WriteFile(vttPath, []byte("WEBVTT"), 0o644); err != nil {
		t.Fatalf("write vtt file: %v", err)
	}

	if err := deps.Videos.Upsert(videos.Video{ID: "v1", URL: "u", ChannelID: "chan1"}); err != nil {
		t.Fatalf("seed video: %v", err)
	}
	if err := deps.Videos.SetDownloaded("v1", videos.DownloadedResult{
		MediaPath: mediaPath,
	}); err != nil {
		t.Fatalf("set downloaded: %v", err)
	}
	// The poster the card renders is stored on the row (0026).
	if err := deps.Videos.SetThumbnail("v1", "image/jpeg", []byte("fake thumbnail bytes")); err != nil {
		t.Fatalf("store thumbnail: %v", err)
	}
	// Same for the transcript: the delete must leave both where they are.
	if err := deps.Videos.SetTranscript("v1", videos.TranscriptSourceDownload, "WEBVTT"); err != nil {
		t.Fatalf("store transcript: %v", err)
	}

	h := New(deps)
	cookie := loginAndGetCookie(t, h)

	rec := doReq(t, h, cookie, http.MethodDelete, "/api/videos/v1", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("DELETE status = %d, body = %s", rec.Code, rec.Body.String())
	}

	if _, err := os.Stat(mediaPath); !os.IsNotExist(err) {
		t.Fatalf("media file still exists after delete: err = %v", err)
	}
	if _, err := os.Stat(thumbPath); err != nil {
		t.Fatalf("thumbnail file gone after delete, want kept: err = %v", err)
	}
	// The .vtt sits next to the media file as v1.en.vtt, i.e. exactly the
	// sidecar shape a hard delete sweeps — so this pins that the tombstone path
	// spares it, both as the named subtitle and as a sidecar.
	if _, err := os.Stat(vttPath); err != nil {
		t.Fatalf("vtt file gone after delete, want kept: err = %v", err)
	}

	got, err := deps.Videos.Get("v1")
	if err != nil {
		t.Fatalf("get video: %v", err)
	}
	if got == nil {
		t.Fatal("row was deleted, want kept (tombstoned)")
	}
	if got.Status != "tombstoned" {
		t.Fatalf("status = %q, want tombstoned", got.Status)
	}
	if got.MediaPath != "" {
		t.Fatalf("media_path = %q, want cleared", got.MediaPath)
	}
	if !got.HasThumbnail {
		t.Fatal("the poster the tombstoned card is meant to keep was dropped")
	}
	// End to end, because a stored poster is only worth anything if the
	// endpoint the card's <img> points at still answers: this is the broken
	// image on a tombstoned card, expressed as a request.
	thumbRec := doReq(t, h, cookie, http.MethodGet, "/api/videos/v1/thumbnail", nil)
	if thumbRec.Code != http.StatusOK {
		t.Fatalf("GET thumbnail after delete = %d, want 200 (card would show a broken image)", thumbRec.Code)
	}
	// Same reasoning for the transcript.
	if !got.HasTranscript {
		t.Fatal("the transcript was dropped by the tombstone, want kept")
	}
	subRec := doReq(t, h, cookie, http.MethodGet, "/api/videos/v1/subtitles", nil)
	if subRec.Code != http.StatusOK {
		t.Fatalf("GET subtitles after delete = %d, want 200 (transcript would be lost)", subRec.Code)
	}
}

// TestVideosStream_rangeRequest asserts the player-facing Range support:
// http.ServeContent must answer a byte-range GET with 206 and Content-Range.
func TestVideosStream_rangeRequest(t *testing.T) {
	deps, mediaDir := videosTestDeps(t)
	videoDir := filepath.Join(mediaDir, "chan1", "v1")
	if err := os.MkdirAll(videoDir, 0o755); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	mediaPath := filepath.Join(videoDir, "v1.mp4")
	content := []byte("0123456789")
	if err := os.WriteFile(mediaPath, content, 0o644); err != nil {
		t.Fatalf("write media file: %v", err)
	}
	if err := deps.Videos.Upsert(videos.Video{ID: "v1", URL: "u", ChannelID: "chan1"}); err != nil {
		t.Fatalf("seed video: %v", err)
	}
	if err := deps.Videos.SetDownloaded("v1", videos.DownloadedResult{MediaPath: mediaPath}); err != nil {
		t.Fatalf("set downloaded: %v", err)
	}

	h := New(deps)
	cookie := loginAndGetCookie(t, h)

	req := httptest.NewRequest(http.MethodGet, "/api/videos/v1/stream", nil)
	req.AddCookie(cookie)
	req.Header.Set("Range", "bytes=0-3")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)

	if rec.Code != http.StatusPartialContent {
		t.Fatalf("GET stream (Range) status = %d, want 206, body = %s", rec.Code, rec.Body.String())
	}
	if cr := rec.Header().Get("Content-Range"); cr == "" {
		t.Fatalf("Content-Range header missing")
	}
	if got := rec.Body.String(); got != "0123" {
		t.Fatalf("body = %q, want %q", got, "0123")
	}
}

// fakeStreamAccessRecorder is a StreamAccessRecorder that just remembers the
// ids it was called with, so a test can assert the stream handler actually
// invokes the hook (Task 12's now-playing guard is only as good as this
// wire).
type fakeStreamAccessRecorder struct {
	recorded []string
}

func (f *fakeStreamAccessRecorder) RecordAccess(id string) {
	f.recorded = append(f.recorded, id)
}

// TestVideosStream_recordsStreamAccess is the httpapi side of the Task 12
// now-playing guard: GET .../stream must call Deps.StreamAccess.RecordAccess
// with the video id, since that is the only signal the retention sweeper's
// guard has to protect a currently-playing video from deletion.
func TestVideosStream_recordsStreamAccess(t *testing.T) {
	deps, mediaDir := videosTestDeps(t)
	videoDir := filepath.Join(mediaDir, "chan1", "v1")
	if err := os.MkdirAll(videoDir, 0o755); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	mediaPath := filepath.Join(videoDir, "v1.mp4")
	if err := os.WriteFile(mediaPath, []byte("x"), 0o644); err != nil {
		t.Fatalf("write media file: %v", err)
	}
	if err := deps.Videos.Upsert(videos.Video{ID: "v1", URL: "u", ChannelID: "chan1"}); err != nil {
		t.Fatalf("seed video: %v", err)
	}
	if err := deps.Videos.SetDownloaded("v1", videos.DownloadedResult{MediaPath: mediaPath}); err != nil {
		t.Fatalf("set downloaded: %v", err)
	}

	recorder := &fakeStreamAccessRecorder{}
	deps.StreamAccess = recorder
	h := New(deps)
	cookie := loginAndGetCookie(t, h)

	rec := doReq(t, h, cookie, http.MethodGet, "/api/videos/v1/stream", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET stream status = %d, body = %s", rec.Code, rec.Body.String())
	}
	if len(recorder.recorded) != 1 || recorder.recorded[0] != "v1" {
		t.Fatalf("RecordAccess calls = %v, want exactly [v1]", recorder.recorded)
	}
}

// TestSafeMediaPath_rejectsTraversalAndEscape is the path-safety guard: a
// stored media_path containing ".." or otherwise resolving outside
// MediaDir must be rejected, never served or unlinked.
func TestSafeMediaPath_rejectsTraversalAndEscape(t *testing.T) {
	mediaDir := t.TempDir()
	outside := t.TempDir()
	secretPath := filepath.Join(outside, "secret.txt")
	if err := os.WriteFile(secretPath, []byte("secret"), 0o644); err != nil {
		t.Fatalf("write secret: %v", err)
	}

	cases := []struct {
		name   string
		stored string
	}{
		{"dotdot traversal", filepath.Join(mediaDir, "..", "secret.txt")},
		{"absolute escape", secretPath},
		{"relative dotdot", "../secret.txt"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := media.SafeMediaPath(mediaDir, tc.stored); err == nil {
				t.Fatalf("media.SafeMediaPath(%q) = nil error, want rejection", tc.stored)
			}
		})
	}
}

// TestSafeMediaPath_rejectsSymlinkEscape is the non-lexical companion to
// TestSafeMediaPath_rejectsTraversalAndEscape: a symlink that itself lives
// inside MediaDir but resolves to a target outside it must be rejected by
// safeMediaPath, and the stream endpoint must never serve the outside
// file's contents through it.
func TestSafeMediaPath_rejectsSymlinkEscape(t *testing.T) {
	deps, mediaDir := videosTestDeps(t)

	outsidePath := filepath.Join(t.TempDir(), "secret.mp4")
	if err := os.WriteFile(outsidePath, []byte("top secret bytes"), 0o644); err != nil {
		t.Fatalf("write outside file: %v", err)
	}

	escapeLink := filepath.Join(mediaDir, "escape.mp4")
	if err := os.Symlink(outsidePath, escapeLink); err != nil {
		t.Skipf("symlinks not supported on this platform: %v", err)
	}

	// Unit-level: safeMediaPath itself must reject the symlink, not just the
	// higher-level stream handler.
	if _, err := media.SafeMediaPath(mediaDir, escapeLink); err == nil {
		t.Fatalf("media.SafeMediaPath(%q) = nil error, want rejection of symlink escape", escapeLink)
	}

	// HTTP-level: GET .../stream must not leak the outside file's contents
	// through the symlink either.
	if err := deps.Videos.Upsert(videos.Video{ID: "v1", URL: "u", ChannelID: "chan1"}); err != nil {
		t.Fatalf("seed video: %v", err)
	}
	if err := deps.Videos.SetDownloaded("v1", videos.DownloadedResult{MediaPath: escapeLink}); err != nil {
		t.Fatalf("set downloaded: %v", err)
	}

	h := New(deps)
	cookie := loginAndGetCookie(t, h)

	rec := doReq(t, h, cookie, http.MethodGet, "/api/videos/v1/stream", nil)
	if rec.Code == http.StatusOK {
		t.Fatalf("GET stream via symlink escape = 200, want an error status")
	}
	if rec.Body.String() == "top secret bytes" {
		t.Fatalf("GET stream served the outside file's contents through a symlink escape")
	}
}

// TestVideosThumbnail_servesStoredPoster covers the happy path: a video whose
// poster is stored on its row serves those bytes with the stored mime, and the
// list/get DTO reports has_thumbnail=true without ever exposing a filesystem
// path.
func TestVideosThumbnail_servesStoredPoster(t *testing.T) {
	deps, _ := videosTestDeps(t)
	content := []byte("fake jpeg bytes")
	if err := deps.Videos.Upsert(videos.Video{ID: "v1", URL: "u", ChannelID: "chan1"}); err != nil {
		t.Fatalf("seed video: %v", err)
	}
	if err := deps.Videos.SetThumbnail("v1", "image/jpeg", content); err != nil {
		t.Fatalf("store thumbnail: %v", err)
	}

	h := New(deps)
	cookie := loginAndGetCookie(t, h)

	rec := doReq(t, h, cookie, http.MethodGet, "/api/videos/v1/thumbnail", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET thumbnail status = %d, body = %s", rec.Code, rec.Body.String())
	}
	if got := rec.Body.String(); got != string(content) {
		t.Fatalf("body = %q, want %q", got, string(content))
	}
	if ct := rec.Header().Get("Content-Type"); ct != "image/jpeg" {
		t.Fatalf("Content-Type = %q, want image/jpeg", ct)
	}
	// The stored updated_at has to parse, or every poster silently loses its
	// 304 on every page load and nothing turns red.
	if lm := rec.Header().Get("Last-Modified"); lm == "" {
		t.Fatal("no Last-Modified on a served poster: conditional requests are dead")
	}

	getRec := doReq(t, h, cookie, http.MethodGet, "/api/videos/v1", nil)
	var dto map[string]any
	if err := json.Unmarshal(getRec.Body.Bytes(), &dto); err != nil {
		t.Fatalf("unmarshal video: %v", err)
	}
	if has, _ := dto["has_thumbnail"].(bool); !has {
		t.Fatalf("has_thumbnail = %v, want true", dto["has_thumbnail"])
	}
	if _, present := dto["thumbnail_path"]; present {
		t.Fatalf("video DTO leaked thumbnail_path: %+v", dto)
	}
}

// TestVideosGet_exposesSponsorblockSegments covers the Task 14 player's
// client-side auto-skip data: the stored sponsorblock_segments JSON column
// must come through the DTO as a structured array.
func TestVideosGet_exposesSponsorblockSegments(t *testing.T) {
	deps, _ := videosTestDeps(t)
	if err := deps.Videos.Upsert(videos.Video{ID: "v1", URL: "u"}); err != nil {
		t.Fatalf("seed video: %v", err)
	}
	segmentsJSON := `[{"category":"sponsor","start_time":10,"end_time":25}]`
	if err := deps.Videos.SetDownloaded("v1", videos.DownloadedResult{SponsorblockSegments: segmentsJSON}); err != nil {
		t.Fatalf("set downloaded: %v", err)
	}

	h := New(deps)
	cookie := loginAndGetCookie(t, h)

	rec := doReq(t, h, cookie, http.MethodGet, "/api/videos/v1", nil)
	var dto map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &dto); err != nil {
		t.Fatalf("unmarshal video: %v", err)
	}
	segs, ok := dto["sponsorblock_segments"].([]any)
	if !ok || len(segs) != 1 {
		t.Fatalf("sponsorblock_segments = %#v, want one segment", dto["sponsorblock_segments"])
	}
	seg := segs[0].(map[string]any)
	if seg["category"] != "sponsor" || seg["start_time"] != 10.0 || seg["end_time"] != 25.0 {
		t.Fatalf("segment = %+v, want category=sponsor start_time=10 end_time=25", seg)
	}
}

// TestVideosFavorite_toggle covers the toggle-without-body behavior.
func TestVideosFavorite_toggle(t *testing.T) {
	deps, _ := videosTestDeps(t)
	if err := deps.Videos.Upsert(videos.Video{ID: "v1", URL: "u"}); err != nil {
		t.Fatalf("seed video: %v", err)
	}
	h := New(deps)
	cookie := loginAndGetCookie(t, h)

	rec := doReq(t, h, cookie, http.MethodPost, "/api/videos/v1/favorite", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("POST favorite status = %d, body = %s", rec.Code, rec.Body.String())
	}
	got, err := deps.Videos.Get("v1")
	if err != nil || got == nil {
		t.Fatalf("get video: %v", err)
	}
	if !got.Favorite {
		t.Fatalf("favorite = false, want true after toggle")
	}
}

// TestVideosList_filtersByQueryParam covers GET /api/videos?filter=.
func TestVideosList_filtersByQueryParam(t *testing.T) {
	deps, _ := videosTestDeps(t)
	if err := deps.Videos.Upsert(videos.Video{ID: "v1", URL: "u"}); err != nil {
		t.Fatalf("seed video: %v", err)
	}
	// Downloaded, not merely Upserted: the library list hides in-flight rows
	// (Upsert alone leaves status 'new'), so a bare Upsert would seed a video
	// the API is correct to omit and this test would be asserting nothing.
	if err := deps.Videos.SetDownloaded("v1", videos.DownloadedResult{MediaPath: "/m/v1.mp4"}); err != nil {
		t.Fatalf("set downloaded: %v", err)
	}
	if err := deps.Videos.SetFavorite("v1", true); err != nil {
		t.Fatalf("set favorite: %v", err)
	}
	h := New(deps)
	cookie := loginAndGetCookie(t, h)

	rec := doReq(t, h, cookie, http.MethodGet, "/api/videos?filter=favorites", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET videos status = %d, body = %s", rec.Code, rec.Body.String())
	}
	var got []map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if len(got) != 1 || got[0]["id"] != "v1" {
		t.Fatalf("filtered list = %+v, want [v1]", got)
	}
}

// redownloadTestHarness wires the videos API plus a real jobs store, so a
// redownload test can assert both the video's status flip and that a job
// was actually enqueued at manual priority.
type redownloadTestHarness struct {
	http.Handler
	videos *videos.Store
	jobs   *jobs.Store
	db     *sql.DB
}

func newRedownloadTestServer(t *testing.T) *redownloadTestHarness {
	t.Helper()
	db := openTestDB(t)
	videosStore := videos.New(db)
	jobsStore := jobs.New(db)
	deps := Deps{
		Sessions: testSessions(t),
		Settings: settings.New(db),
		Videos:   videosStore,
		Jobs:     jobsStore,
		DevAuthClaims: auth.Claims{
			Subject:           "dev-tester",
			PreferredUsername: "dev",
			Email:             "dev@example.local",
			Name:              "Dev Tester",
		},
	}
	return &redownloadTestHarness{
		Handler: New(deps),
		videos:  videosStore,
		jobs:    jobsStore,
		db:      db,
	}
}

// TestRedownloadErroredVideoEnqueues covers the primary re-download path: a
// video stuck in 'error' can be re-queued via one POST, which flips it back
// to 'queued' and enqueues a fresh job at the standard manual priority (10)
// so the existing download worker picks it up.
func TestRedownloadErroredVideoEnqueues(t *testing.T) {
	h := newRedownloadTestServer(t)
	if err := h.videos.Upsert(videos.Video{ID: "v1", URL: "u"}); err != nil {
		t.Fatalf("seed video: %v", err)
	}
	if err := h.videos.SetStatus("v1", "error", "boom"); err != nil {
		t.Fatalf("seed error status: %v", err)
	}
	cookie := loginAndGetCookie(t, h)

	rec := doReq(t, h, cookie, http.MethodPost, "/api/videos/v1/redownload", nil)
	if rec.Code != http.StatusAccepted {
		t.Fatalf("status = %d, want 202, body = %s", rec.Code, rec.Body.String())
	}

	got, err := h.videos.Get("v1")
	if err != nil || got == nil {
		t.Fatalf("get video: %v", err)
	}
	if got.Status != "queued" {
		t.Fatalf("status = %q, want queued", got.Status)
	}

	list, err := h.jobs.ListQueue(100)
	if err != nil {
		t.Fatalf("list jobs: %v", err)
	}
	if len(list) != 1 {
		t.Fatalf("jobs = %+v, want exactly one enqueued job", list)
	}
	if list[0].VideoID != "v1" {
		t.Fatalf("job video_id = %q, want v1", list[0].VideoID)
	}
	if list[0].Priority != downloadPriority {
		t.Fatalf("job priority = %d, want %d", list[0].Priority, downloadPriority)
	}
}

// TestRedownloadTombstonedVideoRescuesFromSweep is the regression test for
// the critical bug the final fix wave addresses: a video swept for age is
// watched=1 with an aged watched_at, so simply flipping its status to 'queued'
// on re-download left it still matching SweepCandidates — the hourly sweeper
// would delete the freshly re-downloaded media within about an hour.
// handleRedownloadVideo must rescue it, and must do so WITHOUT rewriting the
// watch history: the video stays watched (it was), its retention clock just
// starts over from the restore.
func TestRedownloadTombstonedVideoRescuesFromSweep(t *testing.T) {
	h := newRedownloadTestServer(t)
	if err := h.videos.Upsert(videos.Video{ID: "v1", URL: "u"}); err != nil {
		t.Fatalf("seed video: %v", err)
	}
	if err := h.videos.Tombstone("v1"); err != nil {
		t.Fatalf("seed tombstoned status: %v", err)
	}
	// Simulate the retention sweeper's prior state: watched, aged watched_at.
	const agedWatchedAt = "2020-01-01 00:00:00"
	if _, err := h.db.Exec(
		`UPDATE videos SET watched = 1, watched_at = ? WHERE id = ?`, agedWatchedAt, "v1",
	); err != nil {
		t.Fatalf("seed watched state: %v", err)
	}

	cookie := loginAndGetCookie(t, h)
	rec := doReq(t, h, cookie, http.MethodPost, "/api/videos/v1/redownload", nil)
	if rec.Code != http.StatusAccepted {
		t.Fatalf("status = %d, want 202, body = %s", rec.Code, rec.Body.String())
	}

	got, err := h.videos.Get("v1")
	if err != nil || got == nil {
		t.Fatalf("get video: %v", err)
	}
	if !got.Watched {
		t.Fatalf("watched = false after redownload, want kept true (you did watch it)")
	}
	if got.WatchedAt == agedWatchedAt {
		t.Fatalf("watched_at = %q after redownload, want restamped to now", got.WatchedAt)
	}

	// The real assertion: a cutoff the aged watched_at was well behind — the
	// shape the sweeper actually computes, now minus retention_days — must not
	// return v1 any more.
	const cutoff = "2026-01-01 00:00:00"
	candidates, err := h.videos.SweepCandidates(cutoff)
	if err != nil {
		t.Fatalf("sweep candidates: %v", err)
	}
	for _, c := range candidates {
		if c.ID == "v1" {
			t.Fatalf("v1 still a sweep candidate after redownload; sweeper would delete the fresh media")
		}
	}
}

// TestRedownloadDownloadedVideoRejected covers the guard: a video that is
// already downloaded (or queued/downloading) must not be re-downloadable —
// doing so would double-enqueue or clobber a perfectly good file.
func TestRedownloadDownloadedVideoRejected(t *testing.T) {
	h := newRedownloadTestServer(t)
	if err := h.videos.Upsert(videos.Video{ID: "v2", URL: "u"}); err != nil {
		t.Fatalf("seed video: %v", err)
	}
	if err := h.videos.SetDownloaded("v2", videos.DownloadedResult{}); err != nil {
		t.Fatalf("seed downloaded status: %v", err)
	}
	cookie := loginAndGetCookie(t, h)

	rec := doReq(t, h, cookie, http.MethodPost, "/api/videos/v2/redownload", nil)
	if rec.Code != http.StatusConflict {
		t.Fatalf("status = %d, want 409, body = %s", rec.Code, rec.Body.String())
	}

	list, err := h.jobs.ListQueue(100)
	if err != nil {
		t.Fatalf("list jobs: %v", err)
	}
	if len(list) != 0 {
		t.Fatalf("jobs = %+v, want none enqueued on rejection", list)
	}
}

// TestVideosGet_unknownVideo_404 covers handleGetVideo's own not-found
// branch (as opposed to lookupVideo being exercised via a different
// handler).
func TestVideosGet_unknownVideo_404(t *testing.T) {
	deps, _ := videosTestDeps(t)
	h := New(deps)
	cookie := loginAndGetCookie(t, h)

	rec := doReq(t, h, cookie, http.MethodGet, "/api/videos/missing", nil)
	if rec.Code != http.StatusNotFound {
		t.Fatalf("GET /api/videos/missing status = %d, want 404, body = %s", rec.Code, rec.Body.String())
	}
}

// TestVideosDelete_storeError_500 covers the s.videos.Tombstone error
// branch: a trigger blocks the status column update Tombstone relies on.
func TestVideosDelete_storeError_500(t *testing.T) {
	deps, mediaDir, db := videosTestDepsDB(t)
	// A real file under MediaDir: the row is written before the file is
	// removed, so a failed tombstone must leave the file where the
	// still-'downloaded' row says it is.
	videoDir := filepath.Join(mediaDir, "chan1", "v1")
	if err := os.MkdirAll(videoDir, 0o755); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	mediaPath := filepath.Join(videoDir, "v1.mp4")
	if err := os.WriteFile(mediaPath, []byte("fake video bytes"), 0o644); err != nil {
		t.Fatalf("write media file: %v", err)
	}
	if err := deps.Videos.Upsert(videos.Video{ID: "v1", URL: "u", ChannelID: "chan1"}); err != nil {
		t.Fatalf("seed video: %v", err)
	}
	if err := deps.Videos.SetDownloaded("v1", videos.DownloadedResult{MediaPath: mediaPath}); err != nil {
		t.Fatalf("set downloaded: %v", err)
	}
	if _, err := db.Exec(`CREATE TRIGGER block_status_update BEFORE UPDATE OF status ON videos BEGIN SELECT RAISE(ABORT, 'forced failure'); END;`); err != nil {
		t.Fatalf("create trigger: %v", err)
	}
	h := New(deps)
	cookie := loginAndGetCookie(t, h)

	rec := doReq(t, h, cookie, http.MethodDelete, "/api/videos/v1", nil)
	if rec.Code != http.StatusInternalServerError {
		t.Fatalf("DELETE /api/videos/v1 (store error) status = %d, want 500, body = %s", rec.Code, rec.Body.String())
	}
	if _, err := os.Stat(mediaPath); err != nil {
		t.Fatalf("media file should survive a failed tombstone, stat: %v", err)
	}
}

// TestVideosWatched_setTrueThenFalse covers the primary success path in
// both directions: marking watched, then manually un-watching (which must
// also clear watched_at, rescuing the video from the retention sweep).
func TestVideosWatched_setTrueThenFalse(t *testing.T) {
	deps, _ := videosTestDeps(t)
	if err := deps.Videos.Upsert(videos.Video{ID: "v1", URL: "u"}); err != nil {
		t.Fatalf("seed video: %v", err)
	}
	h := New(deps)
	cookie := loginAndGetCookie(t, h)

	body, _ := json.Marshal(map[string]bool{"watched": true})
	rec := doReq(t, h, cookie, http.MethodPost, "/api/videos/v1/watched", body)
	if rec.Code != http.StatusOK {
		t.Fatalf("POST watched=true status = %d, body = %s", rec.Code, rec.Body.String())
	}
	got, err := deps.Videos.Get("v1")
	if err != nil || got == nil {
		t.Fatalf("get video: %v", err)
	}
	if !got.Watched {
		t.Fatal("watched = false, want true")
	}

	body, _ = json.Marshal(map[string]bool{"watched": false})
	rec = doReq(t, h, cookie, http.MethodPost, "/api/videos/v1/watched", body)
	if rec.Code != http.StatusOK {
		t.Fatalf("POST watched=false status = %d, body = %s", rec.Code, rec.Body.String())
	}
	got, err = deps.Videos.Get("v1")
	if err != nil || got == nil {
		t.Fatalf("get video: %v", err)
	}
	if got.Watched {
		t.Fatal("watched = true, want false after manual un-watch")
	}
	if got.WatchedAt != "" {
		t.Fatalf("watched_at = %q, want cleared after manual un-watch", got.WatchedAt)
	}
}

// TestStreamVideo_downloadFlagAttachesFilename covers the ?download=1 arm of
// the stream handler: the same bytes, but with a Content-Disposition naming
// the file after the video's title and the *stored* file's extension. The
// UI cannot do this itself — media_path is deliberately absent from
// videoDTO, so the browser never learns whether this is .mp4 or .webm.
func TestStreamVideo_downloadFlagAttachesFilename(t *testing.T) {
	deps, mediaDir := videosTestDeps(t)
	videoDir := filepath.Join(mediaDir, "chan1", "v1")
	if err := os.MkdirAll(videoDir, 0o755); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	mediaPath := filepath.Join(videoDir, "v1.webm")
	if err := os.WriteFile(mediaPath, []byte("media bytes"), 0o644); err != nil {
		t.Fatalf("write media file: %v", err)
	}
	if err := deps.Videos.Upsert(videos.Video{
		ID: "v1", URL: "u", ChannelID: "chan1", Title: "How trains work",
	}); err != nil {
		t.Fatalf("seed video: %v", err)
	}
	if err := deps.Videos.SetDownloaded("v1", videos.DownloadedResult{MediaPath: mediaPath}); err != nil {
		t.Fatalf("set downloaded: %v", err)
	}

	h := New(deps)
	cookie := loginAndGetCookie(t, h)

	// Without the flag the stream stays inline — the player must not be
	// handed an attachment mid-playback.
	rec := doReq(t, h, cookie, http.MethodGet, "/api/videos/v1/stream", nil)
	if got := rec.Header().Get("Content-Disposition"); got != "" {
		t.Fatalf("plain stream Content-Disposition = %q, want empty", got)
	}

	rec = doReq(t, h, cookie, http.MethodGet, "/api/videos/v1/stream?download=1", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("download status = %d, want 200, body = %s", rec.Code, rec.Body.String())
	}
	if got := rec.Body.String(); got != "media bytes" {
		t.Fatalf("body = %q, want the media bytes", got)
	}
	got := rec.Header().Get("Content-Disposition")
	if !strings.Contains(got, `filename="How trains work.webm"`) {
		t.Fatalf("Content-Disposition = %q, want it to name How trains work.webm", got)
	}
	if !strings.HasPrefix(got, "attachment;") {
		t.Fatalf("Content-Disposition = %q, want an attachment", got)
	}
}

func TestDownloadFilename(t *testing.T) {
	tests := []struct {
		name  string
		title string
		id    string
		ext   string
		want  string
	}{
		{"plain title", "How trains work", "v1", ".mp4", "How trains work.mp4"},
		{"strips path separators", "a/b\\c", "v1", ".mp4", "a_b_c.mp4"},
		// The trailing quote becomes "_" and is then trimmed off the end,
		// which is why this is "say _hi" and not "say _hi_".
		{"strips quotes that would break the header", `say "hi"`, "v1", ".mp4", "say _hi.mp4"},
		{"falls back to the id when nothing survives", "日本語", "v1", ".mkv", "v1.mkv"},
		{"trims leading and trailing dots", "...title...", "v1", ".mp4", "title.mp4"},
		{"keeps the id when the title is empty", "", "v1", ".webm", "v1.webm"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := downloadFilename(tt.title, tt.id, tt.ext); got != tt.want {
				t.Fatalf("downloadFilename(%q, %q, %q) = %q, want %q", tt.title, tt.id, tt.ext, got, tt.want)
			}
		})
	}
}

// TestVideosCategory_overridesAnExistingOne asserts the direction this
// endpoint owns: the user overrules a category the model already wrote, so
// the write must be unconditional. The other direction — a classify pass
// refusing to overwrite a manual pick — belongs to
// videos.Store.SetCategoryIfUnset and is proven in summarize's worker tests.
func TestVideosCategory_overridesAnExistingOne(t *testing.T) {
	deps, _ := videosTestDeps(t)
	if err := deps.Videos.Upsert(videos.Video{ID: "v1", URL: "u"}); err != nil {
		t.Fatalf("seed video: %v", err)
	}
	if err := deps.Videos.SetCategory("v1", "gaming"); err != nil {
		t.Fatalf("seed category: %v", err)
	}
	h := New(deps)
	cookie := loginAndGetCookie(t, h)

	body, _ := json.Marshal(map[string]string{"category": "science"})
	rec := doReq(t, h, cookie, http.MethodPost, "/api/videos/v1/category", body)
	if rec.Code != http.StatusOK {
		t.Fatalf("POST category status = %d, body = %s", rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), `"category":"science"`) {
		t.Fatalf("body = %s, want the new category echoed back", rec.Body.String())
	}
	got, err := deps.Videos.Get("v1")
	if err != nil || got == nil {
		t.Fatalf("get video: %v", err)
	}
	if got.Category != "science" {
		t.Fatalf("category = %q, want science", got.Category)
	}
}

// TestVideosCategory_rejectsUnknownAndMissing: a bad id here is a caller bug,
// not a model reply, so it must 400 rather than be repaired or silently
// downgraded to 'uncategorized' the way NormalizeCategory treats an LLM answer.
func TestVideosCategory_rejectsUnknownAndMissing(t *testing.T) {
	deps, _ := videosTestDeps(t)
	if err := deps.Videos.Upsert(videos.Video{ID: "v1", URL: "u"}); err != nil {
		t.Fatalf("seed video: %v", err)
	}
	h := New(deps)
	cookie := loginAndGetCookie(t, h)

	for _, body := range []string{`{"category":"not-a-category"}`, `{}`, `not json`} {
		rec := doReq(t, h, cookie, http.MethodPost, "/api/videos/v1/category", []byte(body))
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("body %s: status = %d, want 400", body, rec.Code)
		}
	}
	got, _ := deps.Videos.Get("v1")
	if got.Category != "uncategorized" {
		t.Fatalf("category = %q, want it untouched by the rejected writes", got.Category)
	}

	rec := doReq(t, h, cookie, http.MethodPost, "/api/videos/missing/category",
		[]byte(`{"category":"ai"}`))
	if rec.Code != http.StatusNotFound {
		t.Fatalf("unknown video: status = %d, want 404", rec.Code)
	}
}

// `indexed` is derived, not stored, and both halves of the test matter: a video
// embedded against a recipe older than rag.SearchableRecipeRev is not findable
// in any useful sense, and embed_model is set once and never cleared, so it cannot answer alone.
func TestVideoDTO_indexedNeedsBothAModelAndASearchableRecipe(t *testing.T) {
	for _, tc := range []struct {
		name  string
		video videos.Video
		want  bool
	}{
		{"never embedded", videos.Video{}, false},
		{"embedded, current recipe", videos.Video{EmbedModel: "e5", EmbedRev: rag.ChunkRecipeRev}, true},
		{"embedded, recipe too old to search", videos.Video{EmbedModel: "e5", EmbedRev: rag.SearchableRecipeRev - 1}, false},
		// A recipe that only ADDED a chunk kind leaves the older index fully
		// searchable; calling it unfindable would flag the whole library.
		{"embedded, older but searchable recipe", videos.Video{EmbedModel: "e5", EmbedRev: rag.SearchableRecipeRev}, true},
		{"recipe current but never embedded", videos.Video{EmbedRev: rag.ChunkRecipeRev}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			v := tc.video
			if got := toVideoDTO(&v).Indexed; got != tc.want {
				t.Errorf("indexed = %v, want %v", got, tc.want)
			}
		})
	}
}

// TestVideosCounts_shapeAndQuery covers GET /api/videos/counts: every chip key
// present, categories scoped per chip, and ?q= narrowing the numbers exactly
// as it narrows the list.
func TestVideosCounts_shapeAndQuery(t *testing.T) {
	deps, _ := videosTestDeps(t)
	for id, title := range map[string]string{"v1": "Go generics", "v2": "Piano basics"} {
		if err := deps.Videos.Upsert(videos.Video{ID: id, URL: "u", Title: title}); err != nil {
			t.Fatalf("seed video: %v", err)
		}
		if err := deps.Videos.SetDownloaded(id, videos.DownloadedResult{MediaPath: "/m/" + id + ".mp4"}); err != nil {
			t.Fatalf("set downloaded: %v", err)
		}
	}
	if err := deps.Videos.SetCategory("v1", "tech"); err != nil {
		t.Fatalf("set category: %v", err)
	}
	if _, err := deps.Videos.SetWatched("v2", true); err != nil {
		t.Fatalf("set watched: %v", err)
	}
	h := New(deps)
	cookie := loginAndGetCookie(t, h)

	get := func(path string) videos.Counts {
		t.Helper()
		rec := doReq(t, h, cookie, http.MethodGet, path, nil)
		if rec.Code != http.StatusOK {
			t.Fatalf("GET %s status = %d, body = %s", path, rec.Code, rec.Body.String())
		}
		var got videos.Counts
		if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
			t.Fatalf("unmarshal: %v", err)
		}
		return got
	}

	got := get("/api/videos/counts")
	for _, f := range videos.CountFilters {
		if _, ok := got.Filters[f]; !ok {
			t.Errorf("filters[%s] missing: %v", f, got.Filters)
		}
		if _, ok := got.Categories[f]; !ok {
			t.Errorf("categories[%s] missing: %v", f, got.Categories)
		}
	}
	if got.Filters["all"] != 2 || got.Filters["unwatched"] != 1 || got.Filters["watched"] != 1 {
		t.Errorf("filters = %v", got.Filters)
	}
	if got.Categories["unwatched"]["tech"] != 1 || got.Categories["watched"]["uncategorized"] != 1 || len(got.Categories["watched"]) != 1 {
		t.Errorf("categories = %v", got.Categories)
	}

	got = get("/api/videos/counts?q=piano")
	if got.Filters["all"] != 1 || got.Filters["unwatched"] != 0 || got.Filters["watched"] != 1 {
		t.Errorf("filters (q=piano) = %v", got.Filters)
	}
}

// The Library grid reads a card's worth of each video and the Player fetches
// its own by id, so the list must not carry the description or the analysis
// text: on a real library those were most of a multi-megabyte response.
func TestVideosList_returnsCardsNotWholeVideos(t *testing.T) {
	deps, _ := videosTestDeps(t)
	if err := deps.Videos.Upsert(videos.Video{ID: "v1", URL: "u", Title: "T", ChannelID: "UCx", Description: "a long description"}); err != nil {
		t.Fatal(err)
	}
	if err := deps.Videos.SetDownloaded("v1", videos.DownloadedResult{MediaPath: "v1.mp4"}); err != nil {
		t.Fatal(err)
	}
	if err := deps.Videos.SetSummary("v1", "the summary", `[{"title":"c","start":1}]`, `["k"]`); err != nil {
		t.Fatal(err)
	}
	if err := deps.Videos.SetThumbnail("v1", "image/webp", []byte("img")); err != nil {
		t.Fatal(err)
	}
	h := New(deps)
	cookie := loginAndGetCookie(t, h)

	rec := doReq(t, h, cookie, http.MethodGet, "/api/videos", nil)
	var list []map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &list); err != nil || len(list) != 1 {
		t.Fatalf("list = %s (err %v), want one video", rec.Body.String(), err)
	}
	got := list[0]
	for _, absent := range []string{"description", "summary", "chapters", "key_points", "yt_tags", "sponsorblock_segments", "url"} {
		if _, ok := got[absent]; ok {
			t.Errorf("list row carries %q; the grid does not read it", absent)
		}
	}
	for key, want := range map[string]any{
		"id": "v1", "title": "T", "channel_id": "UCx", "status": "downloaded",
		"has_media": true, "has_thumbnail": true, "watched": false, "favorite": false,
		"category": "uncategorized",
	} {
		if got[key] != want {
			t.Errorf("list row %q = %#v, want %#v", key, got[key], want)
		}
	}
	if v, _ := got["thumbnail_version"].(string); v == "" {
		t.Errorf("list row has no thumbnail_version: %v", got)
	}
}
