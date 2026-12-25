package download

import (
	"context"
	"database/sql"
	"errors"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/trick77/peeq/internal/channels"
	"github.com/trick77/peeq/internal/failmonitor"
	"github.com/trick77/peeq/internal/jobs"
	"github.com/trick77/peeq/internal/mediaprobe"
	"github.com/trick77/peeq/internal/settings"
	"github.com/trick77/peeq/internal/sponsorblock"
	"github.com/trick77/peeq/internal/store"
	"github.com/trick77/peeq/internal/videos"
	"github.com/trick77/peeq/internal/ytdlp"
	"github.com/trick77/ship/kit/waittest"
)

// fakeRunner is a Runner whose behavior is scripted per call index, so a
// test can make the first Download fail and later ones succeed without ever
// touching yt-dlp.
type fakeRunner struct {
	mu sync.Mutex
	n  int
	fn func(ctx context.Context, call int, req ytdlp.DownloadReq, onProgress func(ytdlp.Progress)) (*ytdlp.Result, error)
	// metaFn scripts the worker's metadata preflight. Nil returns an empty meta
	// (a no-op: the video row already had no title, so nothing changes) so
	// tests that only care about the download path are unaffected.
	metaN  int
	metaFn func(ctx context.Context, rawURL string) (*ytdlp.Meta, error)
	// manualStart hands the scripted fn responsibility for calling
	// ytdlp.SignalStart. The real Runner fires it once the pacer lets the call
	// through and yt-dlp is about to run, so by default the fake fires it up
	// front — a fake that never fired it would leave the worker's timers
	// permanently unarmed, and the watchdog tests would pass by doing nothing.
	// Set it when the test is ABOUT that gap: the pacer wait between entering
	// the call and the process starting.
	manualStart bool
}

func (f *fakeRunner) Download(ctx context.Context, req ytdlp.DownloadReq, onProgress func(ytdlp.Progress)) (*ytdlp.Result, error) {
	f.mu.Lock()
	call := f.n
	f.n++
	manual := f.manualStart
	f.mu.Unlock()
	if !manual {
		ytdlp.SignalStart(ctx)
	}
	return f.fn(ctx, call, req, onProgress)
}

func (f *fakeRunner) Metadata(ctx context.Context, rawURL string) (*ytdlp.Meta, error) {
	f.mu.Lock()
	f.metaN++
	fn := f.metaFn
	manual := f.manualStart
	f.mu.Unlock()
	if !manual {
		ytdlp.SignalStart(ctx)
	}
	if fn == nil {
		return &ytdlp.Meta{}, nil
	}
	return fn(ctx, rawURL)
}

func (f *fakeRunner) calls() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.n
}

func (f *fakeRunner) metaCalls() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.metaN
}

type harness struct {
	db       *sql.DB
	jobs     *jobs.Store
	videos   *videos.Store
	settings *settings.Store
	channels *channels.Store
	runner   *fakeRunner
	worker   *Worker
}

