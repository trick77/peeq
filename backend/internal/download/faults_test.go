package download

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/trick77/peeq/internal/channels"
	"github.com/trick77/peeq/internal/channelvideos"
	"github.com/trick77/peeq/internal/faulttest"
	"github.com/trick77/peeq/internal/jobs"
	"github.com/trick77/peeq/internal/mediaprobe"
	"github.com/trick77/peeq/internal/videos"
	"github.com/trick77/peeq/internal/ytdlp"
)

// The writes the tests break. Each leaves every other write working.
const (
	jobState    = "UPDATE OF state ON download_jobs"
	videoStatus = "UPDATE OF status ON videos"
)

// faultHarness is a worker with one claimed job for the scanned video "vid",
// logging into the returned Logs.
func faultHarness(t *testing.T, runner *fakeRunner, tune func(*Deps)) (*harness, *jobs.Job, *videos.Video, *faulttest.Logs) {
	t.Helper()
	log, logs := faulttest.Capture()
	h := newHarness(t, runner, func(d *Deps) {
		d.Logger = log
		if tune != nil {
			tune(d)
		}
	})
	if err := h.channels.Upsert(channels.Channel{ID: "UC1", Name: "UC1"}); err != nil {
		t.Fatal(err)
	}
	ledger := channelvideos.New(h.db)
	if err := ledger.Insert(channelvideos.Entry{VideoID: "vid", ChannelID: "UC1", Title: "T", State: channelvideos.StateQueued}); err != nil {
		t.Fatal(err)
	}
	h.worker.deps.Ledger = ledger
	h.enqueue(t, "vid", 0)
	job, err := h.jobs.ClaimNext()
	if err != nil || job == nil {
		t.Fatalf("claim: %v, %v", job, err)
	}
	v, err := h.videos.Get("vid")
	if err != nil || v == nil {
		t.Fatalf("get video: %v, %v", v, err)
	}
	return h, job, v, logs
}

func (h *harness) videoStatus(t *testing.T) string {
	t.Helper()
	v, err := h.videos.Get("vid")
	if err != nil || v == nil {
		t.Fatalf("get video: %v, %v", v, err)
	}
	return v.Status
}

type brokenSummaryJobs struct{}

func (brokenSummaryJobs) Enqueue(string) (int64, error) { return 0, faulttest.Err }

// Settling a job takes several writes. One that fails is logged with the row
// it was about, and the rest of the settling still happens.
func TestSettling_oneFailedWriteDoesNotStopTheRest(t *testing.T) {
	members := &ytdlp.TerminalError{Reason: "members"}
	classify := func(err error) func(*harness, *jobs.Job, *videos.Video) {
		return func(h *harness, j *jobs.Job, v *videos.Video) { h.worker.classify(j, v, err, false) }
	}
	for msg, tc := range map[string]struct {
		block  string
		settle func(*harness, *jobs.Job, *videos.Video)
		about  string // the row the line names: "job_id" or "video_id"
		check  func(*testing.T, *harness, *jobs.Job)
	}{
		"mark canceled failed": {jobState, func(h *harness, j *jobs.Job, v *videos.Video) { h.worker.settleCanceled(j, v) }, "job_id",
			func(t *testing.T, h *harness, _ *jobs.Job) {
				if s := h.videoStatus(t); s != videos.StatusNew {
					t.Errorf("video status = %q, want new", s)
				}
			}},
		"reset video status failed": {videoStatus, func(h *harness, j *jobs.Job, v *videos.Video) { h.worker.settleCanceled(j, v) }, "video_id",
			func(t *testing.T, h *harness, j *jobs.Job) {
				if s := h.jobState(t, j.ID).State; s != jobs.StateCanceled {
					t.Errorf("job state = %q, want canceled", s)
				}
			}},
		// The pause is what protects the account: neither write may cost it.
		"set cookie status failed": {"UPDATE ON settings", classify(ytdlp.ErrBlocked), "",
			func(t *testing.T, h *harness, j *jobs.Job) {
				if s := h.jobState(t, j.ID).State; !h.worker.Paused() || s != jobs.StatePending {
					t.Errorf("paused = %v, job state = %q; want a pause and the job requeued", h.worker.Paused(), s)
				}
			}},
		"requeue on pause failed": {jobState, classify(ytdlp.ErrNoCookie), "job_id",
			func(t *testing.T, h *harness, _ *jobs.Job) {
				if !h.worker.Paused() {
					t.Error("worker not paused")
				}
			}},
		// The kill switch has its own gate: it is no reason to pause.
		"requeue on youtube-pause failed": {jobState, classify(ytdlp.ErrPaused), "job_id",
			func(t *testing.T, h *harness, _ *jobs.Job) {
				if h.worker.Paused() {
					t.Error("worker paused by the kill switch")
				}
			}},
		// YouTube asked for a break: the queue takes it, saved or not.
		"bump failed": {jobState, classify(&ytdlp.RetryableError{Reason: "429"}), "job_id",
			func(t *testing.T, h *harness, _ *jobs.Job) {
				if h.worker.cooldownRemaining() <= 0 {
					t.Error("no cooldown after a host-side failure")
				}
			}},
		"finish failed": {jobState, func(h *harness, j *jobs.Job, v *videos.Video) { h.worker.fail(j, v, 1, "no format", "") }, "job_id",
			func(t *testing.T, h *harness, _ *jobs.Job) {
				if s := h.videoStatus(t); s != videos.StatusError {
					t.Errorf("video status = %q, want error", s)
				}
			}},
		// Parking failed, so the video must not vanish: it shows its error.
		"park unavailable failed": {"UPDATE ON channel_videos", classify(members), "video_id",
			func(t *testing.T, h *harness, _ *jobs.Job) {
				if s := h.videoStatus(t); s != videos.StatusError {
					t.Errorf("video status = %q, want error", s)
				}
			}},
		"discard video failed": {"DELETE ON videos", classify(members), "video_id",
			func(t *testing.T, h *harness, _ *jobs.Job) {
				row, err := h.worker.deps.Ledger.Get("vid")
				if err != nil || row.State != channelvideos.StateUnavailable {
					t.Errorf("ledger row = %+v (err %v), want it parked", row, err)
				}
			}},
	} {
		t.Run(msg, func(t *testing.T) {
			h, job, v, logs := faultHarness(t, &fakeRunner{}, func(d *Deps) {
				d.Backoff = func(int) time.Duration { return time.Hour }
			})
			faulttest.Block(t, h.db, tc.block)

			tc.settle(h, job, v)

			logs.Want(t, msg, "area", "download", "level", "ERROR", "err", "forced failure")
			switch tc.about {
			case "job_id":
				logs.Want(t, msg, "job_id", "1")
			case "video_id":
				logs.Want(t, msg, "video_id", "vid")
			}
			tc.check(t, h, job)
		})
	}
}

