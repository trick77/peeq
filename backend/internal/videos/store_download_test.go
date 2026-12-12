package videos

import (
	"testing"
)

// Tests for store_download.go: the download lifecycle (status, requested
// format, the successful-download write, and tombstoning).

// TestTombstoneKeepsSubtitlePathAndSummary pins what a tombstone remembers:
// only media_path is cleared. subtitle_path stays because the .vtt stays — it
// is the only source a transcript can be re-chunked or re-embedded from, and
// the DTO derives has_subtitles from it, so clearing it also hid the transcript
// view on a video that still had one.
func TestTombstoneKeepsTranscriptAndSummary(t *testing.T) {
	s := New(openTestDB(t))
	const id = "vid1"
	if err := s.Upsert(Video{ID: id, URL: "u"}); err != nil {
		t.Fatalf("upsert: %v", err)
	}
	if err := s.SetDownloaded(id, DownloadedResult{
		MediaPath:     "/media/vid1.mp4",
		FilesizeBytes: 10,
	}); err != nil {
		t.Fatalf("set downloaded: %v", err)
	}
	if err := s.SetTranscript(id, TranscriptSourceDownload, "WEBVTT"); err != nil {
		t.Fatalf("set transcript: %v", err)
	}
	if err := s.SetSummary(id, "a summary", `[]`, `[]`); err != nil {
		t.Fatalf("set summary: %v", err)
	}
	if err := s.Tombstone(id); err != nil {
		t.Fatalf("tombstone: %v", err)
	}
	v, err := s.Get(id)
	if err != nil {
		t.Fatalf("get: %v", err)
	}
	if !v.HasTranscript {
		t.Error("the transcript was lost by the tombstone, want kept")
	}
	if v.MediaPath != "" {
		t.Errorf("media_path = %q, want empty after tombstone", v.MediaPath)
	}
	if v.Summary != "a summary" {
		t.Errorf("summary = %q, want kept after tombstone", v.Summary)
	}
	if v.Status != "tombstoned" {
		t.Errorf("status = %q, want tombstoned", v.Status)
	}
}

func TestSetDownloaded_recordsResult(t *testing.T) {
	s := New(openTestDB(t))
	if err := s.Upsert(Video{ID: "v", URL: "u"}); err != nil {
		t.Fatalf("upsert: %v", err)
	}
	// A prior error should be cleared by a successful download.
	if err := s.SetStatus("v", "error", "was rate limited"); err != nil {
		t.Fatalf("set status: %v", err)
	}
	if err := s.SetDownloaded("v", DownloadedResult{
		MediaPath:            "/media/chan/v/v.mp4",
		FilesizeBytes:        123456,
		FormatUsed:           "bv*+ba",
		SponsorblockSegments: `[{"category":"sponsor"}]`,
	}); err != nil {
		t.Fatalf("set downloaded: %v", err)
	}
	got, err := s.Get("v")
	if err != nil {
		t.Fatalf("get: %v", err)
	}
	if got.Status != "downloaded" {
		t.Fatalf("status = %q, want downloaded", got.Status)
	}
	if got.MediaPath != "/media/chan/v/v.mp4" {
		t.Fatalf("media_path = %q", got.MediaPath)
	}
	if got.FilesizeBytes != 123456 {
		t.Fatalf("filesize = %d, want 123456", got.FilesizeBytes)
	}
	if got.FormatUsed != "bv*+ba" {
		t.Fatalf("format_used = %q", got.FormatUsed)
	}
	if got.SponsorblockSegments != `[{"category":"sponsor"}]` {
		t.Fatalf("sponsorblock = %q", got.SponsorblockSegments)
	}
	if got.ErrorMessage != "" {
		t.Fatalf("error_message = %q, want cleared", got.ErrorMessage)
	}
	if got.DownloadedAt == "" {
		t.Fatalf("downloaded_at not stamped")
	}
}

