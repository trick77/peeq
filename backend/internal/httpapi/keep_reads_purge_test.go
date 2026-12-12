package httpapi

import (
	"context"
	"encoding/json"
	"net/http"
	"testing"
	"time"

	"github.com/trick77/peeq/internal/videos"
	"github.com/trick77/ship/kit/waittest"
)

// The dialog's counts come from /keep-reads/impact, and the switch-off PUT then
// purges exactly those videos in the background.
func TestKeepReadsOff_impactThenPurge(t *testing.T) {
	deps := channelsTestDeps(t, &testResolver{})
	purged := make(chan string, 1)
	deps.OnKeptPurged = func(id string) { purged <- id }
	db := deps.Channels.DB()
	if _, err := db.Exec(`INSERT INTO channels (id, name, added_at) VALUES ('UCk', 'k', '2026-01-01')`); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`INSERT INTO channel_videos (video_id, channel_id, title, state) VALUES ('tomb', 'UCk', 't', 'queued')`); err != nil {
		t.Fatal(err)
	}
	if err := deps.Videos.Upsert(videos.Video{ID: "tomb", URL: "u", ChannelID: "UCk"}); err != nil {
		t.Fatal(err)
	}
	if err := deps.Videos.Tombstone("tomb"); err != nil {
		t.Fatal(err)
	}
	h := New(deps)
	cookie := loginAndGetCookie(t, h)

	rr := doReq(t, h, cookie, http.MethodGet, "/api/channels/UCk/keep-reads/impact", nil)
	if rr.Code != http.StatusOK {
		t.Fatalf("impact status = %d body=%s", rr.Code, rr.Body.String())
	}
	var got videos.KeptCounts
	if err := json.Unmarshal(rr.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	if got != (videos.KeptCounts{Deleted: 1}) {
		t.Fatalf("impact = %+v, want 1 deleted", got)
	}

	rr = putJSONWithCookie(t, h, cookie, "/api/channels/UCk", map[string]any{"keep_reads": false})
	if rr.Code != http.StatusOK {
		t.Fatalf("PUT status = %d body=%s", rr.Code, rr.Body.String())
	}
	waittest.Recv(t, "purge settled", purged)
	if v, err := deps.Videos.Get("tomb"); err != nil || v != nil {
		t.Fatalf("tomb = %+v err=%v after switch-off, want purged", v, err)
	}
}

// Turning the switch on starts nothing.
func TestKeepReadsOn_purgesNothing(t *testing.T) {
	deps := channelsTestDeps(t, &testResolver{})
	purged := make(chan string, 1)
	deps.OnKeptPurged = func(id string) { purged <- id }
	db := deps.Channels.DB()
	if _, err := db.Exec(`INSERT INTO channels (id, name, added_at, keep_reads) VALUES ('UCk', 'k', '2026-01-01', 0)`); err != nil {
		t.Fatal(err)
	}
	h := New(deps)
	cookie := loginAndGetCookie(t, h)
	if rr := putJSONWithCookie(t, h, cookie, "/api/channels/UCk", map[string]any{"keep_reads": true}); rr.Code != http.StatusOK {
		t.Fatalf("PUT status = %d body=%s", rr.Code, rr.Body.String())
	}
	select {
	case <-purged:
		t.Fatal("a purge ran on switch-on")
	case <-time.After(100 * time.Millisecond):
	}
}

// seedOffChannelTomb writes a keep_reads-off channel holding one tombstone, the
// state a purge cut short by a shutdown leaves behind.
func seedOffChannelTomb(t *testing.T, deps Deps) {
	t.Helper()
	db := deps.Channels.DB()
	if _, err := db.Exec(`INSERT INTO channels (id, name, added_at, keep_reads) VALUES ('UCk', 'k', '2026-01-01', 0)`); err != nil {
		t.Fatal(err)
	}
	if err := deps.Videos.Upsert(videos.Video{ID: "tomb", URL: "u", ChannelID: "UCk"}); err != nil {
		t.Fatal(err)
	}
	if err := deps.Videos.Tombstone("tomb"); err != nil {
		t.Fatal(err)
	}
}

