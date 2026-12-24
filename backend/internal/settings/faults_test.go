package settings

import (
	"database/sql"
	"testing"

	"github.com/trick77/peeq/internal/faulttest"
)

// An unreadable IP family lets the call through on yt-dlp's own choice, with
// the line that explains a later "content isn't available".
func TestYtdlpIPFamily_readErrorIsAutomaticAndLogged(t *testing.T) {
	s := newTestStore(t)
	logs := faulttest.CaptureDefault(t)
	if err := s.db.(*sql.DB).Close(); err != nil {
		t.Fatal(err)
	}
	if got := s.YtdlpIPFamily(t.Context()); got != "" {
		t.Errorf("family = %q, want automatic", got)
	}
	logs.Want(t, "yt-dlp IP family unreadable; using automatic", "level", "WARN", "err", "closed")
}