// A failed job whose video cannot be marked, and a ledger that cannot be read:
// both leave the job failed.
func TestFail_unwritableVideoAndUnreadableLedger(t *testing.T) {
	t.Run("video", func(t *testing.T) {
		h, job, v, logs := faultHarness(t, &fakeRunner{}, nil)
		faulttest.Block(t, h.db, videoStatus)
		h.worker.fail(job, v, 1, "copyright", "")
		logs.Want(t, "set error status failed", "video_id", "vid", "err", "forced failure")
		if s := h.jobState(t, job.ID).State; s != jobs.StateFailed {
			t.Errorf("job state = %q, want failed", s)
		}
	})
	t.Run("ledger", func(t *testing.T) {
		h, job, v, logs := faultHarness(t, &fakeRunner{}, nil)
		faulttest.Hide(t, h.db, "channel_videos", "unavailable_reason")
		h.worker.fail(job, v, 1, "members only", "members")
		logs.Want(t, "ledger lookup failed", "video_id", "vid", "err", "unavailable_reason")
		if s := h.videoStatus(t); s != videos.StatusError {
			t.Errorf("video status = %q, want error: it was not parked", s)
		}
	})
}

// titled answers the metadata preflight; its downloads succeed.
func titled() *fakeRunner {
	r := probeRunner()
	r.metaFn = func(context.Context, string) (*ytdlp.Meta, error) {
		return &ytdlp.Meta{Title: "T", ChannelID: "UC1", Channel: "C"}, nil
	}
	return r
}

type brokenChannels struct{}

func (brokenChannels) Upsert(channels.Channel) error { return faulttest.Err }