// TestSweepCandidates_filtersByWatchedFavoriteStatusAndCutoff exercises the
// retention sweeper's underlying query directly: only a downloaded, watched,
// non-favorite video whose watched_at is strictly before cutoff comes back —
// there is nothing to reclaim from a video that has no file.
func TestSweepCandidates_filtersByWatchedFavoriteStatusAndCutoff(t *testing.T) {
	db := openTestDB(t)
	s := New(db)

	seed := func(id string, watched, favorite bool, watchedAt, status string) {
		t.Helper()
		if err := s.Upsert(Video{ID: id, URL: "u-" + id}); err != nil {
			t.Fatalf("upsert %s: %v", id, err)
		}
		watchedInt := 0
		if watched {
			watchedInt = 1
		}
		favInt := 0
		if favorite {
			favInt = 1
		}
		_, err := db.Exec(
			`UPDATE videos SET watched = ?, favorite = ?, watched_at = ?, status = ? WHERE id = ?`,
			watchedInt, favInt, nullStr(watchedAt), status, id,
		)
		if err != nil {
			t.Fatalf("seed %s: %v", id, err)
		}
	}

	const cutoff = "2026-01-01 00:00:00"
	seed("old-eligible", true, false, "2025-01-01 00:00:00", "downloaded")   // before cutoff, watched, not fav -> candidate
	seed("old-favorite", true, true, "2025-01-01 00:00:00", "downloaded")    // favorite -> excluded
	seed("unwatched", false, false, "", "downloaded")                        // not watched -> excluded
	seed("old-tombstoned", true, false, "2025-01-01 00:00:00", "tombstoned") // already gone -> excluded
	seed("recent", true, false, "2026-06-01 00:00:00", "downloaded")         // after cutoff -> excluded
	// No file to reclaim, so not a candidate however long ago it was watched.
	// This is the re-download of a long-ago-watched video, mid-flight: the loose
	// status != 'tombstoned' form used to match it and flip it straight back to
	// 'tombstoned' while its job was still queued.
	seed("requeued", true, false, "2025-01-01 00:00:00", "queued")
	seed("failed", true, false, "2025-01-01 00:00:00", "error")

	got, err := s.SweepCandidates(cutoff)
	if err != nil {
		t.Fatalf("sweep candidates: %v", err)
	}
	if len(got) != 1 || got[0].ID != "old-eligible" {
		ids := make([]string, len(got))
		for i, v := range got {
			ids[i] = v.ID
		}
		t.Fatalf("sweep candidates = %v, want [old-eligible]", ids)
	}
}

func TestTombstone_revokesShareLink(t *testing.T) {
	db := openTestDB(t)
	s := New(db)
	if err := s.Upsert(Video{ID: "v1", URL: "u"}); err != nil {
		t.Fatalf("seed video: %v", err)
	}
	// A live share link for the video...
	if _, err := db.Exec(`INSERT INTO share_links (token, video_id) VALUES (?, ?)`, "tok", "v1"); err != nil {
		t.Fatalf("seed share link: %v", err)
	}
	if err := s.Tombstone("v1"); err != nil {
		t.Fatalf("Tombstone: %v", err)
	}
	// ...must be gone once the video is tombstoned.
	var n int
	if err := db.QueryRow(`SELECT COUNT(*) FROM share_links WHERE video_id = ?`, "v1").Scan(&n); err != nil {
		t.Fatalf("count: %v", err)
	}
	if n != 0 {
		t.Fatalf("share link survived a tombstone (count=%d)", n)
	}
	// The video row itself stays, marked tombstoned.
	v, err := s.Get("v1")
	if err != nil || v == nil || v.Status != "tombstoned" {
		t.Fatalf("Get after tombstone = (%+v, %v), want status tombstoned", v, err)
	}
}

// TestMediaRef pins the small read the media range handler makes on every
// request during playback, instead of the full row with its subqueries.
func TestMediaRef(t *testing.T) {
	s := newTestStore(t)
	if err := s.Upsert(Video{ID: "v1", URL: "u", Title: "Named"}); err != nil {
		t.Fatalf("upsert: %v", err)
	}
	if err := s.SetDownloaded("v1", DownloadedResult{MediaPath: "UC/v1.mp4"}); err != nil {
		t.Fatalf("set downloaded: %v", err)
	}
	ref, err := s.MediaRef("v1")
	if err != nil || ref == nil {
		t.Fatalf("MediaRef: %v %v", ref, err)
	}
	if ref.ID != "v1" || ref.Title != "Named" || ref.MediaPath != "UC/v1.mp4" {
		t.Fatalf("ref = %+v", ref)
	}
	if ref, err := s.MediaRef("nope"); err != nil || ref != nil {
		t.Fatalf("unknown id: %+v %v, want nil, nil", ref, err)
	}
}
