package ytdlp

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
)

// stagingRoot is where Download keeps a video's partial files until the move
// into the library, one directory per video id.
func stagingRoot(mediaDir string) string { return filepath.Join(mediaDir, ".staging") }

// SweepStaging removes the staging directory of every video keep says no job
// will continue, and reports how many went.
//
// Download leaves a partial in place after a retryable failure so the next
// attempt resumes it. Nothing came back for it when that attempt never
// happened (the last retry failed the same way, the job was cancelled, the
// video deleted), and the partial stayed on the disk for good.
//
// An id keep cannot answer for is kept and reported: a partial deleted by
// mistake costs a download, one left by mistake costs nothing until the next
// sweep.
func SweepStaging(mediaDir string, keep func(videoID string) (bool, error)) (int, error) {
	entries, err := os.ReadDir(stagingRoot(mediaDir))
	if errors.Is(err, os.ErrNotExist) {
		return 0, nil
	}
	if err != nil {
		return 0, fmt.Errorf("ytdlp: read staging dir: %w", err)
	}
	var (
		removed int
		errs    []error
	)
	for _, e := range entries {
		if !e.IsDir() {
			continue
		}
		ok, err := keep(e.Name())
		if err != nil {
			errs = append(errs, fmt.Errorf("ytdlp: staging %s: %w", e.Name(), err))
			continue
		}
		if ok {
			continue
		}
		if err := os.RemoveAll(filepath.Join(stagingRoot(mediaDir), e.Name())); err != nil {
			errs = append(errs, fmt.Errorf("ytdlp: remove staging %s: %w", e.Name(), err))
			continue
		}
		removed++
	}
	return removed, errors.Join(errs...)
}