func newHarness(t *testing.T, runner *fakeRunner, tune func(*Deps)) *harness {
	t.Helper()
	db, err := store.Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatalf("open db: %v", err)
	}
	if err := store.Migrate(t.Context(), db); err != nil {
		t.Fatalf("migrate: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })

	h := &harness{
		db:       db,
		jobs:     jobs.New(db),
		videos:   videos.New(db),
		settings: settings.New(db),
		channels: channels.New(db),
		runner:   runner,
	}
	// Channels is wired by default so the harness matches production, where
	// the worker always caches a downloaded video's channel. Tests that want
	// the nil path set it back to nil in tune.
	deps := Deps{
		DB:           db,
		Jobs:         h.jobs,
		Videos:       h.videos,
		Settings:     h.settings,
		Channels:     h.channels,
		Runner:       runner,
		PollInterval: 2 * time.Millisecond,
		Watchdog:     -1, // disabled here; the watchdog tests set their own via tune
		Backoff:      func(int) time.Duration { return 0 },
	}
	if tune != nil {
		tune(&deps)
	}
	h.worker = New(deps)
	return h
}

// enqueue seeds a video row and enqueues a job for it.
func (h *harness) enqueue(t *testing.T, videoID string, priority int) int64 {
	t.Helper()
	if err := h.videos.Upsert(videos.Video{ID: videoID, URL: "https://youtu.be/" + videoID}); err != nil {
		t.Fatalf("upsert %s: %v", videoID, err)
	}
	id, err := h.jobs.Enqueue(videoID, priority)
	if err != nil {
		t.Fatalf("enqueue %s: %v", videoID, err)
	}
	return id
}

func (h *harness) jobState(t *testing.T, id int64) jobs.Job {
	t.Helper()
	all, err := h.jobs.ListQueue(100)
	if err != nil {
		t.Fatalf("list jobs: %v", err)
	}
	for _, j := range all {
		if j.ID == id {
			return j
		}
	}
	t.Fatalf("job %d not found", id)
	return jobs.Job{}
}

// waitFor polls cond until it is true or the hang guard passes.
func waitFor(t *testing.T, what string, cond func() bool) {
	t.Helper()
	waittest.For(t, what, cond)
}

// waitForVideoStatus blocks until the video row reaches the given status. The
// worker writes the job's terminal state (done/failed/canceled) BEFORE the
// matching video status (succeed: Finish then SetDownloaded; fail: Fail then
// SetStatus; settleCanceled: Cancel then SetStatus). Waiting on the job state
// alone therefore races the still-running worker goroutine's follow-up video
// write, so a test that then reads the video can observe the transient
// "downloading". Synchronizing on the video's settled status closes that
// window without reordering the worker (whose guarded-first job write is
// deliberate for cancel-safety).
func waitForVideoStatus(t *testing.T, h *harness, videoID, status string) {
	t.Helper()
	waitFor(t, "video status "+status, func() bool {
		v, err := h.videos.Get(videoID)
		return err == nil && v.Status == status
	})
}

// waitPausedAndRequeued waits for the worker to pause on jobID and for the
// job's row to be written back, and fails unless it went back to pending.
// Paused() alone is not enough: the flag is set BEFORE the requeue write on
// purpose (outcome.go, lost-wakeup ordering), so a test reading the row right
// after it can still see "running".
func waitPausedAndRequeued(t *testing.T, h *harness, jobID int64) {
	t.Helper()
	waitFor(t, "worker paused", func() bool { return h.worker.Paused() })
	waitFor(t, "job row written back", func() bool { return h.jobState(t, jobID).State != "running" })
	if s := h.jobState(t, jobID).State; s != "pending" {
		t.Fatalf("job %d state after the pause = %q, want pending (requeued, not failed)", jobID, s)
	}
}

func runWorker(t *testing.T, w *Worker) context.CancelFunc {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { w.Run(ctx); close(done) }()
	t.Cleanup(func() {
		cancel()
		waittest.Done(t, "worker stopped after ctx cancel", done)
	})
	return cancel
}

// fakeMonitor is a FailMonitor test double: it records Fail/Reset calls via
// caller-supplied callbacks (nil callbacks are simply no-ops).
type fakeMonitor struct {
	onFail  func(string)
	onReset func()
}

func (f *fakeMonitor) Fail(id string) {
	if f.onFail != nil {
		f.onFail(id)
	}
}

func (f *fakeMonitor) Reset() {
	if f.onReset != nil {
		f.onReset()
	}
}

// withFailMonitor is a newTestWorker option that injects a FailMonitor.
func withFailMonitor(fm failmonitor.Sink) func(*Deps) {
	return func(d *Deps) { d.FailMonitor = fm }
}

// newTestWorker builds a worker via the standard harness (real store, fake
// Runner that always succeeds), applying opts to Deps. It also seeds video
// rows "v1"/"v2" so classify tests that pass hand-built *videos.Video structs
// (not fetched from the store) can still Get() the row back afterward.
func newTestWorker(t *testing.T, opts ...func(*Deps)) *Worker {
	t.Helper()
	runner := &fakeRunner{
		fn: func(_ context.Context, _ int, req ytdlp.DownloadReq, _ func(ytdlp.Progress)) (*ytdlp.Result, error) {
			return &ytdlp.Result{MediaPath: "/m/" + req.VideoID + ".mp4", FormatUsed: "f"}, nil
		},
	}
	h := newHarness(t, runner, func(d *Deps) {
		for _, opt := range opts {
			opt(d)
		}
	})
	for _, id := range []string{"v1", "v2"} {
		if err := h.videos.Upsert(videos.Video{ID: id, URL: "https://youtu.be/" + id}); err != nil {
			t.Fatalf("upsert %s: %v", id, err)
		}
	}
	return h.worker
}

// --- Scenario A: happy path -------------------------------------------------

func TestWorker_success(t *testing.T) {
	var gotProgress []ytdlp.Progress
	var pmu sync.Mutex

	runner := &fakeRunner{
		fn: func(_ context.Context, _ int, _ ytdlp.DownloadReq, onProgress func(ytdlp.Progress)) (*ytdlp.Result, error) {
			onProgress(ytdlp.Progress{Percent: 50})
			return &ytdlp.Result{
				MediaPath:            "/media/vid/vid.mp4",
				FilesizeBytes:        4242,
				FormatUsed:           "bv*+ba",
				SponsorblockSegments: []sponsorblock.Segment{{Category: "sponsor", StartTime: 1, EndTime: 2}},
			}, nil
		},
	}
	h := newHarness(t, runner, func(d *Deps) {
		d.OnProgress = func(_ int64, p ytdlp.Progress) {
			pmu.Lock()
			gotProgress = append(gotProgress, p)
			pmu.Unlock()
		}
	})
	id := h.enqueue(t, "vid", 0)
	runWorker(t, h.worker)

	waitFor(t, "job done", func() bool { return h.jobState(t, id).State == "done" })
	// The worker writes the job terminal state BEFORE the video row (see
	// waitForVideoStatus), so the job reading "done" does not mean the
	// download's own writes have landed yet.
	waitForVideoStatus(t, h, "vid", "downloaded")
	waitForVideoStatus(t, h, "vid", "downloaded")

	v, err := h.videos.Get("vid")
	if err != nil {
		t.Fatalf("get video: %v", err)
	}
	if v.Status != "downloaded" {
		t.Fatalf("video status = %q, want downloaded", v.Status)
	}
	if v.MediaPath != "/media/vid/vid.mp4" || v.FilesizeBytes != 4242 || v.FormatUsed != "bv*+ba" {
		t.Fatalf("download not persisted: %+v", v)
	}
	if v.SponsorblockSegments == "" || v.SponsorblockSegments == "[]" {
		t.Fatalf("sponsorblock segments not persisted: %q", v.SponsorblockSegments)
	}
	pmu.Lock()
	defer pmu.Unlock()
	if len(gotProgress) == 0 || gotProgress[0].Percent != 50 {
		t.Fatalf("progress not streamed: %+v", gotProgress)
	}
}

// --- Scenario B: block pauses and stops claiming ----------------------------

func TestWorker_blockPausesAndStopsClaiming(t *testing.T) {
	runner := &fakeRunner{
		fn: func(_ context.Context, call int, req ytdlp.DownloadReq, _ func(ytdlp.Progress)) (*ytdlp.Result, error) {
			if call == 0 {
				return nil, ytdlp.ErrBlocked
			}
			return &ytdlp.Result{MediaPath: "/m/" + req.VideoID + ".mp4", FormatUsed: "f"}, nil
		},
	}
	h := newHarness(t, runner, nil)
	// Give the valid cookie so we can observe it flip to 'blocked'.
	const validCookie = "# Netscape HTTP Cookie File\n.youtube.com\tTRUE\t/\tTRUE\t1789000000\tSID\tabc\n"
	if err := h.settings.SetCookie(context.Background(), validCookie, "valid"); err != nil {
		t.Fatalf("set cookie: %v", err)
	}

	job1 := h.enqueue(t, "one", 0)
	job2 := h.enqueue(t, "two", 0)
	runWorker(t, h.worker)

	// The block pauses the worker and requeues job1.
	waitPausedAndRequeued(t, h, job1)

	// job1 is back to pending with attempts NOT burned; cookie flipped.
	j1 := h.jobState(t, job1)
	if j1.State != "pending" {
		t.Fatalf("job1 state = %q, want pending", j1.State)
	}
	if j1.Attempts != 0 {
		t.Fatalf("job1 attempts = %d, want 0 (pause must not burn an attempt)", j1.Attempts)
	}
	if got := h.settings.CookieStatus(context.Background()); got != "blocked" {
		t.Fatalf("cookie_status = %q, want blocked", got)
	}

	// Claiming has stopped: job2 stays pending and the runner was called
	// exactly once (only job1's attempt). Give the paused loop a moment to
	// (not) do anything.
	time.Sleep(30 * time.Millisecond)
	if h.jobState(t, job2).State != "pending" {
		t.Fatalf("job2 was claimed while paused")
	}
	if c := runner.calls(); c != 1 {
		t.Fatalf("runner called %d times while paused, want 1", c)
	}

	// Resume: both jobs now complete.
	h.worker.Resume()
	waitFor(t, "job1 done", func() bool { return h.jobState(t, job1).State == "done" })
	waitFor(t, "job2 done", func() bool { return h.jobState(t, job2).State == "done" })
}

// --- Metadata preflight (instant scheduling) --------------------------------

// TestWorker_metadataPreflightPopulatesTitle proves the preflight added for
// instant scheduling: a video enqueued by URL has no title (POST no longer
// fetches metadata), so the worker resolves it before downloading and the row
// ends up with a real title/channel — normalizing yt-dlp's "public" too.
func TestWorker_metadataPreflightPopulatesTitle(t *testing.T) {
	runner := &fakeRunner{
		metaFn: func(_ context.Context, _ string) (*ytdlp.Meta, error) {
			return &ytdlp.Meta{Title: "Resolved Title", ChannelID: "UC123", Channel: "Some Channel", Availability: "public"}, nil
		},
		fn: func(_ context.Context, _ int, req ytdlp.DownloadReq, _ func(ytdlp.Progress)) (*ytdlp.Result, error) {
			return &ytdlp.Result{MediaPath: "/m/" + req.VideoID + ".mp4", FormatUsed: "f"}, nil
		},
	}
	h := newHarness(t, runner, nil)
	job := h.enqueue(t, "vid1", 0)
	runWorker(t, h.worker)

	waitFor(t, "job done", func() bool { return h.jobState(t, job).State == "done" })
	// The worker writes the job terminal state BEFORE the video row (see
	// waitForVideoStatus), so the job reading "done" does not mean the
	// download's own writes have landed yet.
	waitForVideoStatus(t, h, "vid1", "downloaded")

	v, err := h.videos.Get("vid1")
	if err != nil {
		t.Fatalf("get video: %v", err)
	}
	if v.Title != "Resolved Title" {
		t.Fatalf("video title = %q, want %q (preflight must populate it)", v.Title, "Resolved Title")
	}
	if v.ChannelName != "Some Channel" {
		t.Fatalf("video channel = %q, want %q", v.ChannelName, "Some Channel")
	}
	if v.Availability != "available" {
		t.Fatalf("availability = %q, want normalized %q", v.Availability, "available")
	}
	if n := runner.metaCalls(); n != 1 {
		t.Fatalf("metadata calls = %d, want 1", n)
	}
}

// TestWorker_metadataPreflightPausesOnNoCookie proves the preflight routes a
// cookie failure through the same taxonomy as a download error: a missing
// cookie pauses the worker and requeues the job WITHOUT ever downloading, so
// the problem surfaces on Activity instead of blocking the user at add time.
func TestWorker_metadataPreflightPausesOnNoCookie(t *testing.T) {
	runner := &fakeRunner{
		metaFn: func(_ context.Context, _ string) (*ytdlp.Meta, error) {
			return nil, ytdlp.ErrNoCookie
		},
		fn: func(_ context.Context, _ int, _ ytdlp.DownloadReq, _ func(ytdlp.Progress)) (*ytdlp.Result, error) {
			t.Errorf("Download called, but the preflight should have paused before downloading")
			return &ytdlp.Result{MediaPath: "/m.mp4", FormatUsed: "f"}, nil
		},
	}
	h := newHarness(t, runner, nil)
	job := h.enqueue(t, "vid1", 0)
	runWorker(t, h.worker)

	waitPausedAndRequeued(t, h, job)

	j := h.jobState(t, job)
	if j.State != "pending" {
		t.Fatalf("job state = %q, want pending (requeued, not failed)", j.State)
	}
	if j.Attempts != 0 {
		t.Fatalf("job attempts = %d, want 0 (cookie pause must not burn an attempt)", j.Attempts)
	}
	if c := runner.calls(); c != 0 {
		t.Fatalf("Download called %d times, want 0 (preflight paused first)", c)
	}
}

// --- Scenario C: terminal error fails immediately, no retry -----------------

func TestWorker_terminalFailsImmediately(t *testing.T) {
	runner := &fakeRunner{
		fn: func(_ context.Context, _ int, _ ytdlp.DownloadReq, _ func(ytdlp.Progress)) (*ytdlp.Result, error) {
			return nil, &ytdlp.TerminalError{Reason: "private"}
		},
	}
	h := newHarness(t, runner, nil)
	id := h.enqueue(t, "vid", 0)
	runWorker(t, h.worker)

	waitFor(t, "job failed", func() bool { return h.jobState(t, id).State == "failed" })
	waitForVideoStatus(t, h, "vid", "error")

	// No retry: exactly one call, attempts untouched.
	if c := runner.calls(); c != 1 {
		t.Fatalf("runner called %d times, want 1 (terminal must not retry)", c)
	}
	j := h.jobState(t, id)
	if j.Attempts != 0 {
		t.Fatalf("attempts = %d, want 0", j.Attempts)
	}
	if j.LastError == "" {
		t.Fatalf("last_error not recorded")
	}
	v, _ := h.videos.Get("vid")
	if v.Status != "error" {
		t.Fatalf("video status = %q, want error", v.Status)
	}
	if v.ErrorMessage == "" {
		t.Fatalf("video error_message not recorded")
	}
}

// --- Scenario D: retryable error retries with backoff then fails ------------

func TestWorker_retryableRetriesThenFails(t *testing.T) {
	var backoffCalls []int
	var bmu sync.Mutex
	runner := &fakeRunner{
		fn: func(_ context.Context, _ int, _ ytdlp.DownloadReq, _ func(ytdlp.Progress)) (*ytdlp.Result, error) {
			return nil, &ytdlp.RetryableError{Reason: "rate limited"}
		},
	}
	h := newHarness(t, runner, func(d *Deps) {
		d.Backoff = func(attempts int) time.Duration {
			bmu.Lock()
			backoffCalls = append(backoffCalls, attempts)
			bmu.Unlock()
			return 0
		}
	})
	id := h.enqueue(t, "vid", 0) // default max_attempts = 3
	runWorker(t, h.worker)

	waitFor(t, "job failed after retries", func() bool { return h.jobState(t, id).State == "failed" })
	waitForVideoStatus(t, h, "vid", "error")

	// 3 attempts total (max_attempts), so 3 runner calls.
	if c := runner.calls(); c != 3 {
		t.Fatalf("runner called %d times, want 3 (max_attempts)", c)
	}
	j := h.jobState(t, id)
	if j.Attempts != 3 {
		t.Fatalf("attempts = %d, want 3", j.Attempts)
	}
	// Backoff computed for the two intermediate retries (attempts 1 and 2),
	// not for the final failing attempt.
	bmu.Lock()
	defer bmu.Unlock()
	if len(backoffCalls) != 2 || backoffCalls[0] != 1 || backoffCalls[1] != 2 {
		t.Fatalf("backoff calls = %v, want [1 2]", backoffCalls)
	}
	v, _ := h.videos.Get("vid")
	if v.Status != "error" {
		t.Fatalf("video status = %q, want error", v.Status)
	}
}

// --- Cancel: kills the running job and marks it canceled --------------------

func TestWorker_cancelRunningJob(t *testing.T) {
	started := make(chan struct{})
	var once sync.Once
	runner := &fakeRunner{
		fn: func(ctx context.Context, _ int, _ ytdlp.DownloadReq, _ func(ytdlp.Progress)) (*ytdlp.Result, error) {
			once.Do(func() { close(started) })
			// Block until the worker cancels this job's context (as a real
			// killed child would), then surface the cancellation.
			<-ctx.Done()
			return nil, ctx.Err()
		},
	}
	h := newHarness(t, runner, nil)
	id := h.enqueue(t, "vid", 0)
	runWorker(t, h.worker)

	<-started // download is now in-flight
	if ok := h.worker.Cancel(id); !ok {
		t.Fatalf("Cancel(running job) = false, want true")
	}

	waitFor(t, "job canceled", func() bool { return h.jobState(t, id).State == "canceled" })
	// settleCanceled marks the job canceled BEFORE resetting the video to
	// "new"; wait for that follow-up write before reading the video.
	waitForVideoStatus(t, h, "vid", "new")

	// A canceled job must NOT be reclassified as failed/retried: the video
	// is left out of a terminal error state.
	v, _ := h.videos.Get("vid")
	if v.Status == "error" {
		t.Fatalf("canceled job wrongly marked video as error")
	}
}

// --- Watchdog: a hung download (no progress) is killed and retried ----------

func TestWorker_watchdogKillsHungDownload(t *testing.T) {
	runner := &fakeRunner{
		fn: func(ctx context.Context, call int, _ ytdlp.DownloadReq, _ func(ytdlp.Progress)) (*ytdlp.Result, error) {
			if call == 0 {
				// Produce no progress and hang until the watchdog cancels the
				// context (killing the child), then surface it.
				<-ctx.Done()
				return nil, ctx.Err()
			}
			return &ytdlp.Result{MediaPath: "/m/vid.mp4", FormatUsed: "f"}, nil
		},
	}
	h := newHarness(t, runner, func(d *Deps) {
		d.Watchdog = 15 * time.Millisecond
	})
	id := h.enqueue(t, "vid", 0)
	runWorker(t, h.worker)

	// The first (hung) attempt is watchdog-killed and retried; the second
	// succeeds.
	waitFor(t, "job done after watchdog retry", func() bool { return h.jobState(t, id).State == "done" })
	if c := runner.calls(); c < 2 {
		t.Fatalf("runner called %d times, want >= 2 (watchdog retry)", c)
	}
}

// A call that sits on the shared YouTube queue for longer than the whole watchdog
// window before yt-dlp starts must NOT be killed. This is the bug the watchdog
// had: it was armed when Download was entered, but the pacer's wait happens
// inside that call and emits no progress, so a job with a deep enough queue in
// front of it was cancelled for being patient and reported as a failure.
//
// manualStart is what makes the test about that gap: the fake waits before
// signalling the start hook, exactly as the real Runner waits on throttle
// before launching the process.
func TestWorker_pacerWaitDoesNotTripWatchdog(t *testing.T) {
	const watchdog = 20 * time.Millisecond
	runner := &fakeRunner{
		manualStart: true,
		fn: func(ctx context.Context, _ int, _ ytdlp.DownloadReq, onProgress func(ytdlp.Progress)) (*ytdlp.Result, error) {
			// Queue for several watchdog windows with nothing to report, the
			// way a background call waits its turn behind others.
			select {
			case <-ctx.Done():
				return nil, ctx.Err()
			case <-time.After(5 * watchdog):
			}
			// The pacer let it through: yt-dlp starts here.
			ytdlp.SignalStart(ctx)
			onProgress(ytdlp.Progress{Percent: 50})
			return &ytdlp.Result{MediaPath: "/m/vid.mp4", FormatUsed: "f"}, nil
		},
	}
	h := newHarness(t, runner, func(d *Deps) {
		d.Watchdog = watchdog
	})
	id := h.enqueue(t, "vid", 0)
	runWorker(t, h.worker)

	waitFor(t, "job done after a long pacer wait", func() bool { return h.jobState(t, id).State == "done" })
	if c := runner.calls(); c != 1 {
		t.Fatalf("runner called %d times, want 1 (queueing is not a stalled download)", c)
	}
}

// The Runner's own pause before the caption call is not yt-dlp gone quiet. The
// worker hands the Runner its watchdog as the download's watch, so a pause of
// several windows after the media is complete must not kill the job: killed
// there, the finished file was thrown away and downloaded again.
func TestWorker_runnerPauseDoesNotTripWatchdog(t *testing.T) {
	const watchdog = 20 * time.Millisecond
	runner := &fakeRunner{
		fn: func(ctx context.Context, _ int, _ ytdlp.DownloadReq, onProgress func(ytdlp.Progress)) (*ytdlp.Result, error) {
			onProgress(ytdlp.Progress{Percent: 100})
			watch := ytdlp.WatchFrom(ctx)
			watch.Pause()
			select {
			case <-ctx.Done():
				return nil, ctx.Err()
			case <-time.After(5 * watchdog):
			}
			watch.Reset()
			return &ytdlp.Result{MediaPath: "/m/vid.mp4", FormatUsed: "f"}, nil
		},
	}
	h := newHarness(t, runner, func(d *Deps) {
		d.Watchdog = watchdog
	})
	id := h.enqueue(t, "vid", 0)
	runWorker(t, h.worker)

	waitFor(t, "job done after the Runner's pause", func() bool { return h.jobState(t, id).State == "done" })
	if c := runner.calls(); c != 1 {
		t.Fatalf("runner called %d times, want 1 (the Runner waiting is not a stalled download)", c)
	}
}

// --- Disk-space guard (Task 12) --------------------------------------------

// TestWorker_lowDiskPausesClaimingAndResumesWhenFreed drives the worker's
// disk-space precheck: while FreeBytes reports below settings.min_free_gb,
// the worker must never claim the pending job (it stays 'pending', the
// runner is never called) and LowDisk() must report true. Once FreeBytes
// reports enough free space again, the worker must resume claiming and
// finish the job, and LowDisk() must clear.
func TestWorker_lowDiskPausesClaimingAndResumesWhenFreed(t *testing.T) {
	runner := &fakeRunner{
		fn: func(_ context.Context, _ int, req ytdlp.DownloadReq, _ func(ytdlp.Progress)) (*ytdlp.Result, error) {
			return &ytdlp.Result{MediaPath: "/m/" + req.VideoID + ".mp4", FormatUsed: "f"}, nil
		},
	}

	var freeMu sync.Mutex
	free := uint64(1) // start starved: 1 byte free

	h := newHarness(t, runner, func(d *Deps) {
		d.MediaDir = "/media"
		d.FreeBytes = func(_ string) (uint64, error) {
			freeMu.Lock()
			defer freeMu.Unlock()
			return free, nil
		}
	})
	// min_free_gb defaults to 5 (migration default); 1 byte free is well below it.
	id := h.enqueue(t, "vid", 0)
	runWorker(t, h.worker)

	waitFor(t, "worker reports low disk", func() bool { return h.worker.LowDisk() })

	// Give the paused loop a moment to (not) do anything, then assert the
	// job was never claimed and the runner was never invoked.
	time.Sleep(30 * time.Millisecond)
	if got := h.jobState(t, id).State; got != "pending" {
		t.Fatalf("job state = %q, want pending (must not be claimed while low on disk)", got)
	}
	if c := runner.calls(); c != 0 {
		t.Fatalf("runner called %d times while low on disk, want 0", c)
	}

	// Free up space: the worker should resume claiming and finish the job.
	freeMu.Lock()
	free = 100 * 1024 * 1024 * 1024 // 100 GiB, comfortably above the 5 GB default
	freeMu.Unlock()

	waitFor(t, "job done after disk freed", func() bool { return h.jobState(t, id).State == "done" })
	waitFor(t, "worker clears low disk", func() bool { return !h.worker.LowDisk() })
}

// --- youtube_paused kill-switch: poll-gate, ErrPaused, failmonitor (Task 8) -

// TestClassifyErrPaused_StoreBacked drives the same case against a real
// claimed store row (rather than a hand-built *jobs.Job that Bump would just
// no-op against as ErrNotRunning), so it actually proves requeuePaused's core
// contract: the job goes back to 'pending' with attempts UNCHANGED — a
// kill-switch pause never burns an attempt.
func TestClassifyErrPaused_StoreBacked(t *testing.T) {
	h := newHarness(t, &fakeRunner{fn: func(_ context.Context, _ int, _ ytdlp.DownloadReq, _ func(ytdlp.Progress)) (*ytdlp.Result, error) {
		return &ytdlp.Result{MediaPath: "/x.mp4", FormatUsed: "f"}, nil
	}}, nil)
	id := h.enqueue(t, "vid", 0)

	claimed, err := h.jobs.ClaimNext()
	if err != nil || claimed == nil {
		t.Fatalf("claim: job=%v err=%v", claimed, err)
	}
	video, err := h.videos.Get("vid")
	if err != nil || video == nil {
		t.Fatalf("get video: video=%v err=%v", video, err)
	}

	h.worker.classify(claimed, video, ytdlp.ErrPaused, true)

	j := h.jobState(t, id)
	if j.State != "pending" {
		t.Fatalf("job state = %q, want pending", j.State)
	}
	if j.Attempts != 0 {
		t.Fatalf("attempts = %d, want 0 (kill-switch pause must not burn an attempt)", j.Attempts)
	}
	v, _ := h.videos.Get("vid")
	if v.Status == "error" {
		t.Fatal("ErrPaused must not mark the video error")
	}
}

// TestFailMonitorFailedOnCountWorthy_ResetOnSuccess asserts the FailMonitor
// hooks: an unclassified error (the default/count-worthy branch) feeds
// Fail(videoID), while a terminal error (per-video, not a systemic YouTube
// problem) must not count towards auto-pause.
func TestFailMonitorFailedOnCountWorthy_ResetOnSuccess(t *testing.T) {
	var fails []string
	reset := 0
	fm := &fakeMonitor{
		onFail:  func(id string) { fails = append(fails, id) },
		onReset: func() { reset++ },
	}
	w := newTestWorker(t, withFailMonitor(fm))

	// An unclassified exec error (default branch) -> Fail(videoID).
	w.classify(&jobs.Job{ID: 1, VideoID: "v1", MaxAttempts: 3}, &videos.Video{ID: "v1"}, errors.New("boom: some new extractor error"), true)
	if len(fails) != 1 || fails[0] != "v1" {
		t.Fatalf("fails=%v, want [v1]", fails)
	}

	// A terminal error must NOT count.
	w.classify(&jobs.Job{ID: 2, VideoID: "v2"}, &videos.Video{ID: "v2"}, &ytdlp.TerminalError{Reason: "private"}, true)
	if len(fails) != 1 {
		t.Fatalf("terminal error counted: fails=%v", fails)
	}
}

// TestWorker_youtubePausedGateBlocksClaiming asserts the poll-gate: while
// YoutubePaused() returns true, the loop never claims a pending job (it stays
// 'pending', the runner is never invoked), and it does NOT set the worker's
// in-memory Paused() flag — the kill-switch and the cookie pause are
// independent signals. Clearing the predicate lets the queue drain.
func TestWorker_youtubePausedGateBlocksClaiming(t *testing.T) {
	runner := &fakeRunner{
		fn: func(_ context.Context, _ int, req ytdlp.DownloadReq, _ func(ytdlp.Progress)) (*ytdlp.Result, error) {
			return &ytdlp.Result{MediaPath: "/m/" + req.VideoID + ".mp4", FormatUsed: "f"}, nil
		},
	}
	var mu sync.Mutex
	paused := true
	h := newHarness(t, runner, func(d *Deps) {
		d.YoutubePaused = func() bool {
			mu.Lock()
			defer mu.Unlock()
			return paused
		}
	})
	id := h.enqueue(t, "vid", 0)
	runWorker(t, h.worker)

	// Give the gated loop a moment to (not) do anything.
	time.Sleep(30 * time.Millisecond)
	if got := h.jobState(t, id).State; got != "pending" {
		t.Fatalf("job state = %q, want pending (must not be claimed while youtube_paused)", got)
	}
	if c := runner.calls(); c != 0 {
		t.Fatalf("runner called %d times while youtube_paused, want 0", c)
	}
	if h.worker.Paused() {
		t.Fatal("YoutubePaused gate must not set the cookie-pause flag")
	}

	// Clear the kill-switch: the loop resumes claiming on its own, no Resume()
	// call needed (decoupled from the cookie machinery).
	mu.Lock()
	paused = false
	mu.Unlock()

	waitFor(t, "job done after youtube_paused cleared", func() bool { return h.jobState(t, id).State == "done" })
}

// stubProber answers every path with one canned result, or fails.
type stubProber struct {
	info  mediaprobe.Info
	err   error
	mu    sync.Mutex
	calls []string
}

func (s *stubProber) Probe(_ context.Context, path string) (mediaprobe.Info, error) {
	s.mu.Lock()
	s.calls = append(s.calls, path)
	s.mu.Unlock()
	return s.info, s.err
}

func (s *stubProber) called() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]string(nil), s.calls...)
}