// What a job comes to when something it needs before the download fails: only
// what the download cannot do without stops it.
func TestProcess_failuresBeforeTheDownload(t *testing.T) {
	for msg, tc := range map[string]struct {
		breakIt  func(*testing.T, *harness)
		state    string
		attempts int
		jobErr   string
		calls    int
	}{
		"load video failed": {func(t *testing.T, h *harness) { faulttest.Hide(t, h.db, "videos", "title") },
			jobs.StateFailed, 0, "load video", 0},
		// Not the job's fault: requeued without spending an attempt.
		"load settings failed": {func(t *testing.T, h *harness) { faulttest.Hide(t, h.db, "settings", "format_preset") },
			jobs.StatePending, 0, "load settings", 0},
		"requeue after settings error failed": {func(t *testing.T, h *harness) {
			faulttest.Hide(t, h.db, "settings", "format_preset")
			faulttest.Block(t, h.db, jobState)
		}, jobs.StateRunning, 0, "", 0},
		"save metadata failed": {func(t *testing.T, h *harness) { faulttest.Block(t, h.db, "UPDATE OF title ON videos") },
			jobs.StatePending, 1, "save metadata", 0},
		"cache channel failed": {func(_ *testing.T, h *harness) { h.worker.deps.Channels = brokenChannels{} },
			jobs.StateDone, 0, "", 1},
		"read transcript source failed": {func(t *testing.T, h *harness) { faulttest.Hide(t, h.db, "video_transcripts", "source") },
			jobs.StateDone, 0, "", 1},
	} {
		t.Run(msg, func(t *testing.T) {
			runner := titled()
			h, job, _, logs := faultHarness(t, runner, nil)
			tc.breakIt(t, h)

			h.worker.process(t.Context(), job)

			logs.Want(t, msg, "area", "download", "job_id", "1")
			if n := runner.calls(); n != tc.calls {
				t.Errorf("downloads started = %d, want %d", n, tc.calls)
			}
			var state, jobErr string
			var attempts int
			if err := h.db.QueryRow(`SELECT state, attempts, COALESCE(last_error, '') FROM download_jobs WHERE id = ?`, job.ID).
				Scan(&state, &attempts, &jobErr); err != nil {
				t.Fatal(err)
			}
			if state != tc.state || attempts != tc.attempts || !strings.Contains(jobErr, tc.jobErr) {
				t.Errorf("job = (%s, %d, %q), want (%s, %d, %q)", state, attempts, jobErr, tc.state, tc.attempts, tc.jobErr)
			}
		})
	}
}

// The media file is the download. Whatever fails around it, the video is
// downloaded, and a sidecar that was not stored stays on disk.
func TestSucceed_assetFailuresKeepTheDownload(t *testing.T) {
	type result struct{ thumb, vtt bool } // still on disk afterwards
	for msg, tc := range map[string]struct {
		tune    func(*Deps)
		breakIt func(t *testing.T, h *harness, dir string)
		level   string
		left    result
	}{
		"probe failed; leaving it to the backfill sweep": {
			tune: func(d *Deps) { d.Prober = &stubProber{err: faulttest.Err} }, level: "WARN"},
		"store probe failed": {
			tune:    func(d *Deps) { d.Prober = &stubProber{info: mediaprobe.Info{Container: "mp4"}} },
			breakIt: func(t *testing.T, h *harness, _ string) { faulttest.Block(t, h.db, "UPDATE OF probed_at ON videos") }, level: "ERROR"},
		"read transcript failed": {
			breakIt: func(t *testing.T, _ *harness, dir string) { replaceByDir(t, filepath.Join(dir, "vid.en.vtt")) },
			level:   "WARN", left: result{vtt: true}},
		"store transcript failed": {
			breakIt: func(t *testing.T, h *harness, _ string) { faulttest.Block(t, h.db, "INSERT ON video_transcripts") },
			level:   "WARN", left: result{vtt: true}},
		"read thumbnail failed": {
			breakIt: func(t *testing.T, _ *harness, dir string) { replaceByDir(t, filepath.Join(dir, "vid.webp")) },
			level:   "WARN", left: result{thumb: true}},
		"store thumbnail failed": {
			breakIt: func(t *testing.T, h *harness, _ string) { faulttest.Block(t, h.db, "INSERT ON video_thumbnails") },
			level:   "WARN", left: result{thumb: true}},
		"enqueue summary job failed": {
			tune: func(d *Deps) { d.SummaryJobs = brokenSummaryJobs{} }, level: "ERROR"},
	} {
		t.Run(msg, func(t *testing.T) {
			mediaDir := t.TempDir()
			dir := filepath.Join(mediaDir, "UC1", "vid")
			if err := os.MkdirAll(dir, 0o755); err != nil {
				t.Fatal(err)
			}
			for _, f := range []string{"vid.mp4", "vid.webp", "vid.en.vtt"} {
				if err := os.WriteFile(filepath.Join(dir, f), []byte("x"), 0o644); err != nil {
					t.Fatal(err)
				}
			}
			h, job, v, logs := faultHarness(t, &fakeRunner{}, func(d *Deps) {
				d.MediaDir = mediaDir
				if tc.tune != nil {
					tc.tune(d)
				}
			})
			if tc.breakIt != nil {
				tc.breakIt(t, h, dir)
			}

			h.worker.succeed(t.Context(), job, v, &ytdlp.Result{
				MediaPath:       filepath.Join(dir, "vid.mp4"),
				ThumbnailPath:   filepath.Join(dir, "vid.webp"),
				SubtitleRelPath: filepath.Join("UC1", "vid", "vid.en.vtt"),
			})

			logs.Want(t, msg, "area", "download", "video_id", "vid", "level", tc.level)
			if s := h.videoStatus(t); s != videos.StatusDownloaded {
				t.Errorf("video status = %q, want downloaded", s)
			}
			if s := h.jobState(t, job.ID).State; s != jobs.StateDone {
				t.Errorf("job state = %q, want done", s)
			}
			if got := (result{exists(filepath.Join(dir, "vid.webp")), exists(filepath.Join(dir, "vid.en.vtt"))}); got != tc.left {
				t.Errorf("left on disk %+v, want %+v", got, tc.left)
			}
			var probed bool
			if err := h.db.QueryRow(`SELECT probed_at IS NOT NULL FROM videos WHERE id = 'vid'`).Scan(&probed); err != nil {
				t.Fatal(err)
			}
			if probed {
				t.Error("recorded as probed; the backfill sweep would never retry it")
			}
		})
	}
}

