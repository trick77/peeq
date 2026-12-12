package jobs

import (
	"database/sql"
	"errors"
	"fmt"
	"path/filepath"
	"testing"

	"github.com/trick77/peeq/internal/store"
)

func openTestDB(t *testing.T) *sql.DB {
	t.Helper()
	db, err := store.Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatalf("open test db: %v", err)
	}
	if err := store.Migrate(t.Context(), db); err != nil {
		t.Fatalf("migrate test db: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })
	return db
}

// insertVideo inserts a minimal video row so a job's video_id foreign key
// (foreign_keys is ON) is satisfied.
func insertVideo(t *testing.T, db *sql.DB, id string) {
	t.Helper()
	_, err := db.Exec(`INSERT INTO videos (id, url) VALUES (?, ?)`, id, "https://youtu.be/"+id)
	if err != nil {
		t.Fatalf("insert video %s: %v", id, err)
	}
}

// TestActiveIDsForVideos asserts only pending/running jobs for the given
// video ids are returned (MCP add_videos skips on it): v1's pending job is
// included, v2's done job is excluded, an unknown id contributes nothing.
func TestActiveIDsForVideos(t *testing.T) {
	db := openTestDB(t)
	s := New(db)
	insertVideo(t, db, "v1")
	insertVideo(t, db, "v2")

	id1, err := s.Enqueue("v1", 0)
	if err != nil {
		t.Fatalf("enqueue v1: %v", err)
	}
	if _, err := s.Enqueue("v2", 0); err != nil {
		t.Fatalf("enqueue v2: %v", err)
	}
	if _, err := db.Exec(`UPDATE download_jobs SET state='done' WHERE video_id='v2'`); err != nil {
		t.Fatalf("mark v2 done: %v", err)
	}

	ids, err := s.ActiveIDsForVideos([]string{"v1", "v2", "v3"})
	if err != nil {
		t.Fatal(err)
	}
	if len(ids) != 1 || ids[0] != id1 {
		t.Fatalf("ids = %v, want [%d]", ids, id1)
	}
}

func TestClaimNext_priorityThenFIFO(t *testing.T) {
	db := openTestDB(t)
	s := New(db)
	for _, v := range []struct {
		id   string
		prio int
	}{{"a", 0}, {"b", 10}, {"c", 0}} {
		insertVideo(t, db, v.id)
		if _, err := s.Enqueue(v.id, v.prio); err != nil {
			t.Fatalf("enqueue %s: %v", v.id, err)
		}
	}

	// The priority-10 job (b) comes first; the priority-0 jobs in FIFO order.
	for i, wantVideo := range []string{"b", "a", "c"} {
		job, err := s.ClaimNext()
		if err != nil || job == nil {
			t.Fatalf("claim %d: %+v, %v", i, job, err)
		}
		if job.VideoID != wantVideo || job.State != "running" || job.StartedAt == "" {
			t.Fatalf("claim %d: got %+v, want running %q with started_at", i, job, wantVideo)
		}
	}
	// Queue is now empty: ClaimNext returns (nil, nil), not an error.
	if job, err := s.ClaimNext(); err != nil || job != nil {
		t.Fatalf("claim empty: %+v, %v; want nil, nil", job, err)
	}
}

// A row that was moved to 'canceled' out from under the worker must never be
// resurrected: the state = 'running' guard makes Finish, Bump, and Fail
// no-ops (0 rows), reported as ErrNotRunning, leaving the canceled state and
// attempts count untouched.
func TestGuardedWrites_noOpWhenNotRunning(t *testing.T) {
	db := openTestDB(t)
	s := New(db)
	insertVideo(t, db, "a")

	id, err := s.Enqueue("a", 0)
	if err != nil {
		t.Fatalf("enqueue: %v", err)
	}
	if _, err := s.ClaimNext(); err != nil {
		t.Fatalf("claim: %v", err)
	}
	if ok, err := s.Cancel(id); err != nil || !ok {
		t.Fatalf("cancel: ok=%v err=%v, want ok=true err=nil", ok, err)
	}

	if err := s.Finish(id, "done", "", ""); !errors.Is(err, ErrNotRunning) {
		t.Fatalf("Finish on canceled row = %v, want ErrNotRunning", err)
	}
	if err := s.Bump(id, 7, "requeue"); !errors.Is(err, ErrNotRunning) {
		t.Fatalf("Bump on canceled row = %v, want ErrNotRunning", err)
	}
	if err := s.Fail(id, 7, "boom"); !errors.Is(err, ErrNotRunning) {
		t.Fatalf("Fail on canceled row = %v, want ErrNotRunning", err)
	}

	jobs, err := s.ListQueue(100)
	if err != nil {
		t.Fatalf("list: %v", err)
	}
	if len(jobs) != 1 || jobs[0].State != "canceled" || jobs[0].Attempts != 0 {
		t.Fatalf("jobs = %+v, want one canceled with attempts 0", jobs)
	}
}

// Fail records the final attempts count and marks a running job failed in one
// guarded write (the max-attempts path relies on this).
func TestFail_recordsAttemptsAndFails(t *testing.T) {
	db := openTestDB(t)
	s := New(db)
	insertVideo(t, db, "a")

	id, err := s.Enqueue("a", 0)
	if err != nil {
		t.Fatalf("enqueue: %v", err)
	}
	if _, err := s.ClaimNext(); err != nil {
		t.Fatalf("claim: %v", err)
	}
	if err := s.Fail(id, 3, "gave up"); err != nil {
		t.Fatalf("fail: %v", err)
	}

	if job, err := s.ClaimNext(); err != nil || job != nil {
		t.Fatalf("claim after fail: job=%v err=%v, want nil,nil", job, err)
	}
	jobs, err := s.ListQueue(100)
	if err != nil {
		t.Fatalf("list: %v", err)
	}
	j := jobs[0]
	if j.State != "failed" || j.Attempts != 3 || j.LastError != "gave up" || j.FinishedAt == "" {
		t.Fatalf("job = %+v, want failed, 3 attempts, last_error, finished_at", j)
	}
}

func TestResetOrphans_runningBackToPending(t *testing.T) {
	db := openTestDB(t)
	s := New(db)
	insertVideo(t, db, "a")

	if _, err := s.Enqueue("a", 0); err != nil {
		t.Fatalf("enqueue: %v", err)
	}
	claimed, err := s.ClaimNext()
	if err != nil || claimed == nil {
		t.Fatalf("claim: %v", err)
	}
	if err := s.ResetOrphans(); err != nil {
		t.Fatalf("reset orphans: %v", err)
	}
	reclaimed, err := s.ClaimNext()
	if err != nil || reclaimed == nil || reclaimed.ID != claimed.ID {
		t.Fatalf("reclaim = %+v, %v; want orphan %d back", reclaimed, err, claimed.ID)
	}
}

func TestCancel_onlyPendingOrRunning(t *testing.T) {
	db := openTestDB(t)
	s := New(db)
	insertVideo(t, db, "a")
	insertVideo(t, db, "b")

	pendingID, err := s.Enqueue("a", 0)
	if err != nil {
		t.Fatalf("enqueue a: %v", err)
	}
	if ok, err := s.Cancel(pendingID); err != nil || !ok {
		t.Fatalf("cancel pending: ok=%v err=%v, want ok=true err=nil", ok, err)
	}

	// Already-done job: Cancel is a no-op (state unchanged) and reports false.
	doneID, err := s.Enqueue("b", 0)
	if err != nil {
		t.Fatalf("enqueue b: %v", err)
	}
	if _, err := s.ClaimNext(); err != nil {
		t.Fatalf("claim b: %v", err)
	}
	if err := s.Finish(doneID, "done", "", ""); err != nil {
		t.Fatalf("finish b: %v", err)
	}
	if ok, err := s.Cancel(doneID); err != nil || ok {
		t.Fatalf("cancel done: ok=%v err=%v, want ok=false err=nil", ok, err)
	}

	jobs, err := s.ListQueue(100)
	if err != nil {
		t.Fatalf("list: %v", err)
	}
	states := map[int64]string{}
	for _, j := range jobs {
		states[j.ID] = j.State
	}
	if states[pendingID] != "canceled" || states[doneID] != "done" {
		t.Fatalf("states = %v, want pending→canceled, done untouched", states)
	}
}

// TestListQueue_boundsFinishedJobs pins the shape the queue page reads:
// every pending, running and failed job, plus only the newest few done or
// canceled ones. Nothing prunes download_jobs, so an unbounded read grows
// with every job ever created.
func TestListQueue_boundsFinishedJobs(t *testing.T) {
	db := openTestDB(t)
	s := New(db)
	seed := func(id, state string) {
		t.Helper()
		if _, err := db.Exec(`INSERT INTO videos (id, url) VALUES (?, ?) ON CONFLICT DO NOTHING`, id, "u"); err != nil {
			t.Fatalf("seed video: %v", err)
		}
		if _, err := db.Exec(`INSERT INTO download_jobs (video_id, state) VALUES (?, ?)`, id, state); err != nil {
			t.Fatalf("seed job %s: %v", id, err)
		}
	}
	for i := 0; i < 3; i++ {
		seed(fmt.Sprintf("p%d", i), StatePending)
	}
	seed("r0", StateRunning)
	for i := 0; i < 2; i++ {
		seed(fmt.Sprintf("f%d", i), StateFailed)
	}
	for i := 0; i < 50; i++ {
		seed(fmt.Sprintf("d%d", i), StateDone)
	}
	seed("c0", StateCanceled)

	got, err := s.ListQueue(20)
	if err != nil {
		t.Fatalf("ListQueue: %v", err)
	}
	if len(got) != 3+1+20 {
		t.Fatalf("len = %d, want 24 (4 active + 20 terminal)", len(got))
	}
	newestDone := int64(0)
	for _, j := range got {
		if j.State == StateDone || j.State == StateFailed || j.State == StateCanceled {
			newestDone = max(newestDone, j.ID)
		}
	}
	// The window keeps the NEWEST finished jobs: the canceled one was the last
	// insert, so it must be in.
	var lastID int64
	if err := db.QueryRow(`SELECT MAX(id) FROM download_jobs`).Scan(&lastID); err != nil {
		t.Fatal(err)
	}
	if newestDone != lastID {
		t.Fatalf("newest finished id in window = %d, want %d", newestDone, lastID)
	}
	// A negative LIMIT would mean "no limit" to SQLite: the unbounded read
	// this replaces.
	if got, err := s.ListQueue(-1); err != nil || len(got) != 4 {
		t.Fatalf("ListQueue(-1) = %d rows err=%v, want 4", len(got), err)
	}
}