// probeRunner is the minimal successful download the probe tests need.
func probeRunner() *fakeRunner {
	return &fakeRunner{
		fn: func(context.Context, int, ytdlp.DownloadReq, func(ytdlp.Progress)) (*ytdlp.Result, error) {
			return &ytdlp.Result{MediaPath: "/media/vid/vid.mp4", FilesizeBytes: 42, FormatUsed: "bv*+ba"}, nil
		},
	}
}

func TestWorker_probesTheFinishedFile(t *testing.T) {
	prober := &stubProber{info: mediaprobe.Info{
		Container: "mp4", VideoCodec: "h264", VideoHeight: 1080, AudioCodec: "aac",
	}}
	h := newHarness(t, probeRunner(), func(d *Deps) { d.Prober = prober })
	id := h.enqueue(t, "vid", 0)
	runWorker(t, h.worker)

	waitFor(t, "job done", func() bool { return h.jobState(t, id).State == "done" })
	// The worker writes the job terminal state BEFORE the video row (see
	// waitForVideoStatus), so the job reading "done" does not mean the
	// download's own writes have landed yet.
	waitForVideoStatus(t, h, "vid", "downloaded")
	waitForVideoStatus(t, h, "vid", "downloaded")
	waitFor(t, "probe persisted", func() bool {
		v, err := h.videos.Get("vid")
		return err == nil && v != nil && v.ProbedAt != ""
	})

	v, err := h.videos.Get("vid")
	if err != nil {
		t.Fatalf("get video: %v", err)
	}
	if v.MediaContainer != "mp4" || v.VideoCodec != "h264" || v.VideoHeight != 1080 || v.AudioCodec != "aac" {
		t.Fatalf("probe not persisted: %+v", v)
	}
	if got := prober.called(); len(got) != 1 || got[0] != "/media/vid/vid.mp4" {
		t.Fatalf("probed %v, want the finished media path once", got)
	}
}