func exists(path string) bool { _, err := os.Stat(path); return err == nil }

// replaceByDir makes reading path fail while it still exists, for any user.
func replaceByDir(t *testing.T, path string) {
	t.Helper()
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(path, "child"), 0o755); err != nil {
		t.Fatal(err)
	}
}

// A runner that panics costs its own job, not the queue.
func TestRun_panicDoesNotStopTheQueue(t *testing.T) {
	log, logs := faulttest.Capture()
	h := newHarness(t, &fakeRunner{
		fn: func(_ context.Context, _ int, req ytdlp.DownloadReq, _ func(ytdlp.Progress)) (*ytdlp.Result, error) {
			if req.VideoID == "bad" {
				panic("bad output")
			}
			return &ytdlp.Result{MediaPath: "/m/ok.mp4"}, nil
		},
	}, func(d *Deps) { d.Logger = log })
	h.enqueue(t, "bad", 1)
	h.enqueue(t, "vid", 0)
	runWorker(t, h.worker)

	waitForVideoStatus(t, h, "vid", videos.StatusDownloaded)
	logs.Want(t, "recovered from panic", "area", "download", "job_id", "1", "panic", "bad output")
}

// An unreadable queue is polled again, not given up on.
func TestRun_unreadableQueueIsRetried(t *testing.T) {
	log, logs := faulttest.Capture()
	h := newHarness(t, probeRunner(), func(d *Deps) { d.Logger = log })
	h.enqueue(t, "vid", 0)
	faulttest.Hide(t, h.db, "download_jobs", "state")
	runWorker(t, h.worker)

	waitFor(t, "a failed claim", func() bool { return logs.Has("claim failed", "area", "download", "err", "state") })
	logs.Want(t, "reset orphans failed", "err", "state")
	if _, err := h.db.Exec(`ALTER TABLE download_jobs RENAME COLUMN state_hidden TO state`); err != nil {
		t.Fatal(err)
	}
	waitForVideoStatus(t, h, "vid", videos.StatusDownloaded)
}

// Canceling a pending job that cannot be written answers "not canceled".
func TestCancel_failedWriteIsNotACancel(t *testing.T) {
	log, logs := faulttest.Capture()
	h := newHarness(t, &fakeRunner{}, func(d *Deps) { d.Logger = log })
	id := h.enqueue(t, "vid", 0)
	faulttest.Block(t, h.db, jobState)

	if h.worker.Cancel(id) {
		t.Error("reported a cancel that was not written")
	}
	logs.Want(t, "cancel pending job failed", "job_id", "1", "err", "forced failure")
	if s := h.jobState(t, id).State; s != jobs.StatePending {
		t.Errorf("job state = %q, want pending", s)
	}
}

// The disk guard fails open: what it cannot read must not wedge the queue.
func TestCheckDiskSpace_unreadableFailsOpen(t *testing.T) {
	for msg, tc := range map[string]struct {
		freeErr error
		hide    bool
	}{
		"disk check failed, settings unreadable":   {hide: true},
		"disk check failed, free space unreadable": {freeErr: errors.New("statfs: I/O error")},
	} {
		t.Run(msg, func(t *testing.T) {
			log, logs := faulttest.Capture()
			h := newHarness(t, &fakeRunner{}, func(d *Deps) {
				d.Logger, d.MediaDir = log, "/media"
				d.FreeBytes = func(string) (uint64, error) { return 0, tc.freeErr }
			})
			if tc.hide {
				faulttest.Hide(t, h.db, "settings", "min_free_gb")
			}
			if !h.worker.checkDiskSpace(t.Context()) || h.worker.LowDisk() {
				t.Error("an unreadable disk check stopped the worker")
			}
			logs.Want(t, msg, "area", "download", "level", "ERROR")
		})
	}
}
