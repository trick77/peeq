package ytdlp

import (
	"context"
	"slices"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"
)

// A paused timer does not fire however long the pause lasts, and the Reset
// that ends the pause gives the full window again.
func TestDeferredTimer_pauseHoldsUntilTheNextReset(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var fired atomic.Bool
		dt := NewDeferredTimer(time.Minute, func() { fired.Store(true) })
		dt.Start()

		dt.Pause()
		time.Sleep(time.Hour)
		synctest.Wait()
		if fired.Load() {
			t.Fatal("fired while paused")
		}

		dt.Reset()
		time.Sleep(59 * time.Second)
		synctest.Wait()
		if fired.Load() {
			t.Fatal("fired before the window after the resume was over")
		}
		time.Sleep(2 * time.Second)
		synctest.Wait()
		if !fired.Load() {
			t.Fatal("did not fire once the window after the resume was over")
		}
	})
}

// recordedWatch notes what a download told its watch, in order, together
// with the Runner's sleeps.
type recordedWatch struct {
	mu     sync.Mutex
	events []string
}

func (w *recordedWatch) note(e string) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.events = append(w.events, e)
}

func (w *recordedWatch) Reset() { w.note("reset") }
func (w *recordedWatch) Pause() { w.note("pause") }

// A download is alive for as long as yt-dlp says anything, not only while it
// reports a percentage: merging says "[Merger]" and nothing else. And the
// pause before the caption call is the Runner waiting, not yt-dlp gone quiet,
// so the watch is paused across it.
func TestDownload_tellsItsWatchAboutEveryLineAndThePause(t *testing.T) {
	t.Setenv("FAKE_YTDLP_ID", "dQw4w9WgXcQ")
	t.Setenv("FAKE_YTDLP_CHANNEL_ID", "UCuAXFkgsw1L7xaCfnd5JJOw")
	t.Setenv("FAKE_YTDLP_EXTRA_LINES", "[Merger] Merging formats into \"x.mp4\"")
	watch := &recordedWatch{}
	now := time.Date(2026, 7, 22, 12, 0, 0, 0, time.UTC)
	r := New(RunnerConfig{
		Bin:            fakeBinPath(t),
		CookieProvider: func() (string, string) { return "cookie-text", "valid" },
		Now:            func() time.Time { return now },
		Sleep: func(context.Context, time.Duration) error {
			watch.note("sleep")
			return nil
		},
		MediaDir: t.TempDir(),
	})

	_, err := r.Download(WithWatch(context.Background(), watch), DownloadReq{
		URL: "https://youtu.be/dQw4w9WgXcQ", VideoID: "dQw4w9WgXcQ", Format: "best-mp4",
	}, nil)
	if err != nil {
		t.Fatalf("Download: %v", err)
	}

	watch.mu.Lock()
	defer watch.mu.Unlock()
	pause := slices.Index(watch.events, "pause")
	if pause < 0 {
		t.Fatalf("the watch was never paused: %v", watch.events)
	}
	// Two percent lines and the merger line, all before the pause.
	var lines int
	for _, e := range watch.events[:pause] {
		if e == "reset" {
			lines++
		}
	}
	if lines < 3 {
		t.Errorf("%d resets before the pause in %v, want one per line of output (3)", lines, watch.events)
	}
	if len(watch.events) < pause+3 || watch.events[pause+1] != "sleep" || watch.events[pause+2] != "reset" {
		t.Errorf("around the pause: %v, want pause, sleep, reset", watch.events)
	}
}
