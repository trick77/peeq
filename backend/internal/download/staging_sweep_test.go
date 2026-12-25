package download

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/trick77/peeq/internal/ytdlp"
)

// At boot the worker clears the partial downloads no job will continue. One
// whose job is still pending is the retry's to resume and stays.
func TestRun_sweepsStagingNoJobWillContinue(t *testing.T) {
	mediaDir := t.TempDir()
	stage := func(id string) string {
		dir := filepath.Join(mediaDir, ".staging", id)
		if err := os.MkdirAll(dir, 0o750); err != nil {
			t.Fatal(err)
		}
		return dir
	}
	abandoned, resumable := stage("gone"), stage("vid")

	var sawResumable bool
	runner := &fakeRunner{
		fn: func(_ context.Context, _ int, _ ytdlp.DownloadReq, _ func(ytdlp.Progress)) (*ytdlp.Result, error) {
			_, err := os.Stat(resumable)
			sawResumable = err == nil
			return &ytdlp.Result{MediaPath: "/m/vid.mp4", FormatUsed: "f"}, nil
		},
	}
	h := newHarness(t, runner, func(d *Deps) {
		d.MediaDir = mediaDir
		d.FreeBytes = func(string) (uint64, error) { return 1 << 62, nil }
	})
	id := h.enqueue(t, "vid", 0)
	runWorker(t, h.worker)

	// The sweep runs before the first claim, so a finished job means it ran.
	waitFor(t, "job done", func() bool { return h.jobState(t, id).State == "done" })
	if _, err := os.Stat(abandoned); !os.IsNotExist(err) {
		t.Errorf("the partial of a video with no job is still there (stat: %v)", err)
	}
	if !sawResumable {
		t.Error("the partial of a pending job was swept before its download ran")
	}
}