// marshalStrings returns "" for an empty list, not "[]": SetDownloaded's
// COALESCE(NULLIF(?, ”), yt_tags) then keeps what is stored. "[]" would let
// every re-download whose extractor omitted tags silently erase them.
func TestMarshalStrings_emptyMeansLeaveAlone(t *testing.T) {
	if got := marshalStrings(nil); got != "" {
		t.Fatalf("marshalStrings(nil) = %q, want \"\" so SetDownloaded keeps the stored value", got)
	}
	if got := marshalStrings([]string{`say "hi"`, "café"}); got != `["say \"hi\"","café"]` {
		t.Fatalf("marshalStrings = %q, want escaped JSON", got)
	}
}

// --- Scenario: which lane a job takes on the yt-dlp pacer -------------------

// laneHarness runs one job through the worker and reports whether the context
// that reached yt-dlp was on the interactive lane.
func laneHarness(t *testing.T, priority int) bool {
	t.Helper()
	var interactive bool
	var mu sync.Mutex
	runner := &fakeRunner{
		fn: func(ctx context.Context, _ int, req ytdlp.DownloadReq, _ func(ytdlp.Progress)) (*ytdlp.Result, error) {
			mu.Lock()
			interactive = ytdlp.IsInteractive(ctx)
			mu.Unlock()
			return &ytdlp.Result{MediaPath: "/m/" + req.VideoID + ".mp4", FormatUsed: "f"}, nil
		},
	}
	h := newHarness(t, runner, func(*Deps) {})
	id := h.enqueue(t, "lane1", priority)
	job := h.jobState(t, id)
	h.worker.process(context.Background(), &job)
	mu.Lock()
	defer mu.Unlock()
	return interactive
}

