package ytdlp

import (
	"context"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"
)

// The whole point of the type: creating it must not start the clock. A timer
// that armed on construction would be the bug this exists to prevent, since
// callers construct it before the call that waits in the pacer.
func TestDeferredTimer_doesNotFireUntilStarted(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		const d = time.Minute
		var fired atomic.Int32
		dt := NewDeferredTimer(d, func() { fired.Add(1) })

		time.Sleep(3 * d)
		synctest.Wait()
		if got := fired.Load(); got != 0 {
			t.Fatalf("fired %d times before Start, want 0", got)
		}

		dt.Start()
		time.Sleep(d)
		synctest.Wait()
		if got := fired.Load(); got != 1 {
			t.Fatalf("fired %d times after Start, want 1", got)
		}

		// One-shot: it does not come round again.
		time.Sleep(3 * d)
		synctest.Wait()
		if got := fired.Load(); got != 1 {
			t.Fatalf("fired %d times long after Start, want 1", got)
		}
	})
}

// A non-positive duration is how "no cap" is expressed, so Start must be inert
// rather than every caller re-checking.
func TestDeferredTimer_nonPositiveDurationNeverFires(t *testing.T) {
	for _, d := range []time.Duration{0, -time.Second} {
		var fired atomic.Int32
		dt := NewDeferredTimer(d, func() { fired.Add(1) })
		dt.Start()
		dt.Reset()
		time.Sleep(30 * time.Millisecond)
		if got := fired.Load(); got != 0 {
			t.Errorf("duration %v: fired %d times, want 0", d, got)
		}
		if dt.Stop() {
			t.Errorf("duration %v: Stop reported an armed timer", d)
		}
	}
}

// Stop reports whether the timer was armed and had not yet fired. Both false
// cases matter to callers and mean different things, which is why they are
// asserted separately here: they are told apart at the call site by whether the
// bounded context was cancelled.
func TestDeferredTimer_stopDistinguishesArmedFromNeverArmed(t *testing.T) {
	// Never armed — the call returned before reaching exec, so the hook never
	// fired. This is the ordinary case for a pause gate or a cookie gate.
	neverArmed := NewDeferredTimer(time.Minute, func() {})
	if neverArmed.Stop() {
		t.Error("Stop on a never-started timer reported true")
	}

	// Armed and stopped in time — the call returned before the cap.
	inTime := NewDeferredTimer(time.Minute, func() {})
	inTime.Start()
	if !inTime.Stop() {
		t.Error("Stop on a running timer reported false")
	}

	// Armed and fired.
	fired := make(chan struct{})
	expired := NewDeferredTimer(10*time.Millisecond, func() { close(fired) })
	expired.Start()
	<-fired
	if expired.Stop() {
		t.Error("Stop after firing reported true")
	}
}

// Once stopped it stays stopped: a start hook firing late — a retry inside the
// Runner, a fake in a test — must not resurrect a timer whose call has already
// returned and left nothing to cancel.
func TestDeferredTimer_stoppedStaysStopped(t *testing.T) {
	var fired atomic.Int32
	dt := NewDeferredTimer(20*time.Millisecond, func() { fired.Add(1) })
	dt.Stop()
	dt.Start()
	dt.Reset()

	time.Sleep(60 * time.Millisecond)
	if got := fired.Load(); got != 0 {
		t.Fatalf("fired %d times after Stop, want 0", got)
	}
}

// Reset is the "something happened" signal for an inactivity watchdog. It must
// be a no-op before Start, so activity that somehow precedes the process cannot
// arm a timer the pacer has not released yet.
func TestDeferredTimer_resetBeforeStartDoesNotArm(t *testing.T) {
	var fired atomic.Int32
	dt := NewDeferredTimer(20*time.Millisecond, func() { fired.Add(1) })
	dt.Reset()

	time.Sleep(60 * time.Millisecond)
	if got := fired.Load(); got != 0 {
		t.Fatalf("Reset armed the timer: fired %d times, want 0", got)
	}
}

