package llm

import (
	"context"
	"log/slog"
	"testing"
	"testing/synctest"
	"time"

	"github.com/trick77/ship/kit/waittest"
)

// blockingWriter reports when a write starts and holds it there until it is
// released, so a test can pin the heartbeat goroutine mid-log-line and
// observe what stop() does while it is stuck.
type blockingWriter struct {
	entered chan struct{}
	release chan struct{}
}

func (w *blockingWriter) Write(p []byte) (int, error) {
	select {
	case w.entered <- struct{}{}:
	default: // only the first write needs to be announced
	}
	<-w.release
	return len(p), nil
}

// TestStartHeartbeat_stopWaitsForTheLineInFlight is the regression test for a
// data race that failed CI on PRs touching neither package: stop() closed its
// channel and returned while the goroutine was still inside log.Info, so a
// caller that read the log sink straight afterwards raced the write.
//
// Deterministic rather than timing-hopeful: the writer is pinned mid-line, so
// a stop() that does not wait MUST return early and a stop() that waits
// CANNOT return until the line is released.
func TestStartHeartbeat_stopWaitsForTheLineInFlight(t *testing.T) {
	w := &blockingWriter{entered: make(chan struct{}, 1), release: make(chan struct{})}
	log := slog.New(slog.NewJSONHandler(w, nil))

	stop := StartHeartbeat(context.Background(), log, time.Millisecond, "tick")

	// Wait until the goroutine is genuinely inside a write.
	//
	// Deliberately NOT deferring stop(). It waits without a bound, so on the
	// very failure this wait reports — a goroutine that is not responding — it
	// would hang the run until Go's test timeout and bury the message. The
	// abandoned goroutine dies with the test binary.
	waittest.Done(t, "the heartbeat logs", w.entered)

	returned := make(chan struct{})
	go func() {
		stop()
		close(returned)
	}()

	select {
	case <-returned:
		close(w.release)
		t.Fatal("stop() returned while a heartbeat line was still being written")
	case <-time.After(100 * time.Millisecond):
		// Correct: still blocked behind the in-flight write.
	}

	close(w.release)
	waittest.Done(t, "stop() returns after the write was released", returned)
}

// TestStartHeartbeat_disabledStopIsSafe covers the non-positive-interval
// branch: it starts no goroutine, so its stop has nothing to wait for and
// must not block.
func TestStartHeartbeat_disabledStopIsSafe(t *testing.T) {
	log, _ := capture()
	stop := StartHeartbeat(context.Background(), log, 0, "tick")
	done := make(chan struct{})
	go func() { stop(); close(done) }()
	waittest.Done(t, "stop() returns for a disabled heartbeat", done)
}

// TestStartHeartbeat_stopAfterContextCancel asserts stop() still returns once
// the goroutine has already exited on its own — the wait must observe a
// finished goroutine, not hang waiting for one that will never signal again.
//
// The test watches a TRANSITION: heartbeats arriving (the goroutine is alive),
// then cancel, then heartbeats stopping (it is gone). Cancelling at once would
// be equally consistent with a StartHeartbeat that never started a goroutine.
//
// On synctest's clock, so a stop() that waits on something new (a drain, a
// grace period) and would stall every request path that defers it shows as
// elapsed time, whatever the machine's load; one that never returns is a
// deadlock synctest reports at once.
func TestStartHeartbeat_stopAfterContextCancel(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		log, buf := capture()
		ctx, cancel := context.WithCancel(context.Background())
		const interval = time.Second
		stop := StartHeartbeat(ctx, log, interval, "tick")

		ticks := func() int { return countMsg(buf.records(t), "tick") }

		time.Sleep(2*interval + interval/2)
		synctest.Wait()
		alive := ticks()

		cancel()
		time.Sleep(3 * interval)
		synctest.Wait()
		gone := ticks()

		// stop() runs before any assertion can end the test: synctest.Test
		// waits for a goroutine that ignored its context, which ticks forever.
		start := time.Now()
		stop()
		took := time.Since(start)

		if alive != 2 {
			t.Errorf("the heartbeat logged %d times in 2.5 intervals, want 2", alive)
		}
		if gone != alive {
			t.Errorf("the heartbeat logged %d more times after its context was cancelled", gone-alive)
		}
		if took != 0 {
			t.Errorf("stop() took %v for a goroutine that had already exited", took)
		}
	})
}
