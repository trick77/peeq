package ytdlp

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// TestDownload_noCookie_doesNotCallBinary mirrors the Metadata cookie-gate
// invariant: Download must go through the exact same choke point, so an
// unconfigured cookie refuses before the binary (and the throttle) ever
// runs.
func TestDownload_noCookie_doesNotCallBinary(t *testing.T) {
	called := filepath.Join(t.TempDir(), "called")
	r := New(RunnerConfig{
		Bin:            fakeBinTouching(called),
		CookieProvider: func() (string, string) { return "", "" },
		Sleep:          func(context.Context, time.Duration) error { return nil },
		MediaDir:       t.TempDir(),
	})
	_, err := r.Download(context.Background(), DownloadReq{
		URL:     "https://youtu.be/dQw4w9WgXcQ",
		VideoID: "dQw4w9WgXcQ",
		Format:  "best-mp4",
	}, nil)
	if !errors.Is(err, ErrNoCookie) {
		t.Fatalf("want ErrNoCookie, got %v", err)
	}
	if _, e := os.Stat(called); e == nil {
		t.Fatal("binary must not run without cookie")
	}
}

// TestDownload_happyPath drives the fake stub end to end and locks the
// core contract: progress callbacks fire with parsed percents, the final
// file lands under MediaDir/<channelID>/<id>/ (not .staging), the staging
// dir is gone, the required args were passed, and SponsorBlock segments
// are parsed from this download's own info.json.
func TestDownload_happyPath(t *testing.T) {
	mediaDir := t.TempDir()
	t.Setenv("FAKE_YTDLP_ID", "dQw4w9WgXcQ")
	t.Setenv("FAKE_YTDLP_CHANNEL_ID", "UCuAXFkgsw1L7xaCfnd5JJOw")

	throttleNow := time.Date(2026, 7, 22, 12, 0, 0, 0, time.UTC)
	var throttleCalls int
	var throttleDuration time.Duration
	r := New(RunnerConfig{
		Bin:            fakeBinPath(t),
		CookieProvider: func() (string, string) { return "cookie-text", "valid" },
		// Frozen so the gap the download waits is exact rather than a hair
		// under the floor from real elapsed time between the two calls.
		Now: func() time.Time { return throttleNow },
		Sleep: func(_ context.Context, d time.Duration) error {
			throttleCalls++
			throttleDuration = d
			return nil
		},
		MediaDir: mediaDir,
	})
	// The gap is trailing, so a call on an idle Runner correctly waits nothing.
	// Prime it, so what this test measures is a download spaced behind a
	// previous YouTube call — the case the floor actually governs.
	if err := r.paceOnce(context.Background()); err != nil {
		t.Fatalf("priming throttle: %v", err)
	}
	throttleCalls = 0

	var progressed []Progress
	res, err := r.Download(context.Background(), DownloadReq{
		URL:       "https://youtu.be/dQw4w9WgXcQ",
		VideoID:   "dQw4w9WgXcQ",
		Format:    "best-mp4",
		LimitRate: "2M",
	}, func(p Progress) {
		progressed = append(progressed, p)
	})
	if err != nil {
		t.Fatalf("Download: %v", err)
	}

	// Download must go through the same throttle as Metadata (CRITICAL
	// requirement: "the throttle must run"), waiting out at least the hard
	// 20s floor before the binary is invoked. Twice: the caption step after
	// the media is its own YouTube call, spaced like any other.
	if throttleCalls != 2 {
		t.Fatalf("throttle Sleep called %d times, want 2 (media, then captions)", throttleCalls)
	}
	if throttleDuration < minThrottleFloor {
		t.Fatalf("throttle duration %v below hard floor %v", throttleDuration, minThrottleFloor)
	}

	// (a) onProgress called with parsed percents.
	if len(progressed) != 2 {
		t.Fatalf("onProgress called %d times, want 2: %+v", len(progressed), progressed)
	}
	if progressed[0].Percent != 10.0 {
		t.Fatalf("progressed[0].Percent = %v, want 10.0", progressed[0].Percent)
	}
	if progressed[0].Speed == "" {
		t.Fatalf("progressed[0].Speed empty, want parsed speed")
	}
	if progressed[0].ETA == "" {
		t.Fatalf("progressed[0].ETA empty, want parsed ETA")
	}
	if progressed[1].Percent != 100.0 {
		t.Fatalf("progressed[1].Percent = %v, want 100.0", progressed[1].Percent)
	}

	// (b) final file under MediaDir/<channel>/<id>/, not .staging.
	finalDir := filepath.Join(mediaDir, "UCuAXFkgsw1L7xaCfnd5JJOw", "dQw4w9WgXcQ")
	if res.MediaPath != filepath.Join(finalDir, "dQw4w9WgXcQ.mp4") {
		t.Fatalf("MediaPath = %q, want file under %q", res.MediaPath, finalDir)
	}
	if _, e := os.Stat(res.MediaPath); e != nil {
		t.Fatalf("final media file missing: %v", e)
	}
	if strings.Contains(res.MediaPath, ".staging") {
		t.Fatalf("MediaPath %q must not reference .staging", res.MediaPath)
	}
	if res.ThumbnailPath == "" {
		t.Fatal("ThumbnailPath should be set (--write-thumbnail)")
	}
	if _, e := os.Stat(res.ThumbnailPath); e != nil {
		t.Fatalf("thumbnail file missing: %v", e)
	}
	if res.FilesizeBytes <= 0 {
		t.Fatalf("FilesizeBytes = %d, want > 0", res.FilesizeBytes)
	}
	if res.FormatUsed != Presets["best-mp4"] {
		t.Fatalf("FormatUsed = %q, want %q", res.FormatUsed, Presets["best-mp4"])
	}

	// (c) .staging/<id> cleaned up.
	if _, e := os.Stat(filepath.Join(mediaDir, ".staging", "dQw4w9WgXcQ")); !os.IsNotExist(e) {
		t.Fatalf("staging dir should be gone after atomic rename, stat err = %v", e)
	}

	// (e) SponsorBlock segments parsed from this download's info.json.
	if len(res.SponsorblockSegments) != 1 {
		t.Fatalf("SponsorblockSegments = %+v, want 1 segment", res.SponsorblockSegments)
	}
	seg := res.SponsorblockSegments[0]
	// The stored category is the API's own slug ("sponsor"), matching what the
	// backfill client stores for the same video — not yt-dlp's display title.
	if seg.Category != "sponsor" {
		t.Fatalf("segment category = %q, want %q", seg.Category, "sponsor")
	}
	if seg.StartTime != 10 || seg.EndTime != 25 {
		t.Fatalf("segment = %+v, want start=10 end=25", seg)
	}

	// (f) the release date comes off the same info.json, normalized to the
	// YYYY-MM-DD shape the videos table stores. Channel-driven downloads have
	// no other source for it — nothing calls Metadata on their behalf.
	if res.PublishedAt != "2024-01-15" {
		t.Fatalf("PublishedAt = %q, want %q", res.PublishedAt, "2024-01-15")
	}
}

