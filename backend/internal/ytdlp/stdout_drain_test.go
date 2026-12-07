package ytdlp

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/trick77/ship/kit/waittest"
)

// A line longer than the scanner's buffer stops the scan. If nothing reads the
// pipe after that, the child blocks on its next write and the call hangs until
// its context ends — for a download, the ten-minute watchdog. The rest of the
// output must be drained so the process can finish and the read error surface.
func TestExecWithProgress_overlongLineDoesNotHangTheCall(t *testing.T) {
	script := filepath.Join(t.TempDir(), "fake-ytdlp-long.sh")
	content := "#!/bin/sh\n" +
		"head -c 2000000 /dev/zero | tr '\\0' 'a'\n" +
		"echo\n" +
		"head -c 2000000 /dev/zero | tr '\\0' 'b'\n" +
		"echo\n"
	if err := os.WriteFile(script, []byte(content), 0o755); err != nil {
		t.Fatal(err)
	}
	r := New(RunnerConfig{
		Bin:            script,
		CookieProvider: func() (string, string) { return "cookie-text", "valid" },
		Sleep:          func(context.Context, time.Duration) error { return nil },
	})

	// An undrained pipe blocks the process until the context kills it, and that
	// failure outranks the read error: the error alone tells the two apart.
	_, err := r.execWithProgress(waittest.Context(t), func(string) {}, "ignored")
	if err == nil || !strings.Contains(err.Error(), "read stdout") {
		t.Fatalf("err = %v, want the stdout read error", err)
	}
}
