package main

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/trick77/peeq/internal/activity"
	"github.com/trick77/peeq/internal/store"
	"github.com/trick77/peeq/internal/ytdlp"
	"github.com/trick77/ship/kit/waittest"
)

// fakeYtdlpBin installs an executable in dir that reports version when run
// with --version, so the ticker's "what is installed?" half has a real binary.
func fakeYtdlpBin(t *testing.T, version string) string {
	t.Helper()
	dir := t.TempDir()
	bin := ytdlp.InstalledBin(dir)
	if err := os.MkdirAll(filepath.Dir(bin), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(bin, []byte("#!/bin/sh\necho "+version+"\n"), 0o755); err != nil {
		t.Fatalf("write fake yt-dlp: %v", err)
	}
	return dir
}

// runCheckOnce runs the ticker so only the boot check fires and waits for the
// CACHE to change before cancelling. Waiting on fetch returning is not enough:
// on a fetch error the ticker checks ctx.Err() first and returns WITHOUT
// recording (a cancelled fetch is a shutdown), so an early cancel lost the
// write and flaked on CI.
func runCheckOnce(t *testing.T, dir string, fetch func(context.Context) (string, error), cache *ytdlp.StatusCache) {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	before := cache.Get()
	done := make(chan struct{})
	go func() {
		defer close(done)
		runYtdlpVersionCheckTicker(ctx, dir, time.Hour, fetch, cache, nil)
	}()
	waittest.For(t, "the release check to record a result", func() bool { return cache.Get() != before })
	cancel()
	<-done
}

// The ticker reports and nothing else: peeq used to blind-download the latest
// release here, swapping the extractor with no announcement. Installing is the
// Settings Update button's job, so the binary on disk stays untouched.
func TestYtdlpVersionCheck_recordsAndNeverInstalls(t *testing.T) {
	dir := fakeYtdlpBin(t, "2026.07.01")
	binPath := ytdlp.InstalledBin(dir)
	before, err := os.ReadFile(binPath)
	if err != nil {
		t.Fatalf("read fake binary: %v", err)
	}

	cache := ytdlp.NewStatusCache()
	runCheckOnce(t, dir, func(context.Context) (string, error) { return "2026.08.15", nil }, cache)

	got := cache.Get()
	if got.Installed != "2026.07.01" || got.Latest != "2026.08.15" || !got.UpdateAvailable() || got.CheckedAt.IsZero() {
		t.Fatalf("status = %+v, want installed 2026.07.01 / latest 2026.08.15, update available, stamped", got)
	}
	if after, err := os.ReadFile(binPath); err != nil || string(after) != string(before) {
		t.Fatalf("the version check replaced the yt-dlp binary (err %v); it must only report", err)
	}
}

// A GitHub outage must not blank the release: the update indicator would
// vanish because the CHECK broke, not because anything was installed.
func TestYtdlpVersionCheck_fetchFails_keepsLastKnownRelease(t *testing.T) {
	dir := fakeYtdlpBin(t, "2026.07.01")
	cache := ytdlp.NewStatusCache()
	checked := time.Date(2026, 7, 30, 8, 0, 0, 0, time.UTC)
	cache.SetChecked("2026.07.01", "2026.08.15", checked)

	runCheckOnce(t, dir, func(context.Context) (string, error) { return "", errors.New("no such host") }, cache)

	got := cache.Get()
	if got.Latest != "2026.08.15" || !got.UpdateAvailable() {
		t.Fatalf("a failed check discarded the pending update: %+v", got)
	}
	if got.CheckErr == "" || !got.CheckedAt.Equal(checked) {
		t.Fatalf("failed check: %+v, want an error recorded and CheckedAt kept at %v", got, checked)
	}
}

// The only test of the Activity write with a REAL store: activity.Record
// swallows errors and the kind/outcome pair is enforced by a CHECK in
// 0008_activity.sql, so a wrong pair would fail silently and forever.
//
// One ticker: boot sees a release already pending (seeded, not announced, or a
// daily restart would log one row per boot), a later tick discovers a new one
// (announced), and the tick after that repeats it (silent). Exactly one row.
func TestYtdlpVersionCheck_recordsActivityOnce(t *testing.T) {
	db, err := store.Open(filepath.Join(t.TempDir(), "t.db"))
	if err != nil {
		t.Fatalf("open db: %v", err)
	}
	t.Cleanup(func() { db.Close() })
	if err := store.Migrate(t.Context(), db); err != nil {
		t.Fatalf("migrate: %v", err)
	}
	rec := activity.New(db)
	dir := fakeYtdlpBin(t, "2026.07.01")

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	var calls atomic.Int32
	done := make(chan struct{})
	go func() {
		defer close(done)
		runYtdlpVersionCheckTicker(ctx, dir, time.Millisecond, func(context.Context) (string, error) {
			if calls.Add(1) == 1 {
				return "2026.08.15", nil
			}
			return "2026.09.20", nil
		}, ytdlp.NewStatusCache(), rec)
	}()
	// Checks run sequentially: the 4th starting proves the 3rd finished writing.
	waittest.For(t, "three release checks to complete", func() bool { return calls.Load() > 3 })
	cancel()
	<-done

	page, err := rec.Recent(0, 40, "")
	if err != nil {
		t.Fatalf("read activity: %v", err)
	}
	if len(page.Events) != 1 {
		t.Fatalf("logged %d rows, want exactly 1 (0 = CHECK rejected the pair, 2 = boot announced): %+v", len(page.Events), page.Events)
	}
	got := page.Events[0]
	if got.Kind != activity.KindYtdlp || got.Outcome != activity.OutcomeWarn || !strings.Contains(got.Summary, "20.09.2026") {
		t.Fatalf("event = %+v, want %s/%s naming 20.09.2026", got, activity.KindYtdlp, activity.OutcomeWarn)
	}
}