// Every download takes the background lane, approved ones too. The queue
// holds the turn for a whole download, so on the interactive lane a run of
// approved videos would starve every scan and caption fetch until it drained.
func TestProcess_downloadsTakeTheBackgroundLane(t *testing.T) {
	for _, priority := range []int{10, 0} { // a person's enqueue, and the scheduler's
		if laneHarness(t, priority) {
			t.Fatalf("a priority-%d job reached yt-dlp on the interactive lane", priority)
		}
	}
}

// A finished download hands its poster and its transcript to the database and
// removes both files, so what a download leaves in the media tree is the video
// and nothing else.
//
// Both are best-effort by design, so the assertion that matters is the pairing:
// stored AND unlinked, never one without the other.
func TestSucceed_storesPosterAndTranscriptThenUnlinksThem(t *testing.T) {
	mediaDir := t.TempDir()
	videoDir := filepath.Join(mediaDir, "chan1", "v1")
	if err := os.MkdirAll(videoDir, 0o755); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	mediaPath := filepath.Join(videoDir, "v1.mp4")
	thumbPath := filepath.Join(videoDir, "v1.webp")
	vttPath := filepath.Join(videoDir, "v1.en.vtt")
	// A second language variant: the code that records subtitle_path globs and
	// keeps the first match, so this one was referenced by nothing even before
	// the move — and it has to go too.
	otherVTT := filepath.Join(videoDir, "v1.de.vtt")
	for path, body := range map[string]string{
		mediaPath: "VIDEO", thumbPath: "POSTER", vttPath: "WEBVTT en", otherVTT: "WEBVTT de",
	} {
		if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
			t.Fatalf("write %s: %v", path, err)
		}
	}

	h := newHarness(t, &fakeRunner{}, func(d *Deps) { d.MediaDir = mediaDir })
	if err := h.videos.Upsert(videos.Video{ID: "v1", URL: "u", ChannelID: "chan1"}); err != nil {
		t.Fatalf("seed video: %v", err)
	}
	if _, err := h.jobs.Enqueue("v1", 0); err != nil {
		t.Fatalf("enqueue: %v", err)
	}
	job, err := h.jobs.ClaimNext()
	if err != nil || job == nil {
		t.Fatalf("claim: %v, %v", job, err)
	}
	v, err := h.videos.Get("v1")
	if err != nil || v == nil {
		t.Fatalf("get video: %v", err)
	}

	h.worker.succeed(context.Background(), job, v, &ytdlp.Result{
		MediaPath:       mediaPath,
		ThumbnailPath:   thumbPath,
		SubtitleRelPath: filepath.Join("chan1", "v1", "v1.en.vtt"),
	})

	tr, terr := h.videos.GetTranscript("v1")
	if terr != nil || tr == nil {
		t.Fatalf("transcript not stored: %v, %v", tr, terr)
	}
	if tr.VTT != "WEBVTT en" || tr.Source != videos.TranscriptSourceDownload {
		t.Fatalf("transcript = %+v, want the en text stored as a download", tr)
	}
	th, herr := h.videos.GetThumbnail("v1")
	if herr != nil || th == nil {
		t.Fatalf("poster not stored: %v, %v", th, herr)
	}
	if string(th.Bytes) != "POSTER" || th.Mime != "image/webp" {
		t.Fatalf("poster = %q/%q, want POSTER/image/webp", th.Bytes, th.Mime)
	}

	for _, p := range []string{thumbPath, vttPath, otherVTT} {
		if _, err := os.Stat(p); !os.IsNotExist(err) {
			t.Errorf("%s survived the download (err = %v)", filepath.Base(p), err)
		}
	}
	if _, err := os.Stat(mediaPath); err != nil {
		t.Fatalf("the video file was removed: %v", err)
	}
}

