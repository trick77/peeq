package videos

import (
	"testing"
	"time"
)

var retryNow = time.Date(2026, 10, 25, 12, 0, 0, 0, time.UTC)

func TestInDepthRetry_dueOnlyFromItsNextAt(t *testing.T) {
	s := newTestStore(t)
	seedThumbVideo(t, s, "v1")

	if id, _, err := s.NextInDepthRetry(retryNow); err != nil || id != "" {
		t.Fatalf("empty queue: %q, %v; want none", id, err)
	}
	if err := s.DeferInDepthRetry("v1", "timeout", 1, retryNow.Add(2*time.Minute)); err != nil {
		t.Fatalf("defer: %v", err)
	}
	if id, _, err := s.NextInDepthRetry(retryNow.Add(time.Minute)); err != nil || id != "" {
		t.Fatalf("before next_at: %q, %v; want none", id, err)
	}
	id, attempts, err := s.NextInDepthRetry(retryNow.Add(2 * time.Minute))
	if err != nil || id != "v1" || attempts != 1 {
		t.Fatalf("at next_at: %q attempts=%d, %v; want v1 attempts=1", id, attempts, err)
	}
	if n, err := s.InDepthRetryAttempts("v1"); err != nil || n != 1 {
		t.Fatalf("attempts = %d, %v; want 1", n, err)
	}
	if n, err := s.InDepthRetryAttempts("none"); err != nil || n != 0 {
		t.Fatalf("attempts of an unqueued video = %d, %v; want 0", n, err)
	}
}
