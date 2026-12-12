package playback

import (
	"context"
	"path/filepath"
	"testing"

	"github.com/trick77/peeq/internal/store"
	"github.com/trick77/peeq/internal/videos"
)

func newTestStore(t *testing.T) (*Store, *videos.Store) {
	t.Helper()
	db, err := store.Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatalf("open test db: %v", err)
	}
	if err := store.Migrate(t.Context(), db); err != nil {
		t.Fatalf("migrate test db: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })
	return New(db), videos.New(db)
}

// seedDownloaded creates a video the pointer is allowed to point at. Get filters
// on status='downloaded', so an Upsert alone (status 'new') is not enough.
func seedDownloaded(t *testing.T, vs *videos.Store, id string) {
	t.Helper()
	if err := vs.Upsert(videos.Video{ID: id, URL: "https://youtu.be/" + id}); err != nil {
		t.Fatalf("upsert %s: %v", id, err)
	}
	if err := vs.SetStatus(id, "downloaded", ""); err != nil {
		t.Fatalf("set status %s: %v", id, err)
	}
}

func wantPointer(t *testing.T, s *Store, want string) {
	t.Helper()
	got, err := s.Get(context.Background())
	if err != nil {
		t.Fatalf("get: %v", err)
	}
	if got.VideoID != want {
		t.Fatalf("video_id = %q, want %q", got.VideoID, want)
	}
}

// ClearIfVideo exists rather than a bare Clear at the call sites: by the time a
// mark-watched or a delete lands, the user may already be watching something
// else, and an unconditional clear would wipe a pointer that moved on.
func TestSetGetClear(t *testing.T) {
	s, vs := newTestStore(t)
	ctx := context.Background()
	wantPointer(t, s, "")

	seedDownloaded(t, vs, "v1")
	seedDownloaded(t, vs, "v2")
	if err := s.Set(ctx, "v1"); err != nil {
		t.Fatalf("set: %v", err)
	}
	wantPointer(t, s, "v1")
	if err := s.Set(ctx, "v2"); err != nil {
		t.Fatalf("set again: %v", err)
	}
	wantPointer(t, s, "v2")

	if err := s.ClearIfVideo(ctx, "v1"); err != nil {
		t.Fatalf("clear if video: %v", err)
	}
	wantPointer(t, s, "v2")
	if err := s.ClearIfVideo(ctx, "v2"); err != nil {
		t.Fatalf("clear if video: %v", err)
	}
	wantPointer(t, s, "")
}

// Get joins videos because Tombstone keeps the row and flips status (ON DELETE
// SET NULL never fires), so a raw read would hand the rail a player that
// cannot play. A not-yet-downloaded video is equally unplayable.
func TestGet_ignoresUnplayableTarget(t *testing.T) {
	s, vs := newTestStore(t)
	ctx := context.Background()
	seedDownloaded(t, vs, "v1")
	if err := s.Set(ctx, "v1"); err != nil {
		t.Fatalf("set: %v", err)
	}
	if err := vs.Tombstone("v1"); err != nil {
		t.Fatalf("tombstone: %v", err)
	}
	wantPointer(t, s, "")

	if err := vs.Upsert(videos.Video{ID: "v2", URL: "u"}); err != nil {
		t.Fatalf("upsert: %v", err)
	}
	if err := s.Set(ctx, "v2"); err != nil {
		t.Fatalf("set: %v", err)
	}
	wantPointer(t, s, "")
}
