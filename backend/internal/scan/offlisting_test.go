package scan

import (
	"testing"

	"github.com/trick77/peeq/internal/channelvideos"
	"github.com/trick77/peeq/internal/videos"
	"github.com/trick77/peeq/internal/ytdlp"
)

// dropFromListing replaces the channel's listing with entries that no longer
// mention the parked video — what happens naturally as a channel keeps
// publishing and an older upload falls past defaultListSize.
func dropFromListing(t *testing.T, h *scanHarness, keep ...ytdlp.ChannelEntry) {
	t.Helper()
	if keep == nil {
		keep = []ytdlp.ChannelEntry{}
	}
	h.lister.set("UC1", keep)
}

// TestScan_parkedVideoOffListing_isStillRechecked is the whole point of the
// off-listing pass.
//
// A video parked as unavailable also had its videos row discarded
// (Worker.park), so the ledger row is the only record of it left. Re-checking
// only the ids the LISTING returned meant that record went unread forever once
// the video aged past the listing cap — permanent loss, and permanent
// specifically for videos parked in error, since a stale yt-dlp condemns a
// batch that then ages out together.
func TestScan_parkedVideoOffListing_isStillRechecked(t *testing.T) {
	h := parkedHarness(t, false /*autodownload*/)
	dropFromListing(t, h)
	backdate(t, h, "v1")
	prober := useProber(t, h, &fakeProber{availability: "public"})

	scanAgain(t, h)

	if prober.calls != 1 {
		t.Fatalf("probed %d times for a parked video the listing dropped, want 1", prober.calls)
	}
	if st := h.ledgerState("v1"); st != channelvideos.StatePending {
		t.Fatalf("v1 state = %q, want %q — a reachable video must return to the inbox", st, channelvideos.StatePending)
	}
	pending, _ := h.ledger.ListPending()
	if len(pending) != 1 || pending[0].VideoID != "v1" {
		t.Fatalf("pending = %+v, want exactly v1", pending)
	}
}

// The revived row is the ONLY description of the video left, so an
// autodownload channel has to be able to enqueue straight from it — the
// listing entry the ordinary path uses does not exist here.
func TestScan_parkedVideoOffListing_autodownloadQueuesFromTheLedgerRow(t *testing.T) {
	h := parkedHarness(t, true /*autodownload*/)
	dropFromListing(t, h)
	backdate(t, h, "v1")
	useProber(t, h, &fakeProber{availability: "public"})

	scanAgain(t, h)

	if st := h.ledgerState("v1"); st != channelvideos.StateQueued {
		t.Fatalf("v1 state = %q, want %q", st, channelvideos.StateQueued)
	}
	jobsList, _ := h.jobs.ListQueue(100)
	if len(jobsList) != 1 {
		t.Fatalf("jobs = %d, want 1", len(jobsList))
	}
	v, err := h.videos.Get("v1")
	if err != nil {
		t.Fatal(err)
	}
	if v == nil {
		t.Fatal("no videos row was recreated; the download would have nothing to work from")
	}
	// Title and URL come off the ledger row, which is why parking keeps them.
	if v.URL == "" || v.Title == "" {
		t.Fatalf("videos row = %+v, want URL and title carried over from the ledger", v)
	}
}

// The same hand-added video, caught while its download is still queued or
// running: nothing on the row says "finished" yet, but it has a job. A revive
// that enqueued it again downloaded it twice; one that offered it in the inbox
// asked about a video already on its way.
func TestScan_parkedVideoOffListing_alreadyQueued_isNotRequeued(t *testing.T) {
	for name, autodownload := range map[string]bool{"autodownload": true, "inbox": false} {
		t.Run(name, func(t *testing.T) {
			h := parkedHarness(t, autodownload)
			dropFromListing(t, h)
			backdate(t, h, "v1")
			if _, err := h.videos.UpsertAndEnqueueDownload(videos.Video{
				ID: "v1", URL: "https://www.youtube.com/watch?v=v1", Title: "v1", ChannelID: "UC1",
			}, 100); err != nil {
				t.Fatal(err)
			}
			useProber(t, h, &fakeProber{availability: "public"})

			scanAgain(t, h)

			if jobsList, _ := h.jobs.ListQueue(100); len(jobsList) != 1 {
				t.Fatalf("jobs = %d, want the 1 it already had", len(jobsList))
			}
			if st := h.ledgerState("v1"); st != channelvideos.StateQueued {
				t.Fatalf("v1 state = %q, want %q", st, channelvideos.StateQueued)
			}
		})
	}
}

// The user's likeliest reaction to a misclassified video is to add it by hand,
// which leaves the ledger row parked while the videos row is complete. A
// revive must not undo that: re-queueing a finished video wipes its thumbnail
// through enqueueAuto's Upsert and downloads it a second time.
func TestScan_parkedVideoOffListing_alreadyDownloaded_isNotRequeued(t *testing.T) {
	h := parkedHarness(t, true /*autodownload*/)
	dropFromListing(t, h)
	backdate(t, h, "v1")
	if err := h.videos.Upsert(videos.Video{
		ID: "v1", URL: "https://www.youtube.com/watch?v=v1", Title: "v1",
		ChannelID: "UC1", DurationSeconds: 600,
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := h.db.Exec(
		`UPDATE videos SET status = 'downloaded', downloaded_at = datetime('now'), media_path = 'media/v1.mp4' WHERE id = 'v1'`,
	); err != nil {
		t.Fatal(err)
	}
	if err := h.videos.SetThumbnail("v1", "image/jpeg", []byte("POSTER")); err != nil {
		t.Fatal(err)
	}
	useProber(t, h, &fakeProber{availability: "public"})

	scanAgain(t, h)

	v, err := h.videos.Get("v1")
	if err != nil {
		t.Fatal(err)
	}
	if v.Status != "downloaded" {
		t.Fatalf("videos status = %q, want it left downloaded", v.Status)
	}
	if !v.HasThumbnail {
		t.Fatal("the poster was lost by a re-queue of a finished video")
	}
	if jobsList, _ := h.jobs.ListQueue(100); len(jobsList) != 0 {
		t.Fatalf("jobs = %d, want 0 — the video is already on disk", len(jobsList))
	}
	if st := h.ledgerState("v1"); st != channelvideos.StateQueued {
		t.Fatalf("v1 state = %q, want %q", st, channelvideos.StateQueued)
	}
}