// TestDownload_argsIncludeRequiredFlags captures the raw argv the fake
// binary was invoked with and checks every flag the brief calls out is
// present, including --cookies (proof Download shares the same gate as
// Metadata) and --limit-rate (only present because LimitRate was set).
func TestDownload_argsIncludeRequiredFlags(t *testing.T) {
	mediaDir := t.TempDir()
	captureOut := filepath.Join(t.TempDir(), "capture.out")
	captureScript := filepath.Join(t.TempDir(), "capture.sh")
	fake := fakeBinPath(t)
	content := "#!/bin/sh\n" +
		"echo \"$@\" > '" + captureOut + "'\n" +
		"exec '" + fake + "' \"$@\"\n"
	if err := os.WriteFile(captureScript, []byte(content), 0o755); err != nil {
		t.Fatal(err)
	}

	t.Setenv("FAKE_YTDLP_ID", "abcDEFghi12")
	t.Setenv("FAKE_YTDLP_CHANNEL_ID", "UCzzz")

	r := New(RunnerConfig{
		Bin:            captureScript,
		CookieProvider: func() (string, string) { return "cookie-text", "valid" },
		Sleep:          func(context.Context, time.Duration) error { return nil },
		MediaDir:       mediaDir,
	})
	_, err := r.Download(context.Background(), DownloadReq{
		URL:       "https://youtu.be/abcDEFghi12",
		VideoID:   "abcDEFghi12",
		Format:    "apple-1080p",
		LimitRate: "5M",
		// The capture keeps the last call; this test is about the media one.
		SkipSubtitles: true,
	}, nil)
	if err != nil {
		t.Fatalf("Download: %v", err)
	}

	out, err := os.ReadFile(captureOut)
	if err != nil {
		t.Fatalf("read capture: %v", err)
	}
	argLine := string(out)

	stagingDir := filepath.Join(mediaDir, ".staging", "abcDEFghi12")
	for _, want := range []string{
		"--cookies",
		"--limit-rate 5M",
		"--merge-output-format mp4",
		"--sponsorblock-mark all",
		"--write-info-json",
		"--write-thumbnail",
		"--no-playlist",
		"--newline",
		"--socket-timeout 30",
		"--continue",
		"-f " + Presets["apple-1080p"],
		"-o " + filepath.Join(stagingDir, "%(id)s.%(ext)s"),
	} {
		if !strings.Contains(argLine, want) {
			t.Fatalf("args %q missing %q", argLine, want)
		}
	}

	// Regression guard: yt-dlp keeps its own headers, so --user-agent must
	// never be passed (a decided invariant, not an oversight).
	if strings.Contains(argLine, "--user-agent") {
		t.Fatalf("args %q must not contain --user-agent", argLine)
	}
}

