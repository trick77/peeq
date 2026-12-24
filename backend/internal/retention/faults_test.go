package retention

import (
	"context"
	"os"
	"testing"

	"github.com/trick77/peeq/internal/faulttest"
	"github.com/trick77/peeq/internal/videos"
)

// logTo rewires the harness's sweeper to a captured logger.
func (h *harness) logTo() *faulttest.Logs {
	log, logs := faulttest.Capture()
	d := h.sw.deps
	d.Logger = log
	h.sw = New(d)
	return logs
}

// Run survives a sweep that fails: it logs it and waits for the next tick.
func TestRun_aFailedSweepIsLogged(t *testing.T) {
	h := newHarness(t, 30)
	logs := h.logTo()
	mediaPath := seedSweepable(t, h, "old")
	faulttest.Hide(t, h.db, "settings", "retention_days")

	// Cancelled up front: Run still does its first sweep, then returns.
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	h.sw.Run(ctx)

	logs.Want(t, "sweep failed", "area", "retention", "err", "retention_days")
	if _, err := os.Stat(mediaPath); err != nil {
		t.Errorf("media removed without a readable retention: %v", err)
	}
}

// The file that will not go is named in the log, since its row no longer
// holds the path, and nothing is reported as reclaimed.
func TestSweepOnce_unremovableFileIsNamed(t *testing.T) {
	h := newHarness(t, 30)
	logs := h.logTo()
	mediaPath := seedSweepable(t, h, "stuck")
	// A directory with something in it cannot be unlinked, by any user.
	if err := os.Remove(mediaPath); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(mediaPath+"/child", 0o755); err != nil {
		t.Fatal(err)
	}

	if err := h.sw.SweepOnce(); err != nil {
		t.Fatalf("SweepOnce: %v", err)
	}

	logs.Want(t, "media removal failed", "video_id", "stuck", "media_path", mediaPath)
	if v, err := h.vs.Get("stuck"); err != nil || v.Status != videos.StatusTombstoned {
		t.Errorf("video = %+v (err %v), want tombstoned", v, err)
	}
	if len(h.rec.events) != 0 {
		t.Errorf("activity = %+v, want none: nothing was reclaimed", h.rec.events)
	}
}
