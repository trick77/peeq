package download

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/trick77/peeq/internal/activity"
	"github.com/trick77/peeq/internal/videos"
	"github.com/trick77/peeq/internal/ytdlp"
)

// TestSucceed_persistFailureRetriesThenErrors: the job's 'done' and the video's
// 'downloaded' land together or not at all. When they do not, the job takes the
// ordinary retry ladder and the file just written is removed, since no row
// points at it. Once the ladder runs out the video is in 'error' with the
// cause. It used to be left in 'downloading' forever behind a job already
// marked 'done'.
func TestSucceed_persistFailureRetriesThenErrors(t *testing.T) {
	mediaDir := t.TempDir()
	rec := &recorder{}
	runner := &fakeRunner{
		fn: func(_ context.Context, _ int, req ytdlp.DownloadReq, _ func(ytdlp.Progress)) (*ytdlp.Result, error) {
			dir := filepath.Join(mediaDir, "chan1", req.VideoID)
			if err := os.MkdirAll(dir, 0o755); err != nil {
				t.Fatal(err)
			}
			path := filepath.Join(dir, req.VideoID+".mp4")
			if err := os.WriteFile(path, []byte("VIDEO"), 0o644); err != nil {
				t.Fatal(err)
			}
			return &ytdlp.Result{MediaPath: path, FormatUsed: "f"}, nil
		},
	}
	h := newHarness(t, runner, func(d *Deps) { d.Activity = rec; d.MediaDir = mediaDir })
	job := h.enqueue(t, "vid1", 0)
	if _, err := h.db.Exec(`UPDATE download_jobs SET max_attempts = 2 WHERE id = ?`, job); err != nil {
		t.Fatal(err)
	}
	// SetDownloaded is the only writer of media_path on this path, so the
	// job tables and SetStatus stay writable for the retry ladder.
	if _, err := h.db.Exec(`CREATE TRIGGER block_downloaded BEFORE UPDATE OF media_path ON videos
		BEGIN SELECT RAISE(ABORT, 'boom'); END`); err != nil {
		t.Fatalf("create trigger: %v", err)
	}
	runWorker(t, h.worker)

	waitFor(t, "job failed", func() bool { return h.jobState(t, job).State == "failed" })
	waitForVideoStatus(t, h, "vid1", videos.StatusError)

	if c := runner.calls(); c != 2 {
		t.Fatalf("download attempts = %d, want the ladder's 2", c)
	}
	v, err := h.videos.Get("vid1")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(v.ErrorMessage, "boom") {
		t.Fatalf("error_message = %q, want the cause of the failed save", v.ErrorMessage)
	}
	if _, err := os.Stat(filepath.Join(mediaDir, "chan1", "vid1", "vid1.mp4")); !os.IsNotExist(err) {
		t.Fatalf("media file left on disk with no row pointing at it (stat err = %v)", err)
	}
	// fail writes the video's status before it records the Activity row.
	waitFor(t, "activity row", func() bool { return len(rec.all()) == 1 })
	evs := rec.all()
	if evs[0].Kind != activity.KindDownload || evs[0].Outcome != activity.OutcomeFail {
		t.Fatalf("activity = %+v, want one download failure row", evs)
	}
}