// TestDownload_retryableFailure_leavesStagingForContinue: a transient
// (retryable) failure must NOT wipe the staging dir, so a later retry can
// pass --continue and resume from the partial file.
func TestDownload_retryableFailure_leavesStagingForContinue(t *testing.T) {
	mediaDir := t.TempDir()
	const id = "retryVideo1" // 11-char valid-shaped id used consistently below
	t.Setenv("FAKE_YTDLP_ID", id)
	t.Setenv("FAKE_YTDLP_STDERR", "ERROR: unable to download video data: HTTP Error 429: Too Many Requests")
	t.Setenv("FAKE_YTDLP_EXIT", "1")

	r := New(RunnerConfig{
		Bin:            fakeBinPath(t),
		CookieProvider: func() (string, string) { return "cookie-text", "valid" },
		Sleep:          func(context.Context, time.Duration) error { return nil },
		MediaDir:       mediaDir,
	})
	_, err := r.Download(context.Background(), DownloadReq{
		URL:     "https://youtu.be/" + id,
		VideoID: id,
		Format:  "best-mp4",
	}, nil)

	var re *RetryableError
	if !errors.As(err, &re) {
		t.Fatalf("want *RetryableError, got %v", err)
	}
	if _, e := os.Stat(filepath.Join(mediaDir, ".staging", id)); e != nil {
		t.Fatalf("staging dir should survive a retryable failure for --continue: %v", e)
	}
}

// TestDownload_terminalFailure_cleansUpStaging: a terminal (permanent)
// failure must wipe the staging dir — there is nothing to resume.
func TestDownload_terminalFailure_cleansUpStaging(t *testing.T) {
	mediaDir := t.TempDir()
	const id = "deletedVid1" // 11-char valid-shaped id used consistently below
	t.Setenv("FAKE_YTDLP_ID", id)
	t.Setenv("FAKE_YTDLP_STDERR", "ERROR: [youtube] "+id+": Video unavailable")
	t.Setenv("FAKE_YTDLP_EXIT", "1")

	r := New(RunnerConfig{
		Bin:            fakeBinPath(t),
		CookieProvider: func() (string, string) { return "cookie-text", "valid" },
		Sleep:          func(context.Context, time.Duration) error { return nil },
		MediaDir:       mediaDir,
	})
	_, err := r.Download(context.Background(), DownloadReq{
		URL:     "https://youtu.be/" + id,
		VideoID: id,
		Format:  "best-mp4",
	}, nil)

	var te *TerminalError
	if !errors.As(err, &te) {
		t.Fatalf("want *TerminalError, got %v", err)
	}
	if _, e := os.Stat(filepath.Join(mediaDir, ".staging", id)); !os.IsNotExist(e) {
		t.Fatalf("staging dir should be cleaned up on terminal failure, stat err = %v", e)
	}
}

