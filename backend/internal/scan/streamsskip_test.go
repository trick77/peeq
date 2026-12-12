package scan

import (
	"context"
	"testing"

	"github.com/trick77/peeq/internal/store"
)

func (h *scanHarness) streamsMissingAt() string {
	h.t.Helper()
	var at string
	if err := h.db.QueryRow(`SELECT COALESCE(streams_missing_at, '') FROM subscriptions WHERE channel_id = 'UC1'`).Scan(&at); err != nil {
		h.t.Fatal(err)
	}
	return at
}

func (h *scanHarness) scanAgain() {
	h.t.Helper()
	if err := h.sched.scanOnce(context.Background(), h.forceDue()); err != nil {
		h.t.Fatal(err)
	}
}

func (h *scanHarness) streamCalls() int {
	h.lister.mu.Lock()
	defer h.lister.mu.Unlock()
	return h.lister.streamCalls
}

// Most channels have never streamed and have no /streams tab, and every tab is
// a throttled yt-dlp call of its own. A scan that is told the tab does not
// exist remembers it and stops asking for a week.
func TestScan_missingStreamsTabIsNotAskedForAgainForAWeek(t *testing.T) {
	h := newScanHarness(t)
	h.addAndSubscribe("UC1", false, "")
	h.markBaselined("UC1", nil)

	h.scanAgain()
	if got := h.streamCalls(); got != 1 {
		t.Fatalf("first scan made %d streams calls, want 1", got)
	}
	if h.streamsMissingAt() != h.nowStr() {
		t.Fatalf("streams_missing_at = %q, want the scan time %q", h.streamsMissingAt(), h.nowStr())
	}

	h.scanAgain()
	h.scanAgain()
	if got := h.streamCalls(); got != 1 {
		t.Fatalf("later scans made %d streams calls in total, want still 1", got)
	}

	// A week on, the channel may have started streaming: ask once more.
	old := fixedNow.Add(-streamsTabRecheck - 1).Format(store.TimeLayout)
	if _, err := h.db.Exec(`UPDATE subscriptions SET streams_missing_at = ? WHERE channel_id = 'UC1'`, old); err != nil {
		t.Fatal(err)
	}
	h.scanAgain()
	if got := h.streamCalls(); got != 2 {
		t.Fatalf("after the recheck window: %d streams calls, want 2", got)
	}
	if h.streamsMissingAt() != h.nowStr() {
		t.Fatalf("a still-missing tab must restart the window, got %q", h.streamsMissingAt())
	}
}
