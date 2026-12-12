package httpapi

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/trick77/peeq/internal/channels"
	"github.com/trick77/peeq/internal/channelvideos"
	"github.com/trick77/peeq/internal/jobs"
	"github.com/trick77/peeq/internal/media"
	"github.com/trick77/peeq/internal/rag"
	"github.com/trick77/peeq/internal/settings"
	"github.com/trick77/peeq/internal/store"
	"github.com/trick77/peeq/internal/videos"
	"github.com/trick77/peeq/internal/ytdlp"
	"github.com/trick77/ship/kit/auth"
	"github.com/trick77/ship/kit/waittest"
)

// testResolver is a ChannelResolver whose ResolveChannel behavior is
// scripted per test, so these tests never shell out to yt-dlp.
type testResolver struct {
	info  ytdlp.ChannelInfo
	err   error
	calls int
}

func (r *testResolver) ResolveChannel(_ context.Context, _ string) (ytdlp.ChannelInfo, error) {
	r.calls++
	if r.err != nil {
		return ytdlp.ChannelInfo{}, r.err
	}
	return r.info, nil
}

// channelsTestDeps builds Deps wired for the channels API: dev auth plus
// real channels, videos, and ledger stores sharing ONE *sql.DB (so a video
// seeded through one store is visible through another), and the given fake
// resolver.
func channelsTestDeps(t *testing.T, resolver ChannelResolver) Deps {
	t.Helper()
	db := openTestDB(t)
	return Deps{
		Sessions:        testSessions(t),
		Settings:        settings.New(db),
		Channels:        channels.New(db),
		Videos:          videos.New(db),
		Ledger:          channelvideos.New(db),
		ChannelResolver: resolver,
		DevAuthClaims: auth.Claims{
			Subject:           "dev-tester",
			PreferredUsername: "dev",
			Email:             "dev@example.local",
			Name:              "Dev Tester",
		},
	}
}

func newChannelsTestServer(t *testing.T, resolver ChannelResolver) http.Handler {
	t.Helper()
	return New(channelsTestDeps(t, resolver))
}