// TestParseProgressLine locks the --newline progress parsing against the
// exact line shapes yt-dlp emits.
func TestParseProgressLine(t *testing.T) {
	p, ok := parseProgressLine("[download]  10.0% of   50.00MiB at    2.00MiB/s ETA 01:23")
	if !ok {
		t.Fatal("expected a match")
	}
	if p.Percent != 10.0 {
		t.Fatalf("Percent = %v, want 10.0", p.Percent)
	}
	if p.Speed != "2.00MiB/s" {
		t.Fatalf("Speed = %q, want %q", p.Speed, "2.00MiB/s")
	}
	if p.ETA != "01:23" {
		t.Fatalf("ETA = %q, want %q", p.ETA, "01:23")
	}

	p2, ok2 := parseProgressLine("[download] 100% of 50.00MiB in 00:05")
	if !ok2 {
		t.Fatal("expected a match for the 100%% line")
	}
	if p2.Percent != 100.0 {
		t.Fatalf("Percent = %v, want 100.0", p2.Percent)
	}

	if _, ok3 := parseProgressLine("[youtube] Extracting URL"); ok3 {
		t.Fatal("non-progress line should not match")
	}
}

// TestSponsorblockSegmentsFromInfo_ignoresChapterTitles pins the bug this
// parser shipped with for months: it read SponsorBlock segments out of the
// info.json's "chapters" by their "[SponsorBlock]: " title prefix, a shape
// real yt-dlp never writes there (SponsorBlockPP writes
// "sponsorblock_chapters"; the prefixed titles are merged into the media
// file's own chapters afterwards). Every video therefore stored an empty
// segment list. A chapter title alone must never produce a segment.
func TestSponsorblockSegmentsFromInfo_ignoresChapterTitles(t *testing.T) {
	var info downloadInfoJSON
	raw := `{"chapters":[{"start_time":10,"end_time":25,"title":"[SponsorBlock]: Sponsor"}]}`
	if err := json.Unmarshal([]byte(raw), &info); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if segs := sponsorblockSegmentsFromInfo(info); len(segs) != 0 {
		t.Fatalf("segments = %+v, want none from a chapter title", segs)
	}
}

// A failing call logs ALL of its stderr at warn, so production (info) sees it.
// Classify keeps only a 3-line, 600-byte tail for the error text; a failure
// once logged as the bare "ytdlp: retryable (rate limited or server error)"
// with no way to tell 429 from 503 or which request failed. It must not reuse
// the success message: a debug line under a call that returned an error reads
// as a separate, clean event.
func TestDownload_logsAllStderrWhenTheCallFails(t *testing.T) {
	mediaDir := t.TempDir()
	var buf bytes.Buffer
	logger := slog.New(slog.NewTextHandler(&buf, &slog.HandlerOptions{
		Level: slog.LevelInfo,
	}))

	t.Setenv("FAKE_YTDLP_ID", "dQw4w9WgXcQ")
	t.Setenv("FAKE_YTDLP_STDERR", "WARNING: fragment 1 retried\n"+
		"WARNING: fetch https://rr1.googlevideo.com/videoplayback?sig=SECRET\n"+
		"ERROR: Unable to download video subtitles for 'en': HTTP Error 429: Too Many Requests")
	t.Setenv("FAKE_YTDLP_EXIT", "1")

	r := New(RunnerConfig{
		Bin:            fakeBinPath(t),
		CookieProvider: func() (string, string) { return "cookie", "valid" },
		Sleep:          func(context.Context, time.Duration) error { return nil },
		MediaDir:       mediaDir,
		Logger:         logger,
	})
	if _, err := r.Download(context.Background(), DownloadReq{
		URL:     "https://youtu.be/dQw4w9WgXcQ",
		VideoID: "dQw4w9WgXcQ",
		Format:  "best-mp4",
	}, nil); err == nil {
		t.Fatal("want an error")
	}

	out := buf.String()
	for _, want := range []string{"fragment 1 retried", "rr1.googlevideo.com/videoplayback", "Unable to download video subtitles"} {
		if !strings.Contains(out, want) {
			t.Fatalf("log missing stderr line %q\n%s", want, out)
		}
	}
	if n := strings.Count(out, `level=WARN msg="yt-dlp failed"`); n != 3 {
		t.Fatalf("got %d warn entries, want one per stderr line\n%s", n, out)
	}
	for _, want := range []string{"video_id=dQw4w9WgXcQ", "exit_code=1"} {
		if !strings.Contains(out, want) {
			t.Fatalf("log missing %q\n%s", want, out)
		}
	}
	if strings.Contains(out, "SECRET") {
		t.Fatalf("query string reached the log\n%s", out)
	}
	if strings.Contains(out, "yt-dlp stderr") {
		t.Fatalf("a failing call must not log under the success message\n%s", out)
	}
}
