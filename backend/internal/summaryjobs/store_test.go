package summaryjobs

import (
	"database/sql"
	"path/filepath"
	"testing"
	"time"

	"github.com/trick77/peeq/internal/store"
)

func openDB(t *testing.T) *sql.DB {
	t.Helper()
	db, err := store.Open(filepath.Join(t.TempDir(), "t.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	if err := store.Migrate(t.Context(), db); err != nil {
		t.Fatal(err)
	}
	return db
}

func TestEnqueueClaimFinishResetOrphans(t *testing.T) {
	db := openDB(t)
	db.Exec(`INSERT INTO videos (id, url) VALUES ('v1','u')`)
	s := New(db)

	if _, err := s.Enqueue("v1"); err != nil {
		t.Fatal(err)
	}
	job, err := s.ClaimNext()
	if err != nil || job == nil || job.VideoID != "v1" || job.State != "running" {
		t.Fatalf("claim: %+v %v", job, err)
	}
	if n, _ := s.ClaimNext(); n != nil {
		t.Fatal("second claim should be nil (job already running)")
	}
	if err := s.Finish(job.ID, "done", ""); err != nil {
		t.Fatal(err)
	}
	// orphan reset: a stuck running job returns to pending.
	db.Exec(`INSERT INTO summary_jobs (video_id, state) VALUES ('v1','running')`)
	if err := s.ResetOrphans(); err != nil {
		t.Fatal(err)
	}
	var cnt int
	db.QueryRow(`SELECT COUNT(*) FROM summary_jobs WHERE state='pending'`).Scan(&cnt)
	if cnt != 1 {
		t.Fatalf("orphan not reset, pending=%d", cnt)
	}
}

// A job cut off by a restart did not fail: the attempt its claim counted goes
// back, or two deploys during one analysis leave it a single failure from
// terminal.
func TestResetOrphans_returnsTheClaimedAttempt(t *testing.T) {
	db := openDB(t)
	db.Exec(`INSERT INTO videos (id, url) VALUES ('v1','u')`)
	s := New(db)
	if _, err := s.Enqueue("v1"); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if job, err := s.ClaimNext(); err != nil || job == nil {
			t.Fatalf("claim: %+v %v", job, err)
		}
		if err := s.ResetOrphans(); err != nil {
			t.Fatal(err)
		}
	}

	job, err := s.ClaimNext()
	if err != nil || job == nil {
		t.Fatalf("claim: %+v %v", job, err)
	}
	if job.Attempts != 1 {
		t.Errorf("attempts = %d after two restarts, want 1", job.Attempts)
	}
}

func TestListActive(t *testing.T) {
	db := openDB(t)
	db.Exec(`INSERT INTO videos (id, url) VALUES ('a','u'),('b','u'),('c','u'),('d','u')`)
	// Only the in-flight jobs come back, oldest enqueued first.
	db.Exec(`INSERT INTO summary_jobs (video_id, state, enqueued_at) VALUES
		('a','pending','2026-01-01 00:00:01'),
		('b','running','2026-01-01 00:00:02'),
		('c','pending','2026-01-01 00:00:03'),
		('d','done','2026-01-01 00:00:00')`)
	s := New(db)

	active, err := s.ListActive()
	if err != nil {
		t.Fatal(err)
	}
	if len(active) != 3 || active[0].VideoID != "a" || active[1].VideoID != "b" || active[2].VideoID != "c" {
		t.Fatalf("ListActive = %+v, want a, b, c", active)
	}
}

func TestEnqueueMissing(t *testing.T) {
	db := openDB(t)
	s := New(db)

	// gap        — downloaded, never enqueued: the taimport crash window.
	// enqueued   — already has a pending job.
	// finished   — job done and summary written.
	// silent     — done without a transcript, so no job is wanted.
	// poison     — job exhausted its attempts; must stay manual.
	// notyet     — not downloaded yet; the download worker enqueues it later.
	db.Exec(`INSERT INTO videos (id, url, status, summary_status) VALUES
		('gap','u','downloaded','pending'),
		('enqueued','u','downloaded','pending'),
		('finished','u','downloaded','done'),
		('silent','u','downloaded','no_transcript'),
		('poison','u','downloaded','error'),
		('notyet','u','queued','pending')`)
	db.Exec(`INSERT INTO summary_jobs (video_id, state) VALUES ('enqueued','pending'), ('finished','done'), ('poison','failed')`)

	n, err := s.EnqueueMissing()
	if err != nil {
		t.Fatal(err)
	}
	if n != 1 {
		t.Fatalf("backfilled %d jobs, want 1", n)
	}
	var state string
	if err := db.QueryRow(`SELECT state FROM summary_jobs WHERE video_id='gap'`).Scan(&state); err != nil || state != "pending" {
		t.Fatalf("gap job state=%q err=%v, want pending", state, err)
	}
	var poison string
	db.QueryRow(`SELECT state FROM summary_jobs WHERE video_id='poison'`).Scan(&poison)
	if poison != "failed" {
		t.Fatalf("poison job state=%q, want it left failed", poison)
	}
	// Idempotent: the row it just added stops it from adding another.
	if again, err := s.EnqueueMissing(); err != nil || again != 0 {
		t.Fatalf("second backfill added %d jobs (err %v), want 0", again, err)
	}
}

