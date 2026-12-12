package retention

import (
	"database/sql"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/trick77/peeq/internal/activity"
	"github.com/trick77/peeq/internal/settings"
	"github.com/trick77/peeq/internal/store"
	"github.com/trick77/peeq/internal/videos"
)

// fakeRecorder captures activity events so a test can assert the silence rule.
type fakeRecorder struct{ events []activity.Event }

func (f *fakeRecorder) Record(e activity.Event) { f.events = append(f.events, e) }

// fakeGuard is a NowPlayingGuard whose active set is controlled directly by
// the test.
type fakeGuard struct {
	active map[string]bool
}

func (g *fakeGuard) IsActive(id string) bool {
	return g.active[id]
}

// harness bundles a Sweeper with the raw db handle (needed to backdate
// watched_at directly — the store's own SetWatched always stamps "now") and
// a fake guard the test controls.
type harness struct {
	sw       *Sweeper
	vs       *videos.Store
	db       *sql.DB
	guard    *fakeGuard
	rec      *fakeRecorder
	mediaDir string
}

func newHarness(t *testing.T, retentionDays int) *harness {
	t.Helper()
	db, err := store.Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatalf("open db: %v", err)
	}
	if err := store.Migrate(t.Context(), db); err != nil {
		t.Fatalf("migrate: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })

	vs := videos.New(db)
	ss := settings.New(db)
	days := retentionDays
	if err := ss.Update(t.Context(), settings.Patch{RetentionDays: &days}); err != nil {
		t.Fatalf("set retention_days: %v", err)
	}

	guard := &fakeGuard{active: map[string]bool{}}
	fixedNow := time.Date(2026, 7, 18, 12, 0, 0, 0, time.UTC)
	mediaDir := t.TempDir()
	rec := &fakeRecorder{}

	sw := New(Deps{
		Videos:   vs,
		Settings: ss,
		MediaDir: mediaDir,
		Guard:    guard,
		Activity: rec,
		Now:      func() time.Time { return fixedNow },
	})
	return &harness{sw: sw, vs: vs, db: db, guard: guard, rec: rec, mediaDir: mediaDir}
}

// backdateWatchedAt overwrites watched_at ("" = NULL) so the test can place
// it relative to the sweeper's fixed clock.
func (h *harness) backdateWatchedAt(t *testing.T, id, watchedAt string) {
	t.Helper()
	var arg any
	if watchedAt != "" {
		arg = watchedAt
	}
	if _, err := h.db.Exec(`UPDATE videos SET watched_at = ? WHERE id = ?`, arg, id); err != nil {
		t.Fatalf("backdate watched_at for %s: %v", id, err)
	}
}

// seedSweepable writes one aged, watched, non-favorite candidate with a real
// media file under MediaDir and returns the file's path.
func seedSweepable(t *testing.T, h *harness, id string) string {
	t.Helper()
	if err := h.vs.Upsert(videos.Video{ID: id, URL: "https://youtu.be/" + id}); err != nil {
		t.Fatalf("upsert %s: %v", id, err)
	}
	mediaPath := filepath.Join(h.mediaDir, id+".mp4")
	if err := os.WriteFile(mediaPath, []byte("fake video bytes"), 0o644); err != nil {
		t.Fatalf("write media file %s: %v", id, err)
	}
	if err := h.vs.SetDownloaded(id, videos.DownloadedResult{MediaPath: mediaPath}); err != nil {
		t.Fatalf("set downloaded %s: %v", id, err)
	}
	if _, err := h.vs.SetWatched(id, true); err != nil {
		t.Fatalf("set watched %s: %v", id, err)
	}
	h.backdateWatchedAt(t, id, "2026-01-01 00:00:00")
	return mediaPath
}

func TestSweepOnce_deletesOnlyWatchedNonFavoriteAgedAndNotPlaying(t *testing.T) {
	h := newHarness(t, 30) // fixed now 2026-07-18 -> cutoff 2026-06-18

	for _, id := range []string{"delete-me", "keep-fav", "keep-unwatched", "keep-playing", "keep-recent"} {
		seedSweepable(t, h, id)
	}
	if err := h.vs.SetFavorite("keep-fav", true); err != nil {
		t.Fatal(err)
	}
	if _, err := h.vs.SetWatched("keep-unwatched", false); err != nil {
		t.Fatal(err)
	}
	h.backdateWatchedAt(t, "keep-unwatched", "")
	h.guard.active["keep-playing"] = true
	h.backdateWatchedAt(t, "keep-recent", "2026-07-10 00:00:00")

	if err := h.sw.SweepOnce(); err != nil {
		t.Fatalf("sweep once: %v", err)
	}

	deleted, err := h.vs.Get("delete-me")
	if err != nil || deleted.Status != "tombstoned" || deleted.MediaPath != "" {
		t.Fatalf("delete-me = %+v err=%v, want tombstoned with media_path cleared", deleted, err)
	}
	if _, err := os.Stat(filepath.Join(h.mediaDir, "delete-me.mp4")); !os.IsNotExist(err) {
		t.Fatalf("delete-me.mp4 still exists on disk (stat err = %v), want removed", err)
	}
	for _, id := range []string{"keep-fav", "keep-unwatched", "keep-playing", "keep-recent"} {
		v, err := h.vs.Get(id)
		if err != nil || v.Status != "downloaded" {
			t.Fatalf("%s = %+v err=%v, want downloaded", id, v, err)
		}
		if _, err := os.Stat(filepath.Join(h.mediaDir, id+".mp4")); err != nil {
			t.Fatalf("%s.mp4 missing on disk after sweep, want kept: %v", id, err)
		}
	}
	// One retention/ok row naming the count; an idle sweep writes none (see
	// the failure test below).
	if len(h.rec.events) != 1 {
		t.Fatalf("recorded %d events, want 1", len(h.rec.events))
	}
	if e := h.rec.events[0]; e.Kind != activity.KindRetention || e.Outcome != activity.OutcomeOK || e.Summary != "reclaimed 1 video" {
		t.Fatalf("event = %+v, want retention/ok reclaimed 1 video", e)
	}
}

// TestSweepOnce_keepsThumbnailAndSubtitleOfTombstonedVideo: the automatic
// tombstone follows the manual DELETE rule — the media file goes, everything
// cheap stays. The transcript is what chunks and embeddings are rebuilt from;
// losing it would make the video permanently unsearchable.
func TestSweepOnce_keepsThumbnailAndSubtitleOfTombstonedVideo(t *testing.T) {
	h := newHarness(t, 30)
	if err := h.vs.Upsert(videos.Video{ID: "v1", URL: "https://youtu.be/v1"}); err != nil {
		t.Fatalf("upsert: %v", err)
	}
	if err := h.vs.SetThumbnail("v1", "image/jpeg", []byte("POSTER")); err != nil {
		t.Fatalf("store thumbnail: %v", err)
	}
	if err := h.vs.SetTranscript("v1", videos.TranscriptSourceDownload, "WEBVTT"); err != nil {
		t.Fatalf("store transcript: %v", err)
	}
	mediaPath := seedSweepable(t, h, "v1")
	// A .vtt sidecar named as yt-dlp writes it must not go with the media.
	vttPath := filepath.Join(h.mediaDir, "v1.en.vtt")
	if err := os.WriteFile(vttPath, []byte("bytes"), 0o644); err != nil {
		t.Fatalf("write %s: %v", vttPath, err)
	}

	if err := h.sw.SweepOnce(); err != nil {
		t.Fatalf("sweep once: %v", err)
	}

	v, err := h.vs.Get("v1")
	if err != nil || v.Status != "tombstoned" {
		t.Fatalf("v1 = %+v err=%v, want tombstoned", v, err)
	}
	if _, err := os.Stat(mediaPath); !os.IsNotExist(err) {
		t.Fatalf("v1.mp4 still on disk (stat err = %v), want removed", err)
	}
	if _, err := os.Stat(vttPath); err != nil {
		t.Fatalf("v1.en.vtt gone after sweep, want kept: %v", err)
	}
	if th, terr := h.vs.GetThumbnail("v1"); terr != nil || th == nil {
		t.Fatalf("poster gone after sweep: %v, %v", th, terr)
	}
	if tr, terr := h.vs.GetTranscript("v1"); terr != nil || tr == nil {
		t.Fatalf("transcript gone after sweep: %v, %v", tr, terr)
	}
	if !v.HasThumbnail || !v.HasTranscript {
		t.Fatalf("flags = %v/%v, want both true on a tombstoned row", v.HasThumbnail, v.HasTranscript)
	}
}

// TestSweepOnce_negativeRetentionSkipsSweep: a negative retention_days would
// move the cutoff into the future and match EVERY watched non-favorite video;
// the sweep is skipped entirely rather than wiping the library.
func TestSweepOnce_negativeRetentionSkipsSweep(t *testing.T) {
	h := newHarness(t, -1)
	seedSweepable(t, h, "victim")
	h.backdateWatchedAt(t, "victim", "2026-07-18 11:00:00")

	if err := h.sw.SweepOnce(); err != nil {
		t.Fatalf("sweep once: %v", err)
	}
	v, err := h.vs.Get("victim")
	if err != nil || v.Status != "downloaded" {
		t.Fatalf("victim = %+v err=%v, want downloaded (negative retention must not tombstone)", v, err)
	}
}

// TestSweepOnce_tombstoneFailureKeepsTheFile asserts the row is written
// before the file is removed: a tombstone that fails leaves the media where
// the still-'downloaded' row says it is, and the sweep records nothing.
func TestSweepOnce_tombstoneFailureKeepsTheFile(t *testing.T) {
	h := newHarness(t, 30)
	mediaPath := seedSweepable(t, h, "stuck")
	if _, err := h.db.Exec(`CREATE TRIGGER block_status_update BEFORE UPDATE OF status ON videos BEGIN SELECT RAISE(ABORT, 'forced failure'); END;`); err != nil {
		t.Fatalf("create trigger: %v", err)
	}
	if err := h.sw.SweepOnce(); err != nil {
		t.Fatalf("SweepOnce: %v", err)
	}
	if _, err := os.Stat(mediaPath); err != nil {
		t.Fatalf("media file should survive a failed tombstone, stat: %v", err)
	}
	v, err := h.vs.Get("stuck")
	if err != nil || v == nil || v.Status != videos.StatusDownloaded {
		t.Fatalf("row should still be downloaded, got %+v err=%v", v, err)
	}
	if len(h.rec.events) != 0 {
		t.Fatalf("nothing was reclaimed, but %d activity events were recorded", len(h.rec.events))
	}
}

// keep_reads off: the sweep purges (file and row go); on: today's tombstone.
func TestSweepOnce_keepReadsDecidesPurgeOrTombstone(t *testing.T) {
	h := newHarness(t, 30)
	gonePath := seedSweepable(t, h, "gone")
	seedSweepable(t, h, "kept")
	for id, ch := range map[string]struct {
		id   string
		keep bool
	}{"gone": {"UCoff", false}, "kept": {"UCon", true}} {
		if _, err := h.db.Exec(`INSERT INTO channels (id, name, keep_reads) VALUES (?, 'c', ?)`, ch.id, ch.keep); err != nil {
			t.Fatalf("seed channel: %v", err)
		}
		if _, err := h.db.Exec(`UPDATE videos SET channel_id = ? WHERE id = ?`, ch.id, id); err != nil {
			t.Fatalf("set channel: %v", err)
		}
	}
	if err := h.sw.SweepOnce(); err != nil {
		t.Fatalf("SweepOnce: %v", err)
	}
	if _, err := os.Stat(gonePath); !os.IsNotExist(err) {
		t.Fatalf("media still on disk (stat err = %v), want removed", err)
	}
	if v, err := h.vs.Get("gone"); err != nil || v != nil {
		t.Fatalf("gone = %+v err=%v after sweep, want purged", v, err)
	}
	if v, err := h.vs.Get("kept"); err != nil || v == nil || v.Status != videos.StatusTombstoned {
		t.Fatalf("kept = %+v err=%v, want tombstoned", v, err)
	}
}
