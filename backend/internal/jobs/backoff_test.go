package jobs

import (
	"testing"
	"time"
)

// TestBumpAfter_defersTheNextClaim: a retry recorded with a delay is back in
// 'pending' but not claimable until its next_attempt_at passes, and it does
// not block the queue: the next claimable job behind it runs.
func TestBumpAfter_defersTheNextClaim(t *testing.T) {
	db := openTestDB(t)
	insertVideo(t, db, "v1")
	insertVideo(t, db, "v2")
	s := New(db)
	first, _ := s.Enqueue("v1", 0)
	second, _ := s.Enqueue("v2", 0)
	job, err := s.ClaimNext()
	if err != nil || job == nil || job.ID != first {
		t.Fatalf("claim: %+v, %v; want job %d", job, err, first)
	}
	if err := s.BumpAfter(job.ID, job.Attempts+1, "rate limited", time.Hour); err != nil {
		t.Fatal(err)
	}
	if got, err := s.ClaimNext(); err != nil || got == nil || got.ID != second {
		t.Fatalf("claimed %+v, %v; want the second job %d", got, err, second)
	}
	if got, _ := s.ClaimNext(); got != nil {
		t.Fatalf("claimed job %d before its next_attempt_at", got.ID)
	}
	if _, err := db.Exec(`UPDATE download_jobs SET next_attempt_at = datetime('now', '-1 second') WHERE id = ?`, first); err != nil {
		t.Fatal(err)
	}
	got, err := s.ClaimNext()
	if err != nil || got == nil || got.ID != first || got.Attempts != 1 {
		t.Fatalf("after the stamp passed: claimed %+v, %v; want job %d attempts 1", got, err, first)
	}
}

// TestBump_clearsAnEarlierDeferral: a plain Bump (a pause the loop's own gate
// parks) must not inherit a stale next_attempt_at from a previous retry.
func TestBump_clearsAnEarlierDeferral(t *testing.T) {
	db := openTestDB(t)
	insertVideo(t, db, "v1")
	s := New(db)
	id, _ := s.Enqueue("v1", 0)
	job, _ := s.ClaimNext()
	if err := s.BumpAfter(job.ID, 1, "rate limited", time.Hour); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`UPDATE download_jobs SET state = 'running' WHERE id = ?`, id); err != nil {
		t.Fatal(err)
	}
	if err := s.Bump(job.ID, 1, "paused"); err != nil {
		t.Fatal(err)
	}
	got, _ := s.ClaimNext()
	if got == nil || got.ID != id || got.LastError != "paused" {
		t.Fatalf("a plain Bump must leave the job claimable now, got %+v", got)
	}
}