func postJSON(t *testing.T, h http.Handler, path string, body any) *httptest.ResponseRecorder {
	t.Helper()
	b, _ := json.Marshal(body)
	req := httptest.NewRequest(http.MethodPost, path, bytes.NewReader(b))
	req.AddCookie(loginAndGetCookie(t, h))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

// postJSONWithCookie is like postJSON but reuses an existing session cookie,
// so a test can chain multiple authenticated requests against one handler.
func postJSONWithCookie(t *testing.T, h http.Handler, cookie *http.Cookie, path string, body any) *httptest.ResponseRecorder {
	t.Helper()
	b, _ := json.Marshal(body)
	req := httptest.NewRequest(http.MethodPost, path, bytes.NewReader(b))
	req.AddCookie(cookie)
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

func putJSONWithCookie(t *testing.T, h http.Handler, cookie *http.Cookie, path string, body any) *httptest.ResponseRecorder {
	t.Helper()
	b, _ := json.Marshal(body)
	req := httptest.NewRequest(http.MethodPut, path, bytes.NewReader(b))
	req.AddCookie(cookie)
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

func getJSON(t *testing.T, h http.Handler, path string) string {
	t.Helper()
	req := httptest.NewRequest(http.MethodGet, path, nil)
	req.AddCookie(loginAndGetCookie(t, h))
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET %s status = %d, body = %s", path, rec.Code, rec.Body.String())
	}
	return rec.Body.String()
}

// TestChannelsPost_addsAndSubscribes asserts POST /api/channels adds the
// resolved channel and, when subscribe:true is passed, also subscribes it.
func TestChannelsPost_addsAndSubscribes(t *testing.T) {
	h := newChannelsTestServer(t, &testResolver{info: ytdlp.ChannelInfo{UCID: "UCxyz", Name: "My Channel"}})
	rr := postJSON(t, h, "/api/channels", map[string]any{"url": "https://www.youtube.com/@x", "subscribe": true})
	if rr.Code != http.StatusCreated {
		t.Fatalf("status = %d body=%s", rr.Code, rr.Body.String())
	}
	// It is now added AND subscribed.
	list := getJSON(t, h, "/api/channels?filter=subscribed")
	if !strings.Contains(list, "UCxyz") {
		t.Fatalf("subscribed list missing channel: %s", list)
	}
}

// TestChannelsPost_noCookie_409 asserts a ResolveChannel failure with
// ErrNoCookie is surfaced as 409, not a silent failure or 500.
func TestChannelsPost_noCookie_409(t *testing.T) {
	h := newChannelsTestServer(t, &testResolver{err: ytdlp.ErrNoCookie})
	rr := postJSON(t, h, "/api/channels", map[string]any{"url": "https://www.youtube.com/@x"})
	if rr.Code != http.StatusConflict {
		t.Fatalf("status = %d, want 409", rr.Code)
	}
}

// TestChannelsPost_notAChannelURL_400 asserts a video url is rejected with
// 400 before ever reaching the resolver.
func TestChannelsPost_notAChannelURL_400(t *testing.T) {
	resolver := &testResolver{info: ytdlp.ChannelInfo{UCID: "UCxyz", Name: "x"}}
	h := newChannelsTestServer(t, resolver)
	rr := postJSON(t, h, "/api/channels", map[string]any{"url": "https://youtu.be/dQw4w9WgXcQ"})
	if rr.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400, body=%s", rr.Code, rr.Body.String())
	}
	if resolver.calls != 0 {
		t.Fatalf("resolver calls = %d, want 0 (non-channel url must be rejected before resolve)", resolver.calls)
	}
}

// TestChannelsList_invalidFilter_400 asserts an unrecognized ?filter= value
// is rejected with 400 before ever reaching the store, distinguishing a bad
// request from a genuine store error (which would be a 500).
func TestChannelsList_invalidFilter_400(t *testing.T) {
	h := newChannelsTestServer(t, &testResolver{})
	rr := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/api/channels?filter=bogus", nil)
	req.AddCookie(loginAndGetCookie(t, h))
	h.ServeHTTP(rr, req)
	if rr.Code != http.StatusBadRequest {
		t.Fatalf("GET /api/channels?filter=bogus status = %d, want 400, body=%s", rr.Code, rr.Body.String())
	}
}

// TestChannelsPut_notSubscribed_400 asserts updating config on a channel
// that is added but not subscribed is a clean 400, not a silent no-op.
func TestChannelsPut_notSubscribed_400(t *testing.T) {
	h := newChannelsTestServer(t, &testResolver{info: ytdlp.ChannelInfo{UCID: "UCnotsub", Name: "Not Sub"}})
	cookie := loginAndGetCookie(t, h)
	if rr := postJSONWithCookie(t, h, cookie, "/api/channels", map[string]any{"url": "https://www.youtube.com/@notsub"}); rr.Code != http.StatusCreated {
		t.Fatalf("add status = %d body=%s", rr.Code, rr.Body.String())
	}
	autodl := true
	rr := putJSONWithCookie(t, h, cookie, "/api/channels/UCnotsub", map[string]any{"autodownload": autodl})
	if rr.Code != http.StatusBadRequest {
		t.Fatalf("PUT status = %d, want 400, body=%s", rr.Code, rr.Body.String())
	}
}

// TestChannelsPutSubscribeUnsubscribe covers the full config + subscribe/
// unsubscribe lifecycle for an added channel.
func TestChannelsPutSubscribeUnsubscribe(t *testing.T) {
	h := newChannelsTestServer(t, &testResolver{info: ytdlp.ChannelInfo{UCID: "UClifecycle", Name: "Lifecycle"}})
	cookie := loginAndGetCookie(t, h)
	if rr := postJSONWithCookie(t, h, cookie, "/api/channels", map[string]any{"url": "https://www.youtube.com/@lifecycle"}); rr.Code != http.StatusCreated {
		t.Fatalf("add status = %d body=%s", rr.Code, rr.Body.String())
	}

	// Subscribe.
	rr := postJSONWithCookie(t, h, cookie, "/api/channels/UClifecycle/subscribe", nil)
	if rr.Code != http.StatusOK {
		t.Fatalf("subscribe status = %d body=%s", rr.Code, rr.Body.String())
	}
	subscribed := getJSON(t, h, "/api/channels?filter=subscribed")
	if !strings.Contains(subscribed, "UClifecycle") {
		t.Fatalf("subscribed list missing channel: %s", subscribed)
	}

	// Now PUT config should succeed.
	rr = putJSONWithCookie(t, h, cookie, "/api/channels/UClifecycle", map[string]any{"autodownload": true, "format_override": "bestvideo+bestaudio"})
	if rr.Code != http.StatusOK {
		t.Fatalf("PUT status = %d, want 200, body=%s", rr.Code, rr.Body.String())
	}
	updated := getJSON(t, h, "/api/channels?filter=subscribed")
	if !strings.Contains(updated, `"autodownload":true`) || !strings.Contains(updated, "bestvideo+bestaudio") {
		t.Fatalf("config update not reflected: %s", updated)
	}

	// Unsubscribe.
	rr = postJSONWithCookie(t, h, cookie, "/api/channels/UClifecycle/unsubscribe", nil)
	if rr.Code != http.StatusOK {
		t.Fatalf("unsubscribe status = %d body=%s", rr.Code, rr.Body.String())
	}
	afterUnsub := getJSON(t, h, "/api/channels?filter=subscribed")
	if strings.Contains(afterUnsub, "UClifecycle") {
		t.Fatalf("channel still subscribed after unsubscribe: %s", afterUnsub)
	}
	added := getJSON(t, h, "/api/channels?filter=notsubscribed")
	if !strings.Contains(added, "UClifecycle") {
		t.Fatalf("channel should remain added after unsubscribe: %s", added)
	}
}

// TestChannels_requireAuth asserts every channels route is behind
// requireAuth.
func TestChannels_requireAuth(t *testing.T) {
	h := newChannelsTestServer(t, &testResolver{})

	for _, req := range []*http.Request{
		httptest.NewRequest(http.MethodPost, "/api/channels", bytes.NewReader([]byte("{}"))),
		httptest.NewRequest(http.MethodGet, "/api/channels", nil),
		httptest.NewRequest(http.MethodPut, "/api/channels/UC1", bytes.NewReader([]byte("{}"))),
		httptest.NewRequest(http.MethodDelete, "/api/channels/UC1", nil),
		httptest.NewRequest(http.MethodPost, "/api/channels/UC1/subscribe", nil),
		httptest.NewRequest(http.MethodPost, "/api/channels/UC1/unsubscribe", nil),
	} {
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != http.StatusUnauthorized {
			t.Fatalf("%s %s status = %d, want 401", req.Method, req.URL.Path, rec.Code)
		}
	}
}

// TestChannelDetail_notAddedChannel_200 asserts a channel that exists only
// because the user downloaded one of its videos by URL still has a page.
// This is the whole point of splitting the cache from the adding list.
func TestChannelDetail_notAddedChannel_200(t *testing.T) {
	deps := channelsTestDeps(t, &testResolver{})
	h := New(deps)
	seedVideoRow(t, deps, "v1", "UCloose", "Deep Field Radio")

	body := getJSON(t, h, "/api/channels/UCloose")
	if !strings.Contains(body, `"added":false`) {
		t.Fatalf("want added:false, got %s", body)
	}
	if !strings.Contains(body, "Deep Field Radio") {
		t.Fatalf("want the channel name from its videos, got %s", body)
	}
}

// TestChannelDetail_stats asserts the four header numbers count only
// downloaded videos — a queued or errored row is not on disk and must not be
// claimed as archived.
func TestChannelDetail_stats(t *testing.T) {
	deps := channelsTestDeps(t, &testResolver{})
	h := New(deps)
	seedVideoRowFull(t, deps, seedVideo{ID: "v1", ChannelID: "UCa", ChannelName: "A", Status: "downloaded", Duration: 600, Bytes: 1000})
	seedVideoRowFull(t, deps, seedVideo{ID: "v2", ChannelID: "UCa", ChannelName: "A", Status: "downloaded", Duration: 300, Bytes: 2000})
	seedVideoRowFull(t, deps, seedVideo{ID: "v3", ChannelID: "UCa", ChannelName: "A", Status: "queued", Duration: 999, Bytes: 9999})

	body := getJSON(t, h, "/api/channels/UCa")
	if !strings.Contains(body, `"archived_count":2`) {
		t.Fatalf("want archived_count 2, got %s", body)
	}
	if !strings.Contains(body, `"runtime_seconds":900`) {
		t.Fatalf("want runtime_seconds 900, got %s", body)
	}
	if !strings.Contains(body, `"disk_bytes":3000`) {
		t.Fatalf("want disk_bytes 3000, got %s", body)
	}
}

// TestChannelDetail_unknownChannel_404 asserts an id matching neither a
// cached channel nor any video is a 404, not an empty page.
func TestChannelDetail_unknownChannel_404(t *testing.T) {
	h := New(channelsTestDeps(t, &testResolver{}))
	req := httptest.NewRequest(http.MethodGet, "/api/channels/UCnope", nil)
	req.AddCookie(loginAndGetCookie(t, h))
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusNotFound {
		t.Fatalf("status = %d, want 404", rec.Code)
	}
}

// TestChannelDetail_subscribed_includesSchedule asserts the page can tell the
// user when peeq last scanned and when it will scan next.
func TestChannelDetail_subscribed_includesSchedule(t *testing.T) {
	deps := channelsTestDeps(t, &testResolver{info: ytdlp.ChannelInfo{UCID: "UCs", Name: "Subbed"}})
	h := New(deps)
	rec := postJSON(t, h, "/api/channels", map[string]any{"url": "https://www.youtube.com/@s", "subscribe": true})
	if rec.Code != http.StatusCreated {
		t.Fatalf("setup: status %d body %s", rec.Code, rec.Body.String())
	}

	body := getJSON(t, h, "/api/channels/UCs")
	for _, want := range []string{`"added":true`, `"subscribed":true`, `"next_scan_at"`} {
		if !strings.Contains(body, want) {
			t.Fatalf("want %s in %s", want, body)
		}
	}
}

type seedVideo struct {
	ID          string
	ChannelID   string
	ChannelName string
	Status      string
	Duration    int
	Bytes       int64
	PublishedAt string
}

func seedVideoRowFull(t *testing.T, deps Deps, v seedVideo) {
	t.Helper()
	_, err := deps.Channels.DB().Exec(`
INSERT INTO videos (id, url, title, channel_id, channel_name, duration_seconds, filesize_bytes, status, published_at)
VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		v.ID, "https://y/"+v.ID, "title "+v.ID, v.ChannelID, v.ChannelName,
		v.Duration, v.Bytes, v.Status, v.PublishedAt)
	if err != nil {
		t.Fatalf("seed video %s: %v", v.ID, err)
	}
}

func seedVideoRow(t *testing.T, deps Deps, id, channelID, channelName string) {
	t.Helper()
	seedVideoRowFull(t, deps, seedVideo{ID: id, ChannelID: channelID, ChannelName: channelName, Status: "downloaded"})
}

// pendingTestHarness wires the pending API's full dependency set (channels,
// ledger, videos, jobs) against one shared db, and embeds http.Handler so it
// can be passed directly to the getJSON/postJSON request helpers.
type pendingTestHarness struct {
	http.Handler
	channels *channels.Store
	ledger   *channelvideos.Store
	videos   *videos.Store
	jobs     *jobs.Store
	// rag is wired because ignoring asks it whether the video it is about to
	// discard is indexed. Without it the handler takes the nil-store path and
	// the keep-an-indexed-read branch is unreachable from a test.
	rag      *rag.Store
	mediaDir string
}

// seedChannel adds id as a bare channel row, satisfying channel_videos'
// foreign key on channel_id before a ledger entry referencing it is
// inserted.
func (h *pendingTestHarness) seedChannel(id string) {
	if err := h.channels.Upsert(channels.Channel{ID: id, Name: id}); err != nil {
		panic(err)
	}
}

// newPendingTestServer builds a pendingTestHarness with dev auth plus real
// channels, ledger, videos, and jobs stores — everything the pending API
// needs, wired against one db so a promoted download is visible across all
// of them.
func newPendingTestServer(t *testing.T) *pendingTestHarness {
	t.Helper()
	return newPendingTestServerWith(t, nil)
}

// newPendingTestServerWith is newPendingTestServer with a hook to adjust Deps
// before the server is built.
func newPendingTestServerWith(t *testing.T, adjust func(*Deps)) *pendingTestHarness {
	t.Helper()
	db := openTestDB(t)
	channelsStore := channels.New(db)
	ledgerStore := channelvideos.New(db)
	videosStore := videos.New(db)
	jobsStore := jobs.New(db)
	ragStore := rag.NewStore(db)
	mediaDir := t.TempDir()
	deps := Deps{
		Sessions: testSessions(t),
		Settings: settings.New(db),
		Channels: channelsStore,
		Ledger:   ledgerStore,
		Videos:   videosStore,
		Jobs:     jobsStore,
		Rag:      ragStore,
		MediaDir: mediaDir,
		DevAuthClaims: auth.Claims{
			Subject:           "dev-tester",
			PreferredUsername: "dev",
			Email:             "dev@example.local",
			Name:              "Dev Tester",
		},
	}
	if adjust != nil {
		adjust(&deps)
	}
	return &pendingTestHarness{
		Handler:  New(deps),
		channels: channelsStore,
		ledger:   ledgerStore,
		videos:   videosStore,
		jobs:     jobsStore,
		rag:      ragStore,
		mediaDir: mediaDir,
	}
}

// recordingWorker is a DownloadsWorker that records which job ids Cancel was
// called with, so the delete-channel test can assert a mid-download job was
// cancelled before the rows were removed. The mutex keeps -race quiet even
// though the handler calls Cancel synchronously.
type recordingWorker struct {
	mu       sync.Mutex
	canceled map[int64]bool
}

func newRecordingWorker() *recordingWorker {
	return &recordingWorker{canceled: map[int64]bool{}}
}

func (w *recordingWorker) Cancel(id int64) bool {
	w.mu.Lock()
	w.canceled[id] = true
	w.mu.Unlock()
	return true
}
func (w *recordingWorker) Resume()       {}
func (w *recordingWorker) Paused() bool  { return false }
func (w *recordingWorker) LowDisk() bool { return false }

// channelsDeleteHarness wires the delete-channel API's full dependency set
// (channels, videos, jobs) against one shared db plus a recording fake worker,
// and embeds http.Handler so it can drive requests directly.
type channelsDeleteHarness struct {
	http.Handler
	channels *channels.Store
	videos   *videos.Store
	jobs     *jobs.Store
	worker   *recordingWorker
	mediaDir string
}

func (h *channelsDeleteHarness) seedChannel(id string) {
	if err := h.channels.Upsert(channels.Channel{ID: id, Name: id}); err != nil {
		panic(err)
	}
	now := time.Now().UTC().Format(store.TimeLayout)
	if err := h.channels.MarkAdded(id, now); err != nil {
		panic(err)
	}
}

// seedDownloadedVideo inserts a downloaded video row for the channel with the
// given local media path, so a delete has a file ref to unlink.
func (h *channelsDeleteHarness) seedDownloadedVideo(channelID, videoID, mediaPath string) {
	seedDownloadedVideo(h.videos, channelID, videoID, mediaPath)
}

// seedDownloadedVideo inserts a downloaded video row for the channel with the
// given local media path. Shared by any harness/deps that expose a
// *videos.Store, so a delete-vs-data-loss test always has a real video row.
func seedDownloadedVideo(store *videos.Store, channelID, videoID, mediaPath string) {
	if err := store.Upsert(videos.Video{ID: videoID, URL: "u", ChannelID: channelID}); err != nil {
		panic(err)
	}
	if err := store.SetDownloaded(videoID, videos.DownloadedResult{MediaPath: mediaPath}); err != nil {
		panic(err)
	}
}

func newChannelsDeleteServer(t *testing.T) *channelsDeleteHarness {
	t.Helper()
	db := openTestDB(t)
	channelsStore := channels.New(db)
	videosStore := videos.New(db)
	jobsStore := jobs.New(db)
	worker := newRecordingWorker()
	// A real media root so the delete path's file removal is actually
	// exercised: with MediaDir unset, SafeMediaPath rejects every path and
	// RemoveVideoFiles silently no-ops, so a dropped removal call would go
	// unnoticed.
	mediaDir := t.TempDir()
	deps := Deps{
		Sessions: testSessions(t),
		Settings: settings.New(db),
		Channels: channelsStore,
		Videos:   videosStore,
		Jobs:     jobsStore,
		Worker:   worker,
		MediaDir: mediaDir,
		DevAuthClaims: auth.Claims{
			Subject:           "dev-tester",
			PreferredUsername: "dev",
			Email:             "dev@example.local",
			Name:              "Dev Tester",
		},
	}
	return &channelsDeleteHarness{
		Handler:  New(deps),
		channels: channelsStore,
		videos:   videosStore,
		jobs:     jobsStore,
		worker:   worker,
		mediaDir: mediaDir,
	}
}

func doDelete(t *testing.T, h http.Handler, path string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(http.MethodDelete, path, nil)
	req.AddCookie(loginAndGetCookie(t, h))
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

// TestChannelsDelete_cacheOnlyRow_404 asserts a channel that exists only as a
// metadata cache entry — nothing downloaded from it — cannot be deleted.
// DeleteCascade destroys every video belonging to a channel, including
// favorited ones, and such a row never appears in the Channels list at all, so
// a delete reaching it could only ever be a mistake.
//
// A queued video is seeded on purpose: the guard asks whether the channel has
// a DOWNLOADED video, and a row that merely exists in videos must not be
// enough to unlock the delete.
func TestChannelsDelete_cacheOnlyRow_404(t *testing.T) {
	deps := channelsTestDeps(t, &testResolver{info: ytdlp.ChannelInfo{UCID: "UCx", Name: "X"}})
	h := New(deps)
	if err := deps.Channels.Upsert(channels.Channel{ID: "UCcache", Name: "Cache Only"}); err != nil {
		t.Fatalf("seed cache row: %v", err)
	}
	if err := deps.Videos.Upsert(videos.Video{ID: "v1", ChannelID: "UCcache", Status: "queued"}); err != nil {
		t.Fatalf("seed queued video: %v", err)
	}

	req := httptest.NewRequest(http.MethodDelete, "/api/channels/UCcache", nil)
	req.AddCookie(loginAndGetCookie(t, h))
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)

	if rec.Code != http.StatusNotFound {
		t.Fatalf("status = %d, want 404; body = %s", rec.Code, rec.Body.String())
	}
	c, err := deps.Channels.Get("UCcache")
	if err != nil {
		t.Fatalf("get: %v", err)
	}
	if c == nil {
		t.Fatal("delete removed a cache-only channel row")
	}
	v, err := deps.Videos.Get("v1")
	if err != nil {
		t.Fatalf("get video: %v", err)
	}
	if v == nil {
		t.Fatal("delete destroyed the cache-only channel's video row")
	}
}

// TestChannelsSubscribe_cacheOnlyRow_404 asserts subscribing requires an
// explicitly added channel — a cache row is not enough, or visiting a
// channel page would make it subscribable without ever adding it.
func TestChannelsSubscribe_cacheOnlyRow_404(t *testing.T) {
	deps := channelsTestDeps(t, &testResolver{info: ytdlp.ChannelInfo{UCID: "UCx", Name: "X"}})
	h := New(deps)
	if err := deps.Channels.Upsert(channels.Channel{ID: "UCcache", Name: "Cache Only"}); err != nil {
		t.Fatalf("seed cache row: %v", err)
	}

	rec := postJSON(t, h, "/api/channels/UCcache/subscribe", nil)
	if rec.Code != http.StatusNotFound {
		t.Fatalf("status = %d, want 404; body = %s", rec.Code, rec.Body.String())
	}
}

// TestChannelsDelete_cancelsAndCascades asserts DELETE /api/channels/{id}
// cancels any active job for the channel's videos (killing a live download)
// and then removes the channel and everything belonging to it.
func TestChannelsDelete_cancelsAndCascades(t *testing.T) {
	h := newChannelsDeleteServer(t)
	h.seedChannel("UC1")
	// A real media file under MediaDir, referenced by a relative path, so the
	// delete must actually unlink it — not just drop the row.
	relPath := filepath.Join("UC1", "v1.mp4")
	mediaFile := filepath.Join(h.mediaDir, relPath)
	if err := os.MkdirAll(filepath.Dir(mediaFile), 0o755); err != nil {
		t.Fatalf("mkdir media dir: %v", err)
	}
	if err := os.WriteFile(mediaFile, []byte("data"), 0o644); err != nil {
		t.Fatalf("write media file: %v", err)
	}
	h.seedDownloadedVideo("UC1", "v1", relPath)
	jid, _ := h.jobs.Enqueue("v1", 0) // pending job for a channel video

	rr := doDelete(t, h, "/api/channels/UC1")
	if rr.Code != http.StatusOK {
		t.Fatalf("status = %d body=%s", rr.Code, rr.Body.String())
	}
	if !h.worker.canceled[jid] {
		t.Fatalf("worker.Cancel(%d) was not called", jid)
	}
	if c, _ := h.channels.Get("UC1"); c != nil {
		t.Fatal("channel still present after delete")
	}
	if _, err := os.Stat(mediaFile); !os.IsNotExist(err) {
		t.Fatalf("media file still on disk after delete: stat err = %v, want not-exist", err)
	}
}

// TestPending_listDownloadIgnore covers the full pending lifecycle: a scan's
// pending entries appear in GET /api/pending, downloading one promotes it
// to a queued videos row plus a manual-priority job and drops it from the
// pending list, and ignoring another also drops it from the pending list
// without ever creating a videos row.
func TestPending_listDownloadIgnore(t *testing.T) {
	h := newPendingTestServer(t)
	h.seedChannel("UC1")
	if err := h.ledger.Insert(channelvideos.Entry{VideoID: "p1", ChannelID: "UC1", Title: "A", URL: "https://www.youtube.com/watch?v=p1", DurationSeconds: 600, State: "pending"}); err != nil {
		t.Fatalf("insert p1: %v", err)
	}
	if err := h.ledger.Insert(channelvideos.Entry{VideoID: "p2", ChannelID: "UC1", Title: "B", URL: "https://www.youtube.com/watch?v=p2", DurationSeconds: 600, State: "pending"}); err != nil {
		t.Fatalf("insert p2: %v", err)
	}

	if body := getJSON(t, h, "/api/pending"); !strings.Contains(body, "p1") || !strings.Contains(body, "p2") {
		t.Fatalf("pending list = %s", body)
	}
	// Download p1 -> videos row queued + job at priority 10 + ledger no longer pending.
	if rr := postJSON(t, h, "/api/pending/p1/download", nil); rr.Code != http.StatusOK {
		t.Fatalf("download status = %d", rr.Code)
	}
	v, _ := h.videos.Get("p1")
	if v == nil || v.Status != "queued" {
		t.Fatalf("p1 video = %+v", v)
	}
	jl, _ := h.jobs.ListQueue(100)
	if len(jl) != 1 || jl[0].VideoID != "p1" || jl[0].Priority != 10 {
		t.Fatalf("jobs = %+v", jl)
	}
	// Ignore p2 -> gone from pending.
	if rr := postJSON(t, h, "/api/pending/p2/ignore", nil); rr.Code != http.StatusOK {
		t.Fatalf("ignore status = %d", rr.Code)
	}
	if body := getJSON(t, h, "/api/pending"); strings.Contains(body, "p2") || strings.Contains(body, "p1") {
		t.Fatalf("pending should be empty: %s", body)
	}
}

// TestPendingDownload_notPending_404 asserts downloading a video id that
// isn't in the ledger at all — or sits in a state no page offers this from —
// is a clean 404, not a silent success or a 500.
func TestPendingDownload_notPending_404(t *testing.T) {
	h := newPendingTestServer(t)
	rr := postJSON(t, h, "/api/pending/nope/download", nil)
	if rr.Code != http.StatusNotFound {
		t.Fatalf("download unknown id status = %d, want 404, body=%s", rr.Code, rr.Body.String())
	}

	h.seedChannel("UC1")
	if err := h.ledger.Insert(channelvideos.Entry{
		VideoID: "seen1", ChannelID: "UC1", Title: "A",
		URL: "https://www.youtube.com/watch?v=seen1", State: "seen",
	}); err != nil {
		t.Fatalf("insert: %v", err)
	}
	if rr := postJSON(t, h, "/api/pending/seen1/download", nil); rr.Code != http.StatusNotFound {
		t.Fatalf("download a 'seen' row status = %d, want 404", rr.Code)
	}
}

// TestPendingDownload_alreadyDownloaded_noDuplicate proves FIX 4: a video that
// was already downloaded while still sitting on the Pending list must NOT be
// re-enqueued on Download-now. Instead it is cleared from Pending and reported
// as already downloaded, with no new job created.
func TestPendingDownload_alreadyDownloaded_noDuplicate(t *testing.T) {
	h := newPendingTestServer(t)
	h.seedChannel("UC1")
	// A downloaded videos row for the same id that a pending ledger row points at.
	if err := h.videos.Upsert(videos.Video{ID: "p1", URL: "https://www.youtube.com/watch?v=p1", ChannelID: "UC1"}); err != nil {
		t.Fatalf("upsert video: %v", err)
	}
	if err := h.videos.SetDownloaded("p1", videos.DownloadedResult{MediaPath: "/tmp/p1.mp4"}); err != nil {
		t.Fatalf("set downloaded: %v", err)
	}
	if err := h.ledger.Insert(channelvideos.Entry{VideoID: "p1", ChannelID: "UC1", Title: "A", URL: "https://www.youtube.com/watch?v=p1", DurationSeconds: 600, State: "pending"}); err != nil {
		t.Fatalf("insert p1: %v", err)
	}

	rr := postJSON(t, h, "/api/pending/p1/download", nil)
	if rr.Code != http.StatusOK {
		t.Fatalf("download status = %d body=%s", rr.Code, rr.Body.String())
	}
	if !strings.Contains(rr.Body.String(), "already_downloaded") {
		t.Fatalf("body = %s, want already_downloaded", rr.Body.String())
	}
	// No new job may have been enqueued.
	if jl, _ := h.jobs.ListQueue(100); len(jl) != 0 {
		t.Fatalf("jobs = %+v, want none (already-downloaded must not re-enqueue)", jl)
	}
	// The video row must remain 'downloaded' (not flipped back to queued).
	if v, _ := h.videos.Get("p1"); v == nil || v.Status != "downloaded" {
		t.Fatalf("video = %+v, want status downloaded", v)
	}
	// It must be cleared from Pending.
	if body := getJSON(t, h, "/api/pending"); strings.Contains(body, "p1") {
		t.Fatalf("p1 should be cleared from pending: %s", body)
	}
}

// TestChannelDetail_unresolvedChannel_triggersOneResolve asserts visiting an
// uncached channel schedules exactly one metadata fetch, and that a second
// visit does not fetch again. Without the second assertion a permanently
// unresolvable channel would hit YouTube on every page load.
func TestChannelDetail_unresolvedChannel_triggersOneResolve(t *testing.T) {
	resolver := &testResolver{info: ytdlp.ChannelInfo{UCID: "UCloose", Name: "Deep Field Radio"}}
	deps := channelsTestDeps(t, resolver)
	done := make(chan struct{}, 4)
	deps.OnChannelResolved = func(string) { done <- struct{}{} }
	h := New(deps)
	seedVideoRow(t, deps, "v1", "UCloose", "Deep Field Radio")

	getJSON(t, h, "/api/channels/UCloose")
	waittest.Recv(t, "background resolve completed", done)
	if resolver.calls != 1 {
		t.Fatalf("resolver.calls = %d, want 1", resolver.calls)
	}

	getJSON(t, h, "/api/channels/UCloose")
	select {
	case <-done:
		t.Fatal("second visit resolved again; resolved_at should suppress it")
	case <-time.After(300 * time.Millisecond):
	}
	if resolver.calls != 1 {
		t.Fatalf("resolver.calls = %d after second visit, want still 1", resolver.calls)
	}
}

// TestChannelRefresh_reResolvesAStuckChannel is the #106 recovery path: a
// channel whose earlier resolve failed (resolved_at stamped, resolve_ok=0,
// blank metadata) is re-read on demand, bypassing the resolved_at gate that
// otherwise treats a failure as final and — for an unsubscribed channel —
// leaves no way back.
func TestChannelRefresh_reResolvesAStuckChannel(t *testing.T) {
	resolver := &testResolver{info: ytdlp.ChannelInfo{UCID: "UCstuck", Name: "Recovered Name"}}
	deps := channelsTestDeps(t, resolver)
	h := New(deps)
	// A prior failed resolve: resolved_at set, resolve_ok still 0, no name.
	if err := deps.Channels.Upsert(channels.Channel{ID: "UCstuck", ResolvedAt: "2026-01-01 00:00:00"}); err != nil {
		t.Fatalf("seed: %v", err)
	}

	rec := postJSON(t, h, "/api/channels/UCstuck/refresh", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("refresh status = %d, body = %s", rec.Code, rec.Body.String())
	}
	if resolver.calls != 1 {
		t.Fatalf("resolver.calls = %d, want 1", resolver.calls)
	}
	c, err := deps.Channels.Get("UCstuck")
	if err != nil {
		t.Fatalf("get: %v", err)
	}
	if c == nil || c.Name != "Recovered Name" || !c.ResolveOk {
		t.Fatalf("channel not recovered by refresh: %+v", c)
	}
}

// TestChannelRefresh_artInTheBackground: the request answers once the metadata
// is stored; the avatar and banner are each a turn in the YouTube queue, so
// they are fetched after the response, never while the person waits.
func TestChannelRefresh_artInTheBackground(t *testing.T) {
	release := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		<-release
		w.Header().Set("Content-Type", "image/jpeg")
		_, _ = w.Write([]byte("\xff\xd8\xff art"))
	}))
	defer srv.Close()
	defer close(release)

	deps, _ := channelImageTestDeps(t, &testResolver{info: ytdlp.ChannelInfo{
		UCID: "UCart", Name: "Art", AvatarURL: srv.URL + "/a", BannerURL: srv.URL + "/b",
	}})
	artDone := make(chan string, 1)
	deps.OnChannelArt = func(id string) { artDone <- id }
	h := New(deps)
	if err := deps.Channels.Upsert(channels.Channel{ID: "UCart", Name: "Art"}); err != nil {
		t.Fatalf("seed: %v", err)
	}

	answered := make(chan int, 1)
	// Logged in here: postJSON logs in itself and can t.Fatalf, which must not
	// run on a goroutine other than the test's.
	cookie := loginAndGetCookie(t, h)
	go func() { answered <- postJSONWithCookie(t, h, cookie, "/api/channels/UCart/refresh", nil).Code }()
	if code := waittest.Recv(t, "refresh answered without waiting for the artwork", answered); code != http.StatusOK {
		t.Fatalf("refresh status = %d", code)
	}

	hung := time.NewTimer(waittest.HangGuard)
	defer hung.Stop()
	for _, kind := range []string{"avatar", "banner"} {
		select {
		case release <- struct{}{}:
		case <-artDone:
			// The fetch failed before it reached the server, which then never
			// takes the release.
			t.Fatalf("background art fetch ended without requesting the %s", kind)
		case <-hung.C:
			t.Fatalf("the %s was not requested within %s", kind, waittest.HangGuard)
		}
	}
	waittest.Recv(t, "background art fetch finished", artDone)
	if img, err := deps.Channels.GetImage("UCart", channels.ImageAvatar); err != nil || img == nil {
		t.Fatalf("avatar not stored after the refresh: %v, %v", img, err)
	}
}

// TestChannelRefresh_unknownID_404 asserts refreshing an id that names nothing
// 404s rather than creating a phantom row (the failure path writes a bare row,
// so an unguarded refresh of a made-up id would conjure one).
func TestChannelRefresh_unknownID_404(t *testing.T) {
	resolver := &testResolver{info: ytdlp.ChannelInfo{UCID: "UCnope", Name: "Nope"}}
	h := New(channelsTestDeps(t, resolver))

	rec := postJSON(t, h, "/api/channels/UCnope/refresh", nil)
	if rec.Code != http.StatusNotFound {
		t.Fatalf("status = %d, want 404; body = %s", rec.Code, rec.Body.String())
	}
	if resolver.calls != 0 {
		t.Fatalf("resolver.calls = %d; a made-up id must not be resolved", resolver.calls)
	}
}

// TestChannelRefresh_noCookie_409 maps the resolver's no-cookie error to 409 so
// the UI can tell the user to refresh their YouTube cookie rather than surface a
// raw gateway failure.
func TestChannelRefresh_noCookie_409(t *testing.T) {
	resolver := &testResolver{err: ytdlp.ErrNoCookie}
	deps := channelsTestDeps(t, resolver)
	h := New(deps)
	seedVideoRow(t, deps, "v1", "UCnocookie", "Known From Videos")

	rec := postJSON(t, h, "/api/channels/UCnocookie/refresh", nil)
	if rec.Code != http.StatusConflict {
		t.Fatalf("status = %d, want 409; body = %s", rec.Code, rec.Body.String())
	}
}

// seedChannelAndPending adds a channel and inserts one pending ledger row
// for it directly, without going through the resolver/scan machinery.
func seedChannelAndPending(t *testing.T, deps Deps, channelID, videoID string) {
	t.Helper()
	if err := deps.Channels.Upsert(channels.Channel{ID: channelID, Name: channelID}); err != nil {
		t.Fatalf("seed channel: %v", err)
	}
	_, err := deps.Channels.DB().Exec(
		`INSERT INTO channel_videos (video_id, channel_id, title, url, state) VALUES (?, ?, ?, ?, 'pending')`,
		videoID, channelID, "title "+videoID, "https://y/"+videoID)
	if err != nil {
		t.Fatalf("seed pending: %v", err)
	}
}

// TestChannelScan_setsNextScanAt asserts "scan now" is exactly one update:
// the scheduler polls ClaimDue(now), so moving next_scan_at into the past is
// the whole mechanism.
func TestChannelScan_setsNextScanAt(t *testing.T) {
	deps := channelsTestDeps(t, &testResolver{info: ytdlp.ChannelInfo{UCID: "UCs", Name: "S"}})
	h := New(deps)
	if rec := postJSON(t, h, "/api/channels", map[string]any{"url": "https://www.youtube.com/@s", "subscribe": true}); rec.Code != http.StatusCreated {
		t.Fatalf("setup: %d %s", rec.Code, rec.Body.String())
	}
	// A fresh test DB has cookie_status='absent', which the scan gate treats
	// the same as an expired cookie. This test exercises the happy path, so
	// mark the cookie valid the way a real machine push would.
	if err := deps.Settings.SetCookie(context.Background(), "", "valid"); err != nil {
		t.Fatalf("seed valid cookie: %v", err)
	}
	future := time.Now().UTC().Add(6 * time.Hour).Format(store.TimeLayout)
	if err := deps.Channels.Backoff("UCs", future); err != nil {
		t.Fatalf("push scan into the future: %v", err)
	}

	rec := postJSON(t, h, "/api/channels/UCs/scan", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d body = %s", rec.Code, rec.Body.String())
	}
	sub, err := deps.Channels.GetSubscription("UCs")
	if err != nil {
		t.Fatalf("get subscription: %v", err)
	}
	if sub.NextScanAt >= future {
		t.Fatalf("next_scan_at = %q, want moved earlier than %q", sub.NextScanAt, future)
	}
	// End to end: the scheduler picks channels up via ClaimDue(now), so prove
	// the channel is actually claimable now — not merely that the timestamp
	// moved earlier than +6h. A wrong-but-still-future offset would pass the
	// check above yet leave the channel unclaimable, silently doing nothing.
	now := time.Now().UTC().Format(store.TimeLayout)
	claimed, err := deps.Channels.ClaimDue(now)
	if err != nil {
		t.Fatalf("ClaimDue: %v", err)
	}
	if claimed == nil || claimed.ChannelID != "UCs" {
		t.Fatalf("ClaimDue(%q) = %+v, want the UCs subscription due now", now, claimed)
	}
	// The marker is what earns this pass an activity row even when it finds
	// nothing — without it the click stays invisible, which is the whole bug.
	if claimed.ScanRequestedAt == "" {
		t.Fatal("scan_requested_at not set; the scan would run without owing the user a receipt")
	}
}

// TestChannelScan_allowAnonymous_notBlockedByMissingCookie pins the gate to the
// scheduler's own: with the dev-only anonymous flag on, the loop scans happily
// without a cookie, so reporting the click as blocked would be a lie.
func TestChannelScan_allowAnonymous_notBlockedByMissingCookie(t *testing.T) {
	deps := channelsTestDeps(t, &testResolver{info: ytdlp.ChannelInfo{UCID: "UCan", Name: "A"}})
	deps.AllowAnonymous = true
	h := New(deps)
	if rec := postJSON(t, h, "/api/channels", map[string]any{"url": "https://www.youtube.com/@a", "subscribe": true}); rec.Code != http.StatusCreated {
		t.Fatalf("setup: %d %s", rec.Code, rec.Body.String())
	}
	// Left at the fresh-DB default of 'absent' on purpose: that is exactly the
	// state the scheduler tolerates when AllowAnonymous is set.
	rec := postJSON(t, h, "/api/channels/UCan/scan", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d body = %s", rec.Code, rec.Body.String())
	}
	var body map[string]string
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if body["status"] != "scheduled" {
		t.Fatalf("status = %q (reason %q), want scheduled", body["status"], body["reason"])
	}
}

// TestChannelScan_notSubscribed_400 asserts there is nothing to schedule for
// a channel with no subscription, rather than a silent success.
func TestChannelScan_notSubscribed_400(t *testing.T) {
	deps := channelsTestDeps(t, &testResolver{info: ytdlp.ChannelInfo{UCID: "UCt", Name: "T"}})
	h := New(deps)
	if rec := postJSON(t, h, "/api/channels", map[string]any{"url": "https://www.youtube.com/@t"}); rec.Code != http.StatusCreated {
		t.Fatalf("setup: %d", rec.Code)
	}
	rec := postJSON(t, h, "/api/channels/UCt/scan", nil)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400; body %s", rec.Code, rec.Body.String())
	}
}

// TestChannelScan_cookieInvalid_blocked asserts the endpoint is honest when
// the scheduler's own cookie gate would silently swallow the scan: it
// reports 200 {"status":"blocked","reason":...} with a reason the user can
// read, rather than "scheduled" for a scan that will never actually run.
func TestChannelScan_cookieInvalid_blocked(t *testing.T) {
	deps := channelsTestDeps(t, &testResolver{info: ytdlp.ChannelInfo{UCID: "UCs", Name: "S"}})
	h := New(deps)
	if rec := postJSON(t, h, "/api/channels", map[string]any{"url": "https://www.youtube.com/@s", "subscribe": true}); rec.Code != http.StatusCreated {
		t.Fatalf("setup: %d %s", rec.Code, rec.Body.String())
	}
	// Fresh test DB: cookie_status defaults to 'absent', so the gate must trip.
	before, err := deps.Channels.GetSubscription("UCs")
	if err != nil {
		t.Fatalf("get subscription: %v", err)
	}

	rec := postJSON(t, h, "/api/channels/UCs/scan", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200; body %s", rec.Code, rec.Body.String())
	}
	var got struct {
		Status string `json:"status"`
		Reason string `json:"reason"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatalf("decode: %v; body %s", err, rec.Body.String())
	}
	if got.Status != "blocked" || got.Reason == "" {
		t.Fatalf("body = %s, want status=blocked with a non-empty reason", rec.Body.String())
	}

	after, err := deps.Channels.GetSubscription("UCs")
	if err != nil {
		t.Fatalf("get subscription: %v", err)
	}
	if after.NextScanAt != before.NextScanAt {
		t.Fatalf("next_scan_at changed on a blocked scan: %q -> %q", before.NextScanAt, after.NextScanAt)
	}
}

// TestChannelScan_youtubePaused_blocked asserts the global YouTube kill
// switch blocks a scan the same honest way an invalid cookie does: 200
// {"status":"blocked"} with the operator's own reason, not a "scheduled"
// response for a scan that will never run.
func TestChannelScan_youtubePaused_blocked(t *testing.T) {
	deps := channelsTestDeps(t, &testResolver{info: ytdlp.ChannelInfo{UCID: "UCs", Name: "S"}})
	h := New(deps)
	if rec := postJSON(t, h, "/api/channels", map[string]any{"url": "https://www.youtube.com/@s", "subscribe": true}); rec.Code != http.StatusCreated {
		t.Fatalf("setup: %d %s", rec.Code, rec.Body.String())
	}
	if err := deps.Settings.SetYoutubePaused(context.Background(), true, "extractor broke"); err != nil {
		t.Fatalf("pause youtube: %v", err)
	}

	rec := postJSON(t, h, "/api/channels/UCs/scan", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200; body %s", rec.Code, rec.Body.String())
	}
	var got struct {
		Status string `json:"status"`
		Reason string `json:"reason"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatalf("decode: %v; body %s", err, rec.Body.String())
	}
	if got.Status != "blocked" || !strings.Contains(got.Reason, "extractor broke") {
		t.Fatalf("body = %s, want status=blocked with the pause reason", rec.Body.String())
	}
}

// TestPendingList_neverShipsTheRemoteThumbnail asserts the scan's YouTube
// thumbnail URL stays server-side. The browser must never load a YouTube host;
// the poster comes from /api/pending/{id}/thumbnail, and a URL the client never
// receives is one no component can put in an <img>.
func TestPendingList_neverShipsTheRemoteThumbnail(t *testing.T) {
	deps := channelsTestDeps(t, &testResolver{})
	h := New(deps)
	seedChannelAndPending(t, deps, "UCa", "va")
	if _, err := deps.Channels.DB().Exec(
		`UPDATE channel_videos SET thumbnail_url = 'https://i.ytimg.com/vi/va/hq720.jpg' WHERE video_id = 'va'`); err != nil {
		t.Fatalf("seed thumbnail: %v", err)
	}

	for _, path := range []string{"/api/pending", "/api/pending?channel=UCa"} {
		body := getJSON(t, h, path)
		if !strings.Contains(body, `"video_id":"va"`) {
			t.Fatalf("%s: item missing: %s", path, body)
		}
		if strings.Contains(body, "thumbnail_url") || strings.Contains(body, "ytimg") {
			t.Fatalf("%s: remote thumbnail leaked to the client: %s", path, body)
		}
	}
}

// channelsListTestHarness wires the channels API against a store whose raw
// db handle is also exposed, so dormancy tests can seed channel_videos
// discovered_at timestamps directly — the channels API itself has no writer
// for that table.
type channelsListTestHarness struct {
	http.Handler
	channels *channels.Store
}

func newChannelsListTestServer(t *testing.T, resolver ChannelResolver) *channelsListTestHarness {
	t.Helper()
	db := openTestDB(t)
	channelsStore := channels.New(db)
	deps := Deps{
		Sessions:        testSessions(t),
		Settings:        settings.New(db),
		Channels:        channelsStore,
		ChannelResolver: resolver,
		DevAuthClaims: auth.Claims{
			Subject:           "dev-tester",
			PreferredUsername: "dev",
			Email:             "dev@example.local",
			Name:              "Dev Tester",
		},
	}
	return &channelsListTestHarness{Handler: New(deps), channels: channelsStore}
}

// mustExecDB runs a statement against the raw db handle, failing the test on
// error. Mirrors internal/channels/store_test.go's mustExec — duplicated
// here because that helper is unexported in a different package.
func mustExecDB(t *testing.T, db *sql.DB, query string, args ...any) {
	t.Helper()
	if _, err := db.Exec(query, args...); err != nil {
		t.Fatalf("exec %q: %v", query, err)
	}
}

// TestChannelsList_includesDormantFields asserts GET /api/channels reports
// dormant:true plus a populated last_video_at for a subscribed channel whose
// most recent discovery is far outside DormantAfter, and dormant:false for a
// healthy one. The seeded timestamps are deliberately years (not months)
// apart from "now" so the test can never flake against the real DormantAfter
// boundary regardless of what day it runs.
func TestChannelsList_includesDormantFields(t *testing.T) {
	h := newChannelsListTestServer(t, &testResolver{})
	if err := h.channels.Upsert(channels.Channel{ID: "UCdormant", Name: "Dormant"}); err != nil {
		t.Fatal(err)
	}
	// channels rows are a metadata cache now; adding is explicit.
	if err := h.channels.MarkAdded("UCdormant", "2000-01-01 00:00:00"); err != nil {
		t.Fatal(err)
	}
	if err := h.channels.Subscribe("UCdormant", "2000-01-01 00:00:00"); err != nil {
		t.Fatal(err)
	}
	if err := h.channels.Upsert(channels.Channel{ID: "UChealthy", Name: "Healthy"}); err != nil {
		t.Fatal(err)
	}
	// channels rows are a metadata cache now; adding is explicit.
	if err := h.channels.MarkAdded("UChealthy", "2000-01-01 00:00:00"); err != nil {
		t.Fatal(err)
	}
	if err := h.channels.Subscribe("UChealthy", "2000-01-01 00:00:00"); err != nil {
		t.Fatal(err)
	}
	db := h.channels.DB()
	mustExecDB(t, db, `INSERT INTO channel_videos (video_id, channel_id, state, discovered_at) VALUES ('v1','UCdormant','seen','2020-01-01 00:00:00')`)
	mustExecDB(t, db, `INSERT INTO channel_videos (video_id, channel_id, state, discovered_at) VALUES ('v2','UChealthy','seen', datetime('now'))`)

	body := getJSON(t, h, "/api/channels?filter=subscribed")
	var items []struct {
		ID          string `json:"id"`
		Dormant     bool   `json:"dormant"`
		LastVideoAt string `json:"last_video_at"`
	}
	if err := json.Unmarshal([]byte(body), &items); err != nil {
		t.Fatalf("decode: %v body=%s", err, body)
	}
	byID := map[string]bool{}
	lastVideoAt := map[string]string{}
	for _, it := range items {
		byID[it.ID] = it.Dormant
		lastVideoAt[it.ID] = it.LastVideoAt
	}
	if dormant, ok := byID["UCdormant"]; !ok || !dormant {
		t.Fatalf("UCdormant dormant = %v (present=%v), want true: %s", dormant, ok, body)
	}
	if lastVideoAt["UCdormant"] == "" {
		t.Fatalf("UCdormant last_video_at empty, want populated: %s", body)
	}
	if dormant, ok := byID["UChealthy"]; !ok || dormant {
		t.Fatalf("UChealthy dormant = %v (present=%v), want false: %s", dormant, ok, body)
	}
}

// TestAutoUnsubscribedList_returnsRecordedChannels asserts GET
// /api/channels/auto-unsubscribed returns a channel peeq auto-unsubscribed,
// with its reason and timestamp.
func TestAutoUnsubscribedList_returnsRecordedChannels(t *testing.T) {
	h := newChannelsListTestServer(t, &testResolver{})
	if err := h.channels.Upsert(channels.Channel{ID: "UCdead", Name: "Dead Channel"}); err != nil {
		t.Fatal(err)
	}
	// channels rows are a metadata cache now; adding is explicit.
	if err := h.channels.MarkAdded("UCdead", "2000-01-01 00:00:00"); err != nil {
		t.Fatal(err)
	}
	if err := h.channels.Subscribe("UCdead", "2000-01-01 00:00:00"); err != nil {
		t.Fatal(err)
	}
	if err := h.channels.AutoUnsubscribe("UCdead", channels.ReasonDeleted, "2026-07-20 12:00:00"); err != nil {
		t.Fatal(err)
	}

	body := getJSON(t, h, "/api/channels/auto-unsubscribed")
	if !strings.Contains(body, "UCdead") || !strings.Contains(body, channels.ReasonDeleted) || !strings.Contains(body, "2026-07-20 12:00:00") {
		t.Fatalf("auto-unsubscribed list = %s", body)
	}
}

// TestDismissDormant_removesChannelFromDormantSet asserts a POST to
// dismiss-dormant makes the channel stop reporting dormant:true.
func TestDismissDormant_removesChannelFromDormantSet(t *testing.T) {
	h := newChannelsListTestServer(t, &testResolver{})
	if err := h.channels.Upsert(channels.Channel{ID: "UCdormant", Name: "Dormant"}); err != nil {
		t.Fatal(err)
	}
	// channels rows are a metadata cache now; adding is explicit.
	if err := h.channels.MarkAdded("UCdormant", "2000-01-01 00:00:00"); err != nil {
		t.Fatal(err)
	}
	if err := h.channels.Subscribe("UCdormant", "2000-01-01 00:00:00"); err != nil {
		t.Fatal(err)
	}
	mustExecDB(t, h.channels.DB(), `INSERT INTO channel_videos (video_id, channel_id, state, discovered_at) VALUES ('v1','UCdormant','seen','2020-01-01 00:00:00')`)

	before := getJSON(t, h, "/api/channels?filter=subscribed")
	if !strings.Contains(before, `"dormant":true`) {
		t.Fatalf("precondition: channel not reported dormant: %s", before)
	}

	rr := postJSON(t, h, "/api/channels/UCdormant/dismiss-dormant", nil)
	if rr.Code != http.StatusOK {
		t.Fatalf("dismiss-dormant status = %d body=%s", rr.Code, rr.Body.String())
	}

	after := getJSON(t, h, "/api/channels?filter=subscribed")
	if strings.Contains(after, `"dormant":true`) {
		t.Fatalf("channel still reported dormant after dismiss: %s", after)
	}
}

// TestResubscribe_restoresSubscriptionAndClearsRecord asserts POST
// .../resubscribe re-subscribes an auto-unsubscribed channel AND clears its
// auto-unsubscribe record.
func TestResubscribe_restoresSubscriptionAndClearsRecord(t *testing.T) {
	h := newChannelsListTestServer(t, &testResolver{})
	if err := h.channels.Upsert(channels.Channel{ID: "UCdead", Name: "Dead"}); err != nil {
		t.Fatal(err)
	}
	// channels rows are a metadata cache now; adding is explicit.
	if err := h.channels.MarkAdded("UCdead", "2000-01-01 00:00:00"); err != nil {
		t.Fatal(err)
	}
	if err := h.channels.Subscribe("UCdead", "2000-01-01 00:00:00"); err != nil {
		t.Fatal(err)
	}
	if err := h.channels.AutoUnsubscribe("UCdead", channels.ReasonDeleted, "2026-07-20 12:00:00"); err != nil {
		t.Fatal(err)
	}

	rr := postJSON(t, h, "/api/channels/UCdead/resubscribe", nil)
	if rr.Code != http.StatusOK {
		t.Fatalf("resubscribe status = %d body=%s", rr.Code, rr.Body.String())
	}

	subscribed := getJSON(t, h, "/api/channels?filter=subscribed")
	if !strings.Contains(subscribed, "UCdead") {
		t.Fatalf("channel not resubscribed: %s", subscribed)
	}
	auList := getJSON(t, h, "/api/channels/auto-unsubscribed")
	if strings.Contains(auList, "UCdead") {
		t.Fatalf("channel still in auto-unsubscribed list after resubscribe: %s", auList)
	}
}

// channelImageTestDeps is channelsTestDeps but also configures MediaDir, so
// a test can seed a real avatar/banner file on disk for the image endpoints.
func channelImageTestDeps(t *testing.T, resolver ChannelResolver) (Deps, string) {
	t.Helper()
	deps := channelsTestDeps(t, resolver)
	deps.MediaDir = t.TempDir()
	deps.Images = media.FetchImageBytes
	return deps, deps.MediaDir
}

// TestChannelAvatar_servesStoredImage asserts a stored avatar is served
// byte-for-byte from the row, mirroring how video thumbnails work.
func TestChannelAvatar_servesStoredImage(t *testing.T) {
	deps, _ := channelImageTestDeps(t, &testResolver{})
	content := []byte("fake avatar bytes")
	if err := deps.Channels.Upsert(channels.Channel{ID: "UCx", Name: "X"}); err != nil {
		t.Fatalf("seed channel: %v", err)
	}
	if err := deps.Channels.SetImage("UCx", channels.ImageAvatar, "image/jpeg", content); err != nil {
		t.Fatalf("store avatar: %v", err)
	}
	h := New(deps)
	cookie := loginAndGetCookie(t, h)

	rec := doReq(t, h, cookie, http.MethodGet, "/api/channels/UCx/avatar", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, body = %s", rec.Code, rec.Body.String())
	}
	if got := rec.Body.String(); got != string(content) {
		t.Fatalf("body = %q, want %q", got, string(content))
	}
}

// TestChannelAvatar_noAvatar_404 asserts a channel that exists but has never
// had an avatar cached (AvatarPath empty) is a 404, not an empty 200.
func TestChannelAvatar_noAvatar_404(t *testing.T) {
	deps, _ := channelImageTestDeps(t, &testResolver{})
	if err := deps.Channels.Upsert(channels.Channel{ID: "UCx", Name: "X"}); err != nil {
		t.Fatalf("seed channel: %v", err)
	}
	h := New(deps)
	cookie := loginAndGetCookie(t, h)

	rec := doReq(t, h, cookie, http.MethodGet, "/api/channels/UCx/avatar", nil)
	if rec.Code != http.StatusNotFound {
		t.Fatalf("status = %d, want 404, body = %s", rec.Code, rec.Body.String())
	}
}

func TestChannelDetail_publishesYouTubeFacts(t *testing.T) {
	deps := channelsTestDeps(t, &testResolver{})
	h := New(deps)
	if err := deps.Channels.SaveResolved(channels.Channel{
		ID: "UCa", Name: "Uncanny", Handle: "@uncanny",
		Subscribers: 7240000, Verified: true, ResolvedAt: "2026-07-21 06:00:00",
	}); err != nil {
		t.Fatalf("seed: %v", err)
	}

	body := getJSON(t, h, "/api/channels/UCa")
	for _, want := range []string{
		`"subscribers":7240000`, `"verified":true`,
		`"resolved_at":"2026-07-21 06:00:00"`, `"resolve_ok":true`, `"gone":false`,
	} {
		if !strings.Contains(body, want) {
			t.Fatalf("want %s in %s", want, body)
		}
	}
}

// seedPendingThumbCache stores a fake cached poster for videoID on its ledger
// row, so the serve endpoint can be exercised without any outbound fetch.
// Returns the bytes stored.
func (h *pendingTestHarness) seedPendingThumbCache(t *testing.T, videoID string) []byte {
	t.Helper()
	body := []byte("\xff\xd8\xff cached jpeg")
	if err := h.ledger.SetThumbnail(videoID, "image/jpeg", body); err != nil {
		t.Fatalf("store cache: %v", err)
	}
	return body
}

func (h *pendingTestHarness) getRaw(t *testing.T, path string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(http.MethodGet, path, nil)
	req.AddCookie(loginAndGetCookie(t, h))
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

// TestPendingThumbnail_servesCachedFile asserts a pending video with a cached
// thumbnail on disk is served straight off local disk (no network), so the
// browser never talks to i.ytimg.com.
func TestPendingThumbnail_servesCachedFile(t *testing.T) {
	h := newPendingTestServer(t)
	h.seedChannel("UC1")
	if err := h.ledger.Insert(channelvideos.Entry{VideoID: "pt1", ChannelID: "UC1", Title: "A", URL: "https://www.youtube.com/watch?v=pt1", State: "pending"}); err != nil {
		t.Fatalf("insert: %v", err)
	}
	want := h.seedPendingThumbCache(t, "pt1")

	rec := h.getRaw(t, "/api/pending/pt1/thumbnail")
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, body = %s", rec.Code, rec.Body.String())
	}
	if rec.Body.String() != string(want) {
		t.Fatalf("body = %q, want the cached bytes", rec.Body.String())
	}
	if cc := rec.Header().Get("Cache-Control"); cc == "" {
		t.Fatal("no Cache-Control header on a served thumbnail")
	}
}

// TestPendingThumbnail_notPending_404 asserts an UNCACHED ledger row that has
// already left the inbox (ignored/queued/seen) is a 404: it must not drive an
// outbound fetch or re-create the cache that leaving the inbox removed.
func TestPendingThumbnail_notPending_404(t *testing.T) {
	h := newPendingTestServer(t)
	h.seedChannel("UC1")
	if err := h.ledger.Insert(channelvideos.Entry{VideoID: "gone1", ChannelID: "UC1", Title: "A", URL: "https://www.youtube.com/watch?v=gone1", State: "ignored"}); err != nil {
		t.Fatalf("insert: %v", err)
	}
	rec := h.getRaw(t, "/api/pending/gone1/thumbnail")
	if rec.Code != http.StatusNotFound {
		t.Fatalf("status = %d, want 404 for a non-pending row", rec.Code)
	}
}

// TestPendingThumbnail_queuesOnMiss: a poster the row does not have is queued
// for the background fetcher, never fetched on the request — every poster is
// a turn in the YouTube queue, and a page of uncached cards must not hold a
// request open per card. The card gets the placeholder 404 meanwhile.
func TestPendingThumbnail_queuesOnMiss(t *testing.T) {
	var hits int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		atomic.AddInt32(&hits, 1)
		w.Header().Set("Content-Type", "image/jpeg")
		_, _ = w.Write([]byte("\xff\xd8\xff fetched"))
	}))
	defer srv.Close()

	var queued []string
	h := newPendingTestServerWith(t, func(d *Deps) {
		d.QueueThumbnail = func(videoID, url string) bool { queued = append(queued, videoID+" "+url); return true }
	})
	h.seedChannel("UC1")
	if err := h.ledger.Insert(channelvideos.Entry{
		VideoID: "pt9", ChannelID: "UC1", Title: "A", URL: "https://www.youtube.com/watch?v=pt9",
		ThumbnailURL: srv.URL, State: "pending",
	}); err != nil {
		t.Fatalf("insert: %v", err)
	}

	rec := h.getRaw(t, "/api/pending/pt9/thumbnail")
	if rec.Code != http.StatusNotFound {
		t.Fatalf("status = %d, want the placeholder 404", rec.Code)
	}
	// Not cached: the next page load must ask again and get the poster.
	if cc := rec.Header().Get("Cache-Control"); cc != "no-store" {
		t.Fatalf("Cache-Control = %q, want no-store", cc)
	}
	if len(queued) != 1 || queued[0] != "pt9 "+srv.URL {
		t.Fatalf("queued %v, want the poster queued once", queued)
	}
	if n := atomic.LoadInt32(&hits); n != 0 {
		t.Fatalf("origin hit %d times on the request, want 0", n)
	}
}

// TestChannelsDelete_activeJobsError_500 asserts a failure to list the
// channel's active jobs stops the delete before any row goes: a running
// yt-dlp child must not survive the rows it is downloading for. The error
// used to be swallowed, so the cascade ran with nothing cancelled.
func TestChannelsDelete_activeJobsError_500(t *testing.T) {
	logs := captureLogs(t)
	h := newChannelsDeleteServer(t)
	h.seedChannel("UC1")
	h.seedDownloadedVideo("UC1", "v1", "UC1/v1.mp4")
	if _, err := h.channels.DB().Exec(`DROP TABLE download_jobs`); err != nil {
		t.Fatalf("drop download_jobs: %v", err)
	}
	rr := doDelete(t, h, "/api/channels/UC1")
	if rr.Code != http.StatusInternalServerError {
		t.Fatalf("status = %d, want 500, body=%s", rr.Code, rr.Body.String())
	}
	if !strings.Contains(logs.String(), `client_message="delete failed"`) || !strings.Contains(logs.String(), "download_jobs") {
		t.Fatalf("log should carry the cause, got: %s", logs.String())
	}
	if c, _ := h.channels.Get("UC1"); c == nil {
		t.Fatal("channel was deleted although its jobs could not be read")
	}
}

// TestPendingCount pins GET /api/pending/count: the badge's number.
func TestPendingCount(t *testing.T) {
	deps := channelsTestDeps(t, &testResolver{})
	seedChannelAndPending(t, deps, "UC1", "p1")
	seedChannelAndPending(t, deps, "UC1", "p2")
	h := New(deps)
	if body := getJSON(t, h, "/api/pending/count"); strings.TrimSpace(body) != `{"count":2}` {
		t.Fatalf("body = %s", body)
	}
}
