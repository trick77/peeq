package videos

import (
	"errors"
	"testing"
)

// Tests for store_watch.go: resume position, the watched toggle and its
// state_version concurrency rules, favorites, and the retention sweep.

func TestSetResume_autoMarksWatchedAtNinetyPercent_noResetOnRewatch(t *testing.T) {
	s := New(openTestDB(t))
	if err := s.Upsert(Video{ID: "v", URL: "u", DurationSeconds: 100}); err != nil {
		t.Fatalf("upsert: %v", err)
	}

	// 95/100 = 95% >= 90% threshold: auto-marks watched.
	if _, _, err := s.SetResume("v", 95, nil); err != nil {
		t.Fatalf("set resume: %v", err)
	}
	got, err := s.Get("v")
	if err != nil {
		t.Fatalf("get: %v", err)
	}
	if !got.Watched {
		t.Fatalf("watched = false, want true after resume >= 90%%")
	}
	if got.WatchedAt == "" {
		t.Fatalf("watched_at not set")
	}
	if got.ResumePositionSeconds != 95 {
		t.Fatalf("resume_position_seconds = %v, want 95", got.ResumePositionSeconds)
	}
	firstWatchedAt := got.WatchedAt

	// Re-watching (another SetResume above threshold) must NOT reset
	// watched_at — no "life extension".
	if _, _, err := s.SetResume("v", 98, nil); err != nil {
		t.Fatalf("set resume again: %v", err)
	}
	got, err = s.Get("v")
	if err != nil {
		t.Fatalf("get: %v", err)
	}
	if got.WatchedAt != firstWatchedAt {
		t.Fatalf("watched_at changed on re-watch: got %q, want unchanged %q", got.WatchedAt, firstWatchedAt)
	}
	if got.ResumePositionSeconds != 98 {
		t.Fatalf("resume_position_seconds = %v, want 98", got.ResumePositionSeconds)
	}

	// Manual un-watch clears both watched and watched_at (rescues from the
	// auto-delete sweep), and ALSO resets resume_position_seconds to 0 so
	// the rescue is sticky: a subsequent player resume ping can't
	// immediately re-cross the 90% threshold and undo the un-watch.
	if _, err := s.SetWatched("v", false); err != nil {
		t.Fatalf("set watched false: %v", err)
	}
	got, err = s.Get("v")
	if err != nil {
		t.Fatalf("get: %v", err)
	}
	if got.Watched {
		t.Fatalf("watched = true, want false after manual un-watch")
	}
	if got.WatchedAt != "" {
		t.Fatalf("watched_at = %q, want cleared after manual un-watch", got.WatchedAt)
	}
	if got.ResumePositionSeconds != 0 {
		t.Fatalf("resume_position_seconds = %v, want reset to 0 after manual un-watch", got.ResumePositionSeconds)
	}
}

// TestSetResume_staleVersionRefusesWrite is the issue #97 regression test.
// Asserting only the error would not prove the fix: the whole point is that
// nothing was written, so the position is checked too.
func TestSetResume_staleVersionRefusesWrite(t *testing.T) {
	s := newTestStore(t)
	if err := s.Upsert(Video{ID: "v", URL: "u", DurationSeconds: 1000}); err != nil {
		t.Fatalf("upsert: %v", err)
	}
	// The version a second client read when it opened the video.
	stale, err := s.Get("v")
	if err != nil {
		t.Fatalf("get: %v", err)
	}
	// Somewhere else, the user marks it watched — zeroing the position.
	if _, err := s.SetWatched("v", true); err != nil {
		t.Fatalf("set watched: %v", err)
	}

	staleVersion := stale.StateVersion
	if _, _, err := s.SetResume("v", 300, &staleVersion); !errors.Is(err, ErrStaleVersion) {
		t.Fatalf("set resume with stale version: err = %v, want ErrStaleVersion", err)
	}
	got, err := s.Get("v")
	if err != nil {
		t.Fatalf("get: %v", err)
	}
	if got.ResumePositionSeconds != 0 {
		t.Fatalf("resume_position_seconds = %v, want 0 — the stale write must not land", got.ResumePositionSeconds)
	}
	if !got.Watched {
		t.Fatalf("watched = false, want true — the stale write must not undo the toggle")
	}
}

// TestSetResume_onlyAutoWatchBumps pins the asymmetry the migration comment
// depends on. If a plain position write bumped, every 5s ping would invalidate
// every other client's echo and the guard would degrade into a 409 storm; if
// auto-watch did NOT bump, crossing 90% in one tab would leave another tab free
// to write its stale position back — #97 through a different door.
func TestSetResume_onlyAutoWatchBumps(t *testing.T) {
	s := newTestStore(t)
	if err := s.Upsert(Video{ID: "v", URL: "u", DurationSeconds: 100}); err != nil {
		t.Fatalf("upsert: %v", err)
	}
	start, err := s.Get("v")
	if err != nil {
		t.Fatalf("get: %v", err)
	}

	// 30% — a plain write.
	version, watched, err := s.SetResume("v", 30, &start.StateVersion)
	if err != nil {
		t.Fatalf("set resume below threshold: %v", err)
	}
	if watched {
		t.Fatalf("watched = true, want false at 30%%")
	}
	if version != start.StateVersion {
		t.Fatalf("state_version = %d, want unchanged %d on a plain position write", version, start.StateVersion)
	}

	// 95% — crosses the threshold, so this IS a watched-state transition.
	bumped, watched, err := s.SetResume("v", 95, &version)
	if err != nil {
		t.Fatalf("set resume above threshold: %v", err)
	}
	if !watched {
		t.Fatalf("watched = false, want true at 95%%")
	}
	if bumped != version+1 {
		t.Fatalf("state_version = %d, want %d after auto-watch", bumped, version+1)
	}

	// And the self-409 this is all designed to avoid: the same client's next
	// ping echoes the version the auto-watch handed back, and is accepted.
	again, watched, err := s.SetResume("v", 96, &bumped)
	if err != nil {
		t.Fatalf("next ping after auto-watch: %v, want accepted — a client must never 409 against its own threshold crossing", err)
	}
	if !watched {
		t.Fatalf("watched = false, want true — the row is already watched")
	}
	// And it must NOT bump again. Every ping in the last 10% satisfies the
	// >=90% ratio, so bumping on the ratio rather than on the unwatched->watched
	// transition would invalidate every other client's echo once per ping — the
	// 409 storm migration 0014 exists to avoid.
	if again != bumped {
		t.Fatalf("state_version = %d, want it unchanged at %d — only the transition bumps", again, bumped)
	}
}

// TestSetWatched_manualTrue_resetsResumePosition covers the manual
// mark-watched rule: pressing the button means "done", so any stored resume
// position is cleared and reopening the video starts at 0:00.
func TestSetWatched_manualTrue_resetsResumePosition(t *testing.T) {
	s := New(openTestDB(t))
	if err := s.Upsert(Video{ID: "v", URL: "u", DurationSeconds: 100}); err != nil {
		t.Fatalf("upsert: %v", err)
	}
	if _, _, err := s.SetResume("v", 42, nil); err != nil {
		t.Fatalf("set resume: %v", err)
	}
	if _, err := s.SetWatched("v", true); err != nil {
		t.Fatalf("set watched: %v", err)
	}
	got, err := s.Get("v")
	if err != nil {
		t.Fatalf("get: %v", err)
	}
	if !got.Watched {
		t.Fatalf("watched = false, want true")
	}
	if got.ResumePositionSeconds != 0 {
		t.Fatalf("resume_position_seconds = %v, want 0", got.ResumePositionSeconds)
	}
}
