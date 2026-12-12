package download

import (
	"context"
	"testing"
	"time"

	"github.com/trick77/peeq/internal/ytdlp"
)

// TestWorker_hostSideBackoffCoolsTheWholeQueue: a 429 is YouTube's answer,
// not one job's fault — the next job would get the same answer and spend an
// attempt on it. The loop keeps its queue-wide breather for that case.
func TestWorker_hostSideBackoffCoolsTheWholeQueue(t *testing.T) {
	runner := &fakeRunner{
		fn: func(_ context.Context, _ int, _ ytdlp.DownloadReq, _ func(ytdlp.Progress)) (*ytdlp.Result, error) {
			return nil, &ytdlp.RetryableError{Reason: "rate limited"}
		},
	}
	h := newHarness(t, runner, func(d *Deps) {
		d.Backoff = func(int) time.Duration { return time.Hour }
	})
	first := h.enqueue(t, "v1", 0)
	second := h.enqueue(t, "v2", 0)
	runWorker(t, h.worker)

	waitFor(t, "first job requeued", func() bool {
		j := h.jobState(t, first)
		return j.State == "pending" && j.Attempts == 1
	})
	// Give the loop time to (wrongly) claim the second job.
	time.Sleep(50 * time.Millisecond)
	if c := runner.calls(); c != 1 {
		t.Fatalf("runner calls = %d, want 1: the queue must cool down after a 429", c)
	}
	if j := h.jobState(t, second); j.State != "pending" || j.Attempts != 0 {
		t.Fatalf("second job = (%s, %d), want untouched (pending, 0)", j.State, j.Attempts)
	}
}