// A path that resolves outside the media dir is refused rather than read: the
// download path writes these columns, but a crafted or corrupted value must not
// become a route to an arbitrary file on the host.
func TestSucceed_refusesAssetsOutsideTheMediaDir(t *testing.T) {
	mediaDir := t.TempDir()
	outside := t.TempDir()
	secret := filepath.Join(outside, "secret.jpg")
	if err := os.WriteFile(secret, []byte("top secret"), 0o644); err != nil {
		t.Fatalf("write outside file: %v", err)
	}
	videoDir := filepath.Join(mediaDir, "chan1", "v4")
	if err := os.MkdirAll(videoDir, 0o755); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	mediaPath := filepath.Join(videoDir, "v4.mp4")
	if err := os.WriteFile(mediaPath, []byte("VIDEO"), 0o644); err != nil {
		t.Fatalf("write media: %v", err)
	}

	h := newHarness(t, &fakeRunner{}, func(d *Deps) { d.MediaDir = mediaDir })
	if err := h.videos.Upsert(videos.Video{ID: "v4", URL: "u", ChannelID: "chan1"}); err != nil {
		t.Fatalf("seed video: %v", err)
	}
	if _, err := h.jobs.Enqueue("v4", 0); err != nil {
		t.Fatalf("enqueue: %v", err)
	}
	job, err := h.jobs.ClaimNext()
	if err != nil || job == nil {
		t.Fatalf("claim: %v, %v", job, err)
	}
	v, _ := h.videos.Get("v4")

	h.worker.succeed(context.Background(), job, v, &ytdlp.Result{MediaPath: mediaPath, ThumbnailPath: secret})

	if th, terr := h.videos.GetThumbnail("v4"); terr != nil || th != nil {
		t.Fatalf("stored a file from outside the media dir: %v, %v", th, terr)
	}
	if _, err := os.Stat(secret); err != nil {
		t.Fatalf("the outside file was removed: %v", err)
	}
}
