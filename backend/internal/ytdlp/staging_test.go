package ytdlp

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func stage(t *testing.T, mediaDir, videoID string) string {
	t.Helper()
	dir := filepath.Join(mediaDir, ".staging", videoID)
	if err := os.MkdirAll(dir, 0o750); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, videoID+".mp4.part"), []byte("half"), 0o600); err != nil {
		t.Fatal(err)
	}
	return dir
}

// A partial download is kept for the retry that continues it. Once no job
// will come back for it, it is only disk nobody frees.
func TestSweepStaging_removesWhatNoJobWillContinue(t *testing.T) {
	mediaDir := t.TempDir()
	gone := stage(t, mediaDir, "gone")
	kept := stage(t, mediaDir, "kept")
	unsure := stage(t, mediaDir, "unsure")

	n, err := SweepStaging(mediaDir, func(id string) (bool, error) {
		if id == "unsure" {
			return false, errors.New("cannot tell")
		}
		return id == "kept", nil
	})

	if n != 1 {
		t.Errorf("removed %d, want 1", n)
	}
	if err == nil {
		t.Error("the id that could not be checked was not reported")
	}
	if _, e := os.Stat(gone); !os.IsNotExist(e) {
		t.Errorf("the abandoned partial is still there (stat: %v)", e)
	}
	for _, dir := range []string{kept, unsure} {
		if _, e := os.Stat(dir); e != nil {
			t.Errorf("%s was removed: %v", filepath.Base(dir), e)
		}
	}
}

// No download ever ran: there is no .staging, and that is not an error.
func TestSweepStaging_withoutAStagingDir(t *testing.T) {
	n, err := SweepStaging(t.TempDir(), func(string) (bool, error) { return false, nil })
	if n != 0 || err != nil {
		t.Errorf("SweepStaging = %d, %v, want 0, nil", n, err)
	}
}