// A requeued job is not claimable again until its next_attempt_at arrives,
// or a fast-failing endpoint spends all three attempts in about a minute. It
// does not block the queue: a due job behind it runs.
func TestFailDefersTheNextAttempt(t *testing.T) {
	db := openDB(t)
	db.Exec(`INSERT INTO videos (id, url) VALUES ('v1','u'), ('v2','u')`)
	s := New(db)

	id, _ := s.Enqueue("v1")
	job, _ := s.ClaimNext()
	terminal, err := s.Fail(job.ID, job.Attempts, "endpoint down")
	if err != nil || terminal {
		t.Fatalf("Fail = terminal %v, %v; want requeue on the first of three attempts", terminal, err)
	}
	var state string
	db.QueryRow(`SELECT state FROM summary_jobs WHERE id=?`, id).Scan(&state)
	if state != StatePending {
		t.Fatalf("state=%q, want pending", state)
	}

	s.Enqueue("v2")
	if got, err := s.ClaimNext(); err != nil || got == nil || got.VideoID != "v2" {
		t.Fatalf("claimed %+v, %v; want v2 — a deferred job must not block the queue", got, err)
	}
	if got, _ := s.ClaimNext(); got != nil {
		t.Fatalf("claimed job %d before its next_attempt_at", got.ID)
	}

	// Once due, it is claimable — and this is attempt 2, not a fresh one.
	db.Exec(`UPDATE summary_jobs SET next_attempt_at = datetime('now','-1 second') WHERE id=?`, id)
	got, err := s.ClaimNext()
	if err != nil || got == nil || got.Attempts != 2 {
		t.Fatalf("claim after the wait: %+v, %v; want attempt 2", got, err)
	}
}

// The last attempt is terminal, and a terminal row carries no next_attempt_at:
// nothing is waiting for it, RetryFailed is.
func TestFailIsTerminalOnTheLastAttempt(t *testing.T) {
	db := openDB(t)
	db.Exec(`INSERT INTO videos (id, url) VALUES ('v1','u')`)
	s := NewWithBackoff(db, nil)

	id, _ := s.Enqueue("v1")
	var terminal bool
	for i := 0; i < 3; i++ {
		job, err := s.ClaimNext()
		if err != nil || job == nil {
			t.Fatalf("claim %d: %v, %v", i+1, job, err)
		}
		terminal, _ = s.Fail(job.ID, job.Attempts, "endpoint down")
	}
	if !terminal {
		t.Fatal("third failure of three was not terminal")
	}
	var state string
	var next sql.NullString
	db.QueryRow(`SELECT state, next_attempt_at FROM summary_jobs WHERE id=?`, id).Scan(&state, &next)
	if state != StateFailed || next.Valid {
		t.Fatalf("state=%q next_attempt_at=%v, want failed with NULL", state, next)
	}
	if got, _ := s.ClaimNext(); got != nil {
		t.Fatalf("claimed a failed job: %+v", got)
	}
}

// ListFailed is the only surface these jobs have: they are gone from
// ListActive and EnqueueMissing skips them on purpose. RetryFailed is the
// bounded, explicit revival — a full attempt budget back, because the budget
// was spent on an outage rather than on anything about the video.
func TestListFailedAndRetryFailed(t *testing.T) {
	db := openDB(t)
	db.Exec(`INSERT INTO videos (id, url) VALUES ('a','u'), ('b','u'), ('c','u')`)
	s := New(db)

	db.Exec(`INSERT INTO summary_jobs (video_id, state, attempts, last_error) VALUES
		('a','failed',3,'stream idle for 1m30s'),
		('b','pending',0,''),
		('c','done',1,'')`)

	failed, err := s.ListFailed()
	if err != nil {
		t.Fatal(err)
	}
	if len(failed) != 1 || failed[0].VideoID != "a" || failed[0].LastError != "stream idle for 1m30s" {
		t.Fatalf("ListFailed = %+v, want just a with its last_error", failed)
	}

	n, err := s.RetryFailed()
	if err != nil || n != 1 {
		t.Fatalf("RetryFailed moved %d rows (err %v), want 1", n, err)
	}
	job, err := s.ClaimNext()
	if err != nil || job == nil || job.VideoID != "a" || job.Attempts != 1 {
		t.Fatalf("claim after retry: %+v, %v; want a with the budget reset", job, err)
	}
	// 'done' is left alone: RetryFailed revives failures, not finished work.
	var doneState string
	db.QueryRow(`SELECT state FROM summary_jobs WHERE video_id='c'`).Scan(&doneState)
	if doneState != StateDone {
		t.Fatalf("done job state=%q, want it untouched", doneState)
	}
}

// An attempt past the ladder's end reuses the last rung rather than falling
// back to no wait at all.
func TestBackoffFor(t *testing.T) {
	ladder := []time.Duration{time.Minute, time.Hour}
	for _, tc := range []struct {
		attempts int
		want     time.Duration
	}{{1, time.Minute}, {2, time.Hour}, {99, time.Hour}} {
		if got := backoffFor(ladder, tc.attempts); got != tc.want {
			t.Errorf("backoffFor(%d) = %v, want %v", tc.attempts, got, tc.want)
		}
	}
}
