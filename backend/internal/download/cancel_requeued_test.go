package download

import (
	"testing"

	"github.com/trick77/peeq/internal/jobs"
	"github.com/trick77/peeq/internal/videos"
)

// A video that was already in the Library and is queued again goes back to
// what it was when that job is cancelled. Left 'new' or 'queued' the Library
// hides it, Re-download refuses it, and retention never looks at its file.
func TestCancel_requeuedVideoReturnsToWhatItWas(t *testing.T) {
	for name, tc := range map[string]struct {
		seed string // the row before it was queued again
		want string
	}{
		"downloaded": {`UPDATE videos SET status = 'downloaded', media_path = '/m/vid.mp4', downloaded_at = '2026-01-01 00:00:00'`, videos.StatusDownloaded},
		"tombstoned": {`UPDATE videos SET status = 'tombstoned', media_path = '', downloaded_at = '2026-01-01 00:00:00'`, videos.StatusTombstoned},
		"never had":  {`UPDATE videos SET status = 'error'`, videos.StatusNew},
	} {
		requeue := func(t *testing.T) (*harness, int64) {
			h := newHarness(t, &fakeRunner{}, nil)
			if err := h.videos.Upsert(videos.Video{ID: "vid", URL: "https://youtu.be/vid"}); err != nil {
				t.Fatal(err)
			}
			if _, err := h.db.Exec(tc.seed); err != nil {
				t.Fatal(err)
			}
			id, err := h.videos.EnqueueDownload("vid", 0)
			if err != nil {
				t.Fatal(err)
			}
			return h, id
		}
		t.Run(name+"/pending", func(t *testing.T) {
			h, id := requeue(t)

			if !h.worker.Cancel(id) {
				t.Fatal("Cancel(pending job) = false")
			}

			if s := h.videoStatus(t); s != tc.want {
				t.Errorf("video status = %q, want %q", s, tc.want)
			}
		})
		t.Run(name+"/running", func(t *testing.T) {
			h, _ := requeue(t)
			job, err := h.jobs.ClaimNext()
			if err != nil || job == nil {
				t.Fatalf("claim: %+v %v", job, err)
			}

			h.worker.settleCanceled(job)

			if s := h.jobState(t, job.ID).State; s != jobs.StateCanceled {
				t.Errorf("job state = %q, want canceled", s)
			}
			if s := h.videoStatus(t); s != tc.want {
				t.Errorf("video status = %q, want %q", s, tc.want)
			}
		})
	}
}
