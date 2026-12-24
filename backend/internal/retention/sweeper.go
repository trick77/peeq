// Package retention implements the auto-delete sweep (Task 12): watched,
// non-favorite videos past settings.RetentionDays are tombstoned
// automatically, exactly like the manual DELETE endpoint (media file
// unlinked; row, thumbnail and subtitle kept), except a video currently
// being streamed is protected regardless of age.
package retention

import (
	"context"
	"fmt"
	"log/slog"
	"time"

	"github.com/trick77/peeq/internal/activity"
	"github.com/trick77/peeq/internal/media"
	"github.com/trick77/peeq/internal/settings"
	"github.com/trick77/peeq/internal/store"
	"github.com/trick77/peeq/internal/videos"
	"github.com/trick77/ship/kit/logging"
)

// NowPlayingGuard reports whether a video is currently being streamed, so
// the sweeper can skip it even if it otherwise qualifies for deletion.
// StreamAccessTracker is the production implementation, fed by the video
// stream handler; tests can inject a trivial fake instead.
type NowPlayingGuard interface {
	IsActive(id string) bool
}

// VideoStore is the subset of *videos.Store the sweeper needs.
type VideoStore interface {
	SweepCandidates(cutoffUTC string) ([]videos.Video, error)
	Remove(v videos.Video) (purged bool, err error)
}

// SettingsStore is the subset of *settings.Store the sweeper needs.
type SettingsStore interface {
	Get(ctx context.Context) (settings.Settings, error)
}

// alwaysInactiveGuard is used when Deps.Guard is left nil: nothing is ever
// considered "now playing", so the sweeper falls back to age/favorite/
// watched rules alone.
type alwaysInactiveGuard struct{}

func (alwaysInactiveGuard) IsActive(string) bool { return false }

// Deps are the sweeper's collaborators and tunables.
type Deps struct {
	Videos   VideoStore
	Settings SettingsStore
	// MediaDir is the root directory downloaded media lives under; media
	// files are resolved safely against it before being unlinked (see
	// package media).
	MediaDir string
	// Guard protects a currently-playing video from deletion regardless of
	// age. Optional: nil disables the protection (every otherwise-eligible
	// video is swept).
	Guard NowPlayingGuard
	// Now returns the current time; defaults to time.Now. Overridable so
	// tests can pin the sweeper's notion of "now" instead of depending on
	// wall-clock timing.
	Now func() time.Time
	// Interval is how often Run ticks; defaults to 1 hour.
	Interval time.Duration
	// Activity, when set, records a sweep for the Activity feed — but only when
	// it actually reclaimed something (the silence rule: an hourly no-op sweep
	// writes nothing).
	Activity activity.Recorder
	// Logger is used for sweep errors and per-video deletion logging.
	Logger *slog.Logger
}

// Sweeper periodically tombstones aged, watched, non-favorite,
// not-currently-playing videos. Construct with New and drive with Run (or
// call SweepOnce directly, e.g. from a test or an admin trigger).
type Sweeper struct {
	deps Deps
}

// New builds a Sweeper, filling in defaults for the optional Deps fields.
func New(deps Deps) *Sweeper {
	if deps.Guard == nil {
		deps.Guard = alwaysInactiveGuard{}
	}
	if deps.Now == nil {
		deps.Now = time.Now
	}
	if deps.Interval <= 0 {
		deps.Interval = time.Hour
	}
	if deps.Logger == nil {
		deps.Logger = slog.Default()
	}
	deps.Logger = deps.Logger.With("area", "retention")
	return &Sweeper{deps: deps}
}

// Run ticks every Deps.Interval, calling SweepOnce, until ctx is cancelled.
// It sweeps once immediately on start (rather than waiting a full interval
// before the first pass) so a long-idle server catches up promptly on boot.
func (s *Sweeper) Run(ctx context.Context) {
	s.sweepAndLog()

	ticker := time.NewTicker(s.deps.Interval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			s.sweepAndLog()
		}
	}
}

func (s *Sweeper) sweepAndLog() {
	if err := s.SweepOnce(); err != nil {
		s.deps.Logger.Error("sweep failed", logging.Err(err))
	}
}

// SweepOnce runs one sweep pass: it loads the current retention_days,
// queries every watched/non-favorite/non-tombstoned video whose watched_at
// is older than the cutoff, skips any the NowPlayingGuard reports active,
// and removes the rest through videos.Store.Remove — a tombstone (row kept for
// watched history and search) or, on a channel whose keep_reads is off, a purge
// — then removes the media from disk via the same
// media.RemoveTombstonedVideoFiles path the manual DELETE endpoint uses.
func (s *Sweeper) SweepOnce() error {
	ctx := context.Background()
	cfg, err := s.deps.Settings.Get(ctx)
	if err != nil {
		return err
	}

	// Defense in depth against a bad retention value slipping past the API
	// validation: a negative retention_days would move the cutoff into the
	// FUTURE, so EVERY watched non-favorite video would match and be
	// tombstoned in one pass (unrecoverable). Skip the sweep entirely rather
	// than delete the whole library.
	if cfg.RetentionDays < 0 {
		s.deps.Logger.Warn("sweep skipped, retention_days is negative", "retention_days", cfg.RetentionDays)
		return nil
	}

	cutoff := s.deps.Now().Add(-time.Duration(cfg.RetentionDays) * 24 * time.Hour)
	cutoffUTC := store.FormatTime(cutoff)

	candidates, err := s.deps.Videos.SweepCandidates(cutoffUTC)
	if err != nil {
		return err
	}

	tombstoned := 0
	for _, v := range candidates {
		if s.deps.Guard.IsActive(v.ID) {
			s.deps.Logger.Info("skipping currently-playing video", "video_id", v.ID)
			continue
		}
		// Row first, file second, for the same reason as the manual DELETE
		// endpoint: a failed tombstone or purge must leave the file where the
		// row says it is, and a file that will not go is an orphan to log, not
		// a reason to keep the row 'downloaded'. Remove tombstones or purges by
		// the channel's keep_reads.
		purged, err := s.deps.Videos.Remove(v)
		if err != nil {
			s.deps.Logger.Error("remove failed", "video_id", v.ID, "purged", purged, logging.Err(err))
			continue
		}
		// The path goes in the log because the row no longer holds it: this
		// line is the only place the orphan can be found from.
		if err := media.RemoveTombstonedVideoFiles(s.deps.MediaDir, v.MediaPath); err != nil {
			s.deps.Logger.Warn("media removal failed", "video_id", v.ID, "media_path", v.MediaPath, logging.Err(err))
			continue
		}
		s.deps.Logger.Info("removed video", "video_id", v.ID, "purged", purged, "watched_at", v.WatchedAt)
		tombstoned++
	}
	// Silence rule: only a sweep that actually reclaimed at least one video is
	// worth a row. The sweeper ticks hourly and is a no-op almost every time.
	// A video whose file would not go is not counted: nothing was reclaimed.
	if tombstoned > 0 {
		noun := "videos"
		if tombstoned == 1 {
			noun = "video"
		}
		activity.Record(s.deps.Activity, activity.Event{
			Kind: activity.KindRetention, Outcome: activity.OutcomeOK,
			Summary: fmt.Sprintf("reclaimed %d %s", tombstoned, noun),
			Detail:  fmt.Sprintf("older than %d days", cfg.RetentionDays),
		})
	}
	return nil
}