// Boot finishes what a shutdown cut short: every channel that is off is
// purged again.
func TestResumeKeptPurges_finishesAPurgeAtBoot(t *testing.T) {
	deps := channelsTestDeps(t, &testResolver{})
	seedOffChannelTomb(t, deps)
	purged := make(chan string, 1)
	deps.OnKeptPurged = func(id string) { purged <- id }
	var started string
	deps.StartWorker = func(name string, run func(context.Context)) {
		started = name
		go run(context.Background())
	}
	New(deps)
	if started != "keep reads purge" {
		t.Fatalf("worker started = %q, want keep reads purge", started)
	}
	if id := waittest.Recv(t, "boot purge settled", purged); id != "UCk" {
		t.Fatalf("purged %q, want UCk", id)
	}
	if v, err := deps.Videos.Get("tomb"); err != nil || v != nil {
		t.Fatalf("tomb = %+v err=%v after boot, want purged", v, err)
	}
}

// A switch-off that arrives while a purge runs is not dropped: the claim says
// rerun, and the running purge takes the extra pass before it lets go.
func TestClaimPurge_overlappingOffAsksForARerun(t *testing.T) {
	deps := channelsTestDeps(t, &testResolver{})
	seedOffChannelTomb(t, deps)
	passes := 0
	s := &server{
		channels:      deps.Channels,
		videos:        deps.Videos,
		purgeInFlight: map[string]bool{},
		purgeRerun:    map[string]bool{},
		onPurgePass:   func(string) { passes++ },
	}
	if !s.claimPurge("UCk") {
		t.Fatal("first claim refused")
	}
	if s.claimPurge("UCk") {
		t.Fatal("second claim granted while the first runs")
	}
	if !s.purgeRerun["UCk"] {
		t.Fatal("overlapping off did not ask for a rerun")
	}
	s.runPurge("UCk")
	if passes != 2 {
		t.Fatalf("purge passes = %d, want 2 (the run plus the asked-for rerun)", passes)
	}
	if s.purgeInFlight["UCk"] || s.purgeRerun["UCk"] {
		t.Fatalf("claim not released: inflight=%v rerun=%v", s.purgeInFlight["UCk"], s.purgeRerun["UCk"])
	}
	if v, err := deps.Videos.Get("tomb"); err != nil || v != nil {
		t.Fatalf("tomb = %+v err=%v, want purged", v, err)
	}
	if !s.claimPurge("UCk") {
		t.Fatal("claim refused after the purge let go")
	}
}

func TestChannelStorage_endpoint(t *testing.T) {
	deps := channelsTestDeps(t, &testResolver{})
	seedOffChannelTomb(t, deps)
	h := New(deps)
	cookie := loginAndGetCookie(t, h)

	rr := doReq(t, h, cookie, http.MethodGet, "/api/channels/UCk/storage", nil)
	if rr.Code != http.StatusOK {
		t.Fatalf("status = %d body=%s", rr.Code, rr.Body.String())
	}
	var got videos.ChannelStorage
	if err := json.Unmarshal(rr.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	if got.Kept.Videos != 1 || got.OnDisk.Videos != 0 {
		t.Fatalf("storage = %+v, want the tombstone under kept", got)
	}

	if rr := doReq(t, h, cookie, http.MethodGet, "/api/channels/UCnope/storage", nil); rr.Code != http.StatusNotFound {
		t.Fatalf("unknown channel status = %d, want 404", rr.Code)
	}
	if _, err := deps.Channels.DB().Exec(`ALTER TABLE video_transcripts RENAME COLUMN vtt TO vtt_x`); err != nil {
		t.Fatal(err)
	}
	if rr := doReq(t, h, cookie, http.MethodGet, "/api/channels/UCk/storage", nil); rr.Code != http.StatusInternalServerError {
		t.Fatalf("broken query status = %d, want 500", rr.Code)
	}
}
