package ytdlp

import (
	"context"
	"errors"
	"testing"
	"time"
)

func TestCallWithCap_stalledOnceRunning(t *testing.T) {
	stalled, err := CallWithCap(context.Background(), 20*time.Millisecond, func(ctx context.Context) error {
		SignalStart(ctx) // the process is running; the cap arms now
		<-ctx.Done()
		return ctx.Err()
	})
	if !stalled {
		t.Fatal("a call cut by its own cap must report stalled")
	}
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("err = %v, want the cap's cancellation", err)
	}
}

func TestCallWithCap_queueingWaitIsNotCounted(t *testing.T) {
	// The call spends longer than the cap before its process starts, then
	// finishes promptly: no stall.
	stalled, err := CallWithCap(context.Background(), 500*time.Millisecond, func(ctx context.Context) error {
		time.Sleep(750 * time.Millisecond)
		SignalStart(ctx)
		// Observe the context AFTER the start: a cap armed on entry would
		// have fired during the sleep and this would report it.
		return ctx.Err()
	})
	if stalled || err != nil {
		t.Fatalf("stalled=%v err=%v, want neither", stalled, err)
	}
}

// A process that fails on its own before the cap expires is a failure,
// not a stall: retrying a private video as if it might come back, or telling
// the user a refresh "timed out", would be wrong.
func TestCallWithCap_ownFailureBeforeTheCapIsNotAStall(t *testing.T) {
	boom := errors.New("terminal (private)")
	stalled, err := CallWithCap(context.Background(), time.Second, func(ctx context.Context) error {
		SignalStart(ctx)
		time.Sleep(10 * time.Millisecond)
		return boom
	})
	if stalled {
		t.Fatal("a failure that came before the cap was reported as a stall")
	}
	if !errors.Is(err, boom) {
		t.Fatalf("err = %v", err)
	}
}
