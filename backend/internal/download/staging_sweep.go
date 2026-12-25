package download

import (
	"github.com/trick77/peeq/internal/ytdlp"
	"github.com/trick77/ship/kit/logging"
)

// sweepStaging clears the partial downloads no pending job will resume. Once,
// at boot, after the orphan reset: by then every job that can still run is
// 'pending', and nothing is downloading yet, so no directory in use can be
// mistaken for an abandoned one.
func (w *Worker) sweepStaging() {
	if w.deps.MediaDir == "" {
		return
	}
	removed, err := ytdlp.SweepStaging(w.deps.MediaDir, func(videoID string) (bool, error) {
		active, err := w.deps.Jobs.ActiveIDsForVideos([]string{videoID})
		return len(active) > 0, err
	})
	if err != nil {
		w.deps.Logger.Error("staging sweep failed", logging.Err(err))
	}
	if removed > 0 {
		w.deps.Logger.Info("abandoned partial downloads removed", "count", removed)
	}
}
