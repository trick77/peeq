package scan

import (
	"context"
	"errors"
	"testing"

	"github.com/trick77/peeq/internal/channelvideos"
	"github.com/trick77/peeq/internal/ytdlp"
)

// missingTabErr is yt-dlp's "this channel has no such tab" failure, the one
// listChannel swallows. IsMissingTab matches on the "does not have a"
// substring, so any stderr carrying that phrase lands here.
func missingTabErr(tab string) error {
	return &ytdlp.ExecError{
		Err:    errors.New("exit status 1"),
		Stderr: "ERROR: [youtube:tab] UC1: This channel does not have a " + tab + " tab",
	}
}

// undatedEntry is a listing entry with NO publish date. This is the shape that
// matters: isBackCatalogue returns false for an empty PublishedAt, so such a
// video is never filtered as back catalogue however old it really is.
func undatedEntry(id string) ytdlp.ChannelEntry {
	return ytdlp.ChannelEntry{
		ID: id, Title: id, DurationSeconds: 600, LiveStatus: "not_live",
		URL: "https://www.youtube.com/watch?v=" + id,
	}
}

// baselinedAt reads the subscription's baseline stamp.
func baselinedAt(t *testing.T, h *scanHarness) string {
	t.Helper()
	var got string
	if err := h.db.QueryRow(
		`SELECT COALESCE(baselined_at, '') FROM subscriptions WHERE channel_id = 'UC1'`,
	).Scan(&got); err != nil {
		t.Fatal(err)
	}
	return got
}

// A first pass where both tabs answer with the missing-tab error learned
// nothing. Stamping baselined_at on it would judge the channel's real back
// catalogue against an empty snapshot later: entries with no publish date are
// not back catalogue, so a channel's whole history would arrive in the inbox.
func TestScan_blindBaseline_doesNotFloodTheInboxWithBackCatalogue(t *testing.T) {
	h := newScanHarness(t)
	h.addAndSubscribe("UC1", false, "")
	h.lister.err = missingTabErr("videos")
	h.lister.streamErr = missingTabErr("streams")

	// Pass 1: both tabs blind.
	sub, _ := h.channels.ClaimDue(h.nowStr())
	if err := h.sched.scanOnce(context.Background(), sub); err == nil {
		t.Fatal("a baseline that saw neither tab reported success")
	}
	if got := baselinedAt(t, h); got != "" {
		t.Fatalf("baselined_at = %q after a pass that saw nothing, want it unstamped", got)
	}

	// Pass 2: yt-dlp recovers and the channel's real, undated back catalogue
	// appears.
	h.lister.err = nil
	h.lister.set("UC1", []ytdlp.ChannelEntry{
		undatedEntry("old1"), undatedEntry("old2"), undatedEntry("old3"),
	})
	scanAgain(t, h)

	pending, err := h.ledger.ListPending()
	if err != nil {
		t.Fatal(err)
	}
	if len(pending) != 0 {
		t.Fatalf("%d back-catalogue videos reached the inbox, want 0 — the first pass "+
			"that could actually see the channel is its baseline: %+v", len(pending), pending)
	}
	for _, id := range []string{"old1", "old2", "old3"} {
		if st := h.ledgerState(id); st != channelvideos.StateSeen {
			t.Fatalf("%s state = %q, want %q", id, st, channelvideos.StateSeen)
		}
	}
	if baselinedAt(t, h) == "" {
		t.Fatal("the pass that DID see the channel failed to baseline it")
	}
}

// A channel that genuinely has no streams tab — the overwhelmingly common
// shape — must still baseline off its /videos tab alone. The guard keys on
// "no tab answered", not on "some tab was missing", or it would block almost
// every channel peeq has.
func TestScan_baselineWithOnlyAVideosTab_stillBaselines(t *testing.T) {
	h := newScanHarness(t)
	h.addAndSubscribe("UC1", false, "")
	// newFakeLister already defaults streamErr to the missing-tab error.
	h.lister.set("UC1", []ytdlp.ChannelEntry{undatedEntry("v1")})

	sub, _ := h.channels.ClaimDue(h.nowStr())
	if err := h.sched.scanOnce(context.Background(), sub); err != nil {
		t.Fatalf("scanOnce: %v", err)
	}

	if baselinedAt(t, h) == "" {
		t.Fatal("a channel with only a videos tab failed to baseline")
	}
	if st := h.ledgerState("v1"); st != channelvideos.StateSeen {
		t.Fatalf("v1 state = %q, want %q", st, channelvideos.StateSeen)
	}
}
