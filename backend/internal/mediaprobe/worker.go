package mediaprobe

import (
	"context"
	"log/slog"
	"time"

	"github.com/trick77/peeq/internal/videos"
	"github.com/trick77/ship/kit/logging"
	"github.com/trick77/ship/kit/run"
)

const (
	// pollInterval is how often the worker looks for unprobed videos. The
	// loop reads local files with a local binary — no network, no account —
	// so it can be brisk. Once the library is probed each pass costs one
	// index lookup that returns nothing (migration 0029), not a walk of every
	// downloaded row, which is what makes a 30s poll affordable forever.
	pollInterval = 30 * time.Second
	// batchSize is how many files one pass handles. ffprobe on a local file
	// is milliseconds, but the batch is still bounded so an interrupted
	// backfill of a large library spreads its disk reads out instead of
	// hammering the volume in one burst at boot.
	batchSize = 25
	// probeTimeout bounds one file. Generous: the usual case is instant, but
	// a file on slow or waking storage should be given a chance rather than
	// permanently marked unprobeable.
	probeTimeout = 30 * time.Second
)

// VideoStore is the slice of videos.Store the worker needs.
type VideoStore interface {
	UnprobedDownloaded(limit int) ([]videos.ProbeCandidate, error)
	SetProbed(id string, res videos.ProbeResult) error
}

// FileProber reads one file's media facts. *Prober implements it.
type FileProber interface {
	Probe(ctx context.Context, path string) (Info, error)
}

// Deps are the worker's collaborators. Prober and Videos are required.
type Deps struct {
	Prober FileProber
	Videos VideoStore
	// PollInterval defaults to pollInterval; BatchSize to batchSize.
	PollInterval time.Duration
	BatchSize    int
	Logger       *slog.Logger
}

// Worker fills in the media facts for videos that have no probe attempt
// recorded, so every video shows a full stat strip.
//
// It began as a one-time backfill for the library that predated migration
// 0013, but it is NOT only that, and treating it as a backlog that drains is
// how the loop gets mistakenly retired. New downloads are probed inline by the
// download worker under a 5s timeout, and that inline probe deliberately
// writes nothing when it fails, leaving probed_at NULL specifically so this
// loop picks the video up (see download.Worker.probeDownloaded, which says so).
// It is the retry path for every failed inline probe, and has to keep looking
// long after the original backlog is gone.
//
// Migration 0029 gave the claim its index for exactly that reason: the steady
// state is a pass that finds nothing, twice a minute, forever.
type Worker struct {
	d Deps
}

// NewWorker builds a Worker, filling in defaults for the optional Deps.
func NewWorker(d Deps) *Worker {
	if d.PollInterval <= 0 {
		d.PollInterval = pollInterval
	}
	if d.BatchSize <= 0 {
		d.BatchSize = batchSize
	}
	if d.Logger == nil {
		d.Logger = slog.Default()
	}
	d.Logger = d.Logger.With("area", "mediaprobe")
	return &Worker{d: d}
}

// Run is the backfill loop; it blocks until ctx is cancelled.
func (w *Worker) Run(ctx context.Context) {
	for {
		if ctx.Err() != nil {
			return
		}
		if !w.pass(ctx) {
			return
		}
		if !run.Sleep(ctx, w.d.PollInterval) {
			return
		}
	}
}

// pass handles one batch. It reports false when ctx was cancelled mid-batch,
// so Run stops promptly rather than working through the rest of the list.
func (w *Worker) pass(ctx context.Context) bool {
	candidates, err := w.d.Videos.UnprobedDownloaded(w.d.BatchSize)
	if err != nil {
		w.d.Logger.Error("list unprobed failed", logging.Err(err))
		return true
	}
	for _, c := range candidates {
		if ctx.Err() != nil {
			return false
		}
		w.probe(ctx, c)
	}
	return true
}

// probe reads one file and records the attempt, under a panic guard: this
// parses the output of an external binary and must not take the process down.
//
// Both outcomes write, unless a shutdown cut the probe short. A failure stores
// a zero result, which still stamps
// probed_at — that is what stops a deleted or corrupt file being retried on
// every pass forever. It also means the loop always converges: each pass
// either advances or the store itself is broken.
func (w *Worker) probe(ctx context.Context, c videos.ProbeCandidate) {
	defer func() {
		if r := recover(); r != nil {
			w.d.Logger.Error("recovered from panic", "video_id", c.ID, "panic", r)
		}
	}()

	pctx, cancel := context.WithTimeout(ctx, probeTimeout)
	defer cancel()

	info, err := w.d.Prober.Probe(pctx, c.MediaPath)
	if err != nil {
		// A shutdown killed the probe: that says nothing about the file, so
		// it stays unprobed for the next boot. The probe's own timeout is a
		// failure like any other and is recorded.
		if ctx.Err() != nil {
			return
		}
		w.d.Logger.Warn("probe failed", "video_id", c.ID, "media_path", c.MediaPath, logging.Err(err))
		info = Info{}
	}
	if err := w.d.Videos.SetProbed(c.ID, StoreResult(info)); err != nil {
		w.d.Logger.Error("store failed", "video_id", c.ID, logging.Err(err))
	}
}

// StoreResult maps an Info onto the store's write shape. It is the single
// translation point between the two, so the download worker and the backfill
// loop cannot drift apart on what gets persisted.
func StoreResult(i Info) videos.ProbeResult {
	return videos.ProbeResult{
		Container:   i.Container,
		VideoCodec:  i.VideoCodec,
		VideoHeight: i.VideoHeight,
		AudioCodec:  i.AudioCodec,
	}
}
