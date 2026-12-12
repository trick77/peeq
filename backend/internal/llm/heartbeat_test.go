package llm

import (
	"context"
	"log/slog"
	"testing"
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
func TestStartHeartbeat_stopWaitsForTheLineInFlight(t *testing.T) {
	w := &blockingWriter{entered: make(chan struct{}, 1), release: make(chan struct{})}
	log := slog.New(slog.NewJSONHandler(w, nil))

	stop := StartHeartbeat(context.Background(), log, time.Millisecond, "tick")

	// Deliberately NOT deferring stop(): it waits without a bound and would
	// hang the run on the very failure this wait reports.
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