func TestDeferredTimer_resetExtendsTheCountdown(t *testing.T) {
	var fired atomic.Int32
	dt := NewDeferredTimer(500*time.Millisecond, func() { fired.Add(1) })
	dt.Start()
	for i := 0; i < 4; i++ {
		time.Sleep(200 * time.Millisecond)
		dt.Reset()
	}
	// 800ms has passed against a 500ms cap; without Reset it would have fired.
	if got := fired.Load(); got != 0 {
		t.Fatalf("fired %d times while being reset, want 0", got)
	}
	dt.Stop()
}

// The pairing this type exists for: the hook fires after the pacer, so a call
// that spends time queueing does not spend its cap. Uses the real throttle via
// a Runner rather than calling Start by hand, since the ordering inside
// execWithProgress is the thing under test.
func TestDeferredTimer_withStartHook_capSurvivesAPacerWait(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	// Never meant to fire: whether it is armed is asked during the wait, so the
	// test does not race the fake yt-dlp's run time.
	bound := NewDeferredTimer(time.Hour, cancel)
	armed := func() bool {
		bound.mu.Lock()
		defer bound.mu.Unlock()
		return bound.t != nil
	}

	var waits int
	var armedDuringWait bool
	r := New(RunnerConfig{
		Bin:            fakeBinPath(t),
		CookieProvider: func() (string, string) { return "cookie", "valid" },
		// Stands in for the pacer's wait, which begins only once the second call
		// is queued: a cap armed on entry is already armed here.
		Sleep: func(_ context.Context, d time.Duration) error {
			// Only a non-zero duration is a real wait: an idle Runner still
			// calls Sleep, it just asks for nothing.
			if d <= 0 {
				return nil
			}
			waits++
			armedDuringWait = armed()
			return nil
		},
		ThrottleFloor:  time.Hour,
		ThrottleJitter: time.Nanosecond,
	})

	// An idle Runner goes straight through, so the first call is what claims a
	// slot and makes the second one queue. Without it there is no wait and the
	// test proves nothing.
	if _, err := r.Metadata(context.Background(), "https://youtu.be/dQw4w9WgXcQ"); err != nil {
		t.Fatalf("warm-up metadata: %v", err)
	}
	if waits != 0 {
		t.Fatalf("idle runner waited %d times, want 0", waits)
	}

	if _, err := r.Metadata(WithStartHook(ctx, bound.Start), "https://youtu.be/dQw4w9WgXcQ"); err != nil {
		t.Fatalf("metadata: %v", err)
	}
	if armedDuringWait {
		t.Fatal("the cap was armed before the pacer wait, not after it")
	}
	if !bound.Stop() {
		t.Fatal("the cap was never armed")
	}
	if waits != 1 {
		t.Fatalf("queued call waited %d times, want 1 — no wait means this proves nothing", waits)
	}
}

// TestCallWithCap_uncappedIsTheCallersCtx: work fn does after its capped
// yt-dlp call (the refresher's image turns) runs on the caller's ctx, so a cap
// that fires does not cancel it, while the caller's own cancel still does.
func TestCallWithCap_uncappedIsTheCallersCtx(t *testing.T) {
	parent, cancelParent := context.WithCancel(context.Background())
	defer cancelParent()
	_, _ = CallWithCap(parent, time.Millisecond, func(c context.Context) error {
		SignalStart(c) // arm the cap, as a running yt-dlp would
		<-c.Done()     // the cap fires
		u := Uncapped(c)
		if u.Err() != nil {
			t.Fatal("the uncapped ctx was cancelled by the cap")
		}
		cancelParent()
		if u.Err() == nil {
			t.Fatal("the uncapped ctx ignored the caller's cancel")
		}
		return c.Err()
	})
	if Uncapped(context.Background()) != context.Background() {
		t.Fatal("outside CallWithCap, Uncapped must return ctx itself")
	}
}
