package httpapi

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/trick77/peeq/internal/channelvideos"
	"github.com/trick77/peeq/internal/rag"
	"github.com/trick77/peeq/internal/videos"
)

// seedInboxRead puts a video in the state the caption fetcher leaves behind: a
// pending ledger row, a videos row at StatusNew, a summary, and a .vtt under
// .summaries/. Returns the absolute path of that caption file.
func seedInboxRead(t *testing.T, h *pendingTestHarness, id string) {
	t.Helper()
	if err := h.ledger.Insert(channelvideos.Entry{
		VideoID: id, ChannelID: "UC1", Title: "A video",
		URL: "https://www.youtube.com/watch?v=" + id, DurationSeconds: 600, State: "pending",
	}); err != nil {
		t.Fatalf("insert ledger row: %v", err)
	}
	if err := h.videos.Upsert(videos.Video{ID: id, URL: "https://youtu.be/" + id}); err != nil {
		t.Fatalf("upsert: %v", err)
	}
	// source='caption' is what says this transcript was read to inform the
	// decision the card is still waiting on — the fact the ".summaries/" path
	// prefix used to carry.
	if err := h.videos.SetTranscript(id, videos.TranscriptSourceCaption, "WEBVTT\n"); err != nil {
		t.Fatalf("set transcript: %v", err)
	}
	if err := h.videos.SetSummaryText(id, "A summary."); err != nil {
		t.Fatalf("set summary: %v", err)
	}
	if err := h.videos.SetStatus(id, videos.StatusNew, ""); err != nil {
		t.Fatalf("set status: %v", err)
	}
}

// TestPendingIgnore_throwsAwayTheRead is the user's explicit choice made
// literal: ignoring a video means it is gone, not archived. The row that held
// the summary and the caption file that produced it both go, and the ledger row
// stays 'ignored' so the video is never read a second time.
func TestPendingIgnore_throwsAwayTheRead(t *testing.T) {
	h := newPendingTestServer(t)
	h.seedChannel("UC1")
	seedInboxRead(t, h, "p1")

	if rr := postJSON(t, h, "/api/pending/p1/ignore", nil); rr.Code != http.StatusOK {
		t.Fatalf("ignore status = %d", rr.Code)
	}

	if v, err := h.videos.Get("p1"); err != nil || v != nil {
		t.Fatalf("videos row survived the ignore: %+v (err %v)", v, err)
	}
	// The transcript went with the row on the cascade.
	if tr, err := h.videos.GetTranscript("p1"); err != nil || tr != nil {
		t.Fatalf("transcript survived the ignore: %+v (err %v)", tr, err)
	}
	e, err := h.ledger.Get("p1")
	if err != nil || e == nil {
		t.Fatalf("ledger row must survive: %+v (err %v)", e, err)
	}
	if e.State != channelvideos.StateIgnored {
		t.Fatalf("ledger state = %q, want ignored — it is what stops a re-read", e.State)
	}
}

// TestPendingIgnore_keepsAnIndexedRead is the exception the keep_reads setting
// buys. A read that made it into the search index survives being ignored: the
// row, its transcript and its chunks all stay, so the video remains findable in
// Search — the only place it ever appears, since status 'new' is excluded from
// every list.
//
// Its poster stays too. The pending cache holds the only picture such a video
// has, and both the summary page and the search card render one.
func TestPendingIgnore_keepsAnIndexedRead(t *testing.T) {
	h := newPendingTestServer(t)
	h.seedChannel("UC1")
	seedInboxRead(t, h, "p3")
	h.seedPendingThumbCache(t, "p3")
	seedChunks(t, h.rag, "p3", []rag.ChunkRow{
		{Ordinal: 0, Text: "the bit worth finding later", Kind: rag.KindTranscript, StartSeconds: 12},
	})

	if rr := postJSON(t, h, "/api/pending/p3/ignore", nil); rr.Code != http.StatusOK {
		t.Fatalf("ignore status = %d", rr.Code)
	}

	if v, err := h.videos.Get("p3"); err != nil || v == nil {
		t.Fatalf("an indexed read was discarded: %+v (err %v)", v, err)
	}
	if tr, err := h.videos.GetTranscript("p3"); err != nil || tr == nil {
		t.Fatalf("the indexed read's transcript went: %+v (err %v)", tr, err)
	}
	if indexed, err := h.rag.HasChunks(context.Background(), "p3"); err != nil || !indexed {
		t.Fatalf("chunks went with the ignore: indexed=%v (err %v)", indexed, err)
	}
	if got, err := h.ledger.GetThumbnail("p3"); err != nil || got == nil {
		t.Fatalf("a kept video lost the only poster it has: %+v (err %v)", got, err)
	}
	// The ledger row still has to move, or the video comes straight back.
	e, err := h.ledger.Get("p3")
	if err != nil || e == nil || e.State != channelvideos.StateIgnored {
		t.Fatalf("ledger state = %+v (err %v), want ignored", e, err)
	}
}

// TestPendingIgnore_twiceKeepsTheKeptReadsPoster covers the second press. A
// kept read is reachable from Search, and the page it opens still offers
// Ignore — so this endpoint is called a second time with the ledger row
// already 'ignored'. dropInboxRead declines on that state alone, so without the
// gate in the caller the reclaim would run and delete the one poster the first
// ignore deliberately spared.
func TestPendingIgnore_twiceKeepsTheKeptReadsPoster(t *testing.T) {
	h := newPendingTestServer(t)
	h.seedChannel("UC1")
	seedInboxRead(t, h, "p6")
	h.seedPendingThumbCache(t, "p6")
	seedChunks(t, h.rag, "p6", []rag.ChunkRow{
		{Ordinal: 0, Text: "worth finding later", Kind: rag.KindTranscript},
	})

	for i := range 2 {
		if rr := postJSON(t, h, "/api/pending/p6/ignore", nil); rr.Code != http.StatusOK {
			t.Fatalf("ignore %d status = %d", i+1, rr.Code)
		}
	}

	if got, err := h.ledger.GetThumbnail("p6"); err != nil || got == nil {
		t.Fatalf("the second ignore took the kept read's poster: %+v (err %v)", got, err)
	}
	if v, err := h.videos.Get("p6"); err != nil || v == nil {
		t.Fatalf("the second ignore discarded the kept read: %+v (err %v)", v, err)
	}
	if rec := h.getRaw(t, "/api/pending/p6/thumbnail"); rec.Code != http.StatusOK {
		t.Fatalf("poster status = %d after two ignores, want 200", rec.Code)
	}
}

// TestPendingThumbnail_servesAKeptReadsPoster is the half of "the poster stays"
// that keeping the bytes does not buy on its own. The ledger row is 'ignored'
// by then, and this endpoint used to 404 every row that had left the inbox —
// so both the summary page and the search card would have fallen back to the
// gradient placeholder while the picture sat in the database.
func TestPendingThumbnail_servesAKeptReadsPoster(t *testing.T) {
	h := newPendingTestServer(t)
	h.seedChannel("UC1")
	seedInboxRead(t, h, "p5")
	h.seedPendingThumbCache(t, "p5")
	seedChunks(t, h.rag, "p5", []rag.ChunkRow{
		{Ordinal: 0, Text: "worth finding later", Kind: rag.KindTranscript},
	})

	if rr := postJSON(t, h, "/api/pending/p5/ignore", nil); rr.Code != http.StatusOK {
		t.Fatalf("ignore status = %d", rr.Code)
	}

	rec := h.getRaw(t, "/api/pending/p5/thumbnail")
	if rec.Code != http.StatusOK {
		t.Fatalf("poster status = %d, want 200 — a kept read's only picture", rec.Code)
	}
	if rec.Body.Len() == 0 {
		t.Fatal("poster response is empty")
	}
}

// TestPendingIgnore_sparesADownloadedVideo is the guard that makes the deletion
// above safe. StatusNew is the videos.status column DEFAULT and the state a
// CANCELLED download is returned to, so ignoring on status alone would let this
// endpoint destroy a real video's row and its transcript. What tells the two
// apart is the transcript's recorded source.
func TestPendingIgnore_sparesADownloadedVideo(t *testing.T) {
	h := newPendingTestServer(t)
	h.seedChannel("UC1")
	if err := h.ledger.Insert(channelvideos.Entry{
		VideoID: "p2", ChannelID: "UC1", Title: "A video",
		URL: "https://www.youtube.com/watch?v=p2", DurationSeconds: 600, State: "pending",
	}); err != nil {
		t.Fatalf("insert ledger row: %v", err)
	}
	// A transcript that came from a real download, and a status a cancel left.
	if err := h.videos.Upsert(videos.Video{ID: "p2", URL: "https://youtu.be/p2"}); err != nil {
		t.Fatalf("upsert: %v", err)
	}
	if err := h.videos.SetTranscript("p2", videos.TranscriptSourceDownload, "WEBVTT\n"); err != nil {
		t.Fatalf("set transcript: %v", err)
	}
	if err := h.videos.SetStatus("p2", videos.StatusNew, ""); err != nil {
		t.Fatalf("set status: %v", err)
	}

	if rr := postJSON(t, h, "/api/pending/p2/ignore", nil); rr.Code != http.StatusOK {
		t.Fatalf("ignore status = %d", rr.Code)
	}

	v, err := h.videos.Get("p2")
	if err != nil {
		t.Fatalf("get: %v", err)
	}
	if v == nil {
		t.Fatal("ignoring destroyed a video whose transcript came from a download")
	}
	if tr, terr := h.videos.GetTranscript("p2"); terr != nil || tr == nil {
		t.Fatalf("the downloaded video's transcript was thrown away: %+v (err %v)", tr, terr)
	}
}

// TestPendingList_carriesSummaryState pins what the Inbox card reads. Both
// fields are needed and neither is enough alone: an empty summary_status means
// "not read yet" on an opted-in channel and "never will be" on an opted-out
// one, and those are different cards.
func TestPendingList_carriesSummaryState(t *testing.T) {
	h := newPendingTestServer(t)
	h.seedChannel("UC1")
	seedInboxRead(t, h, "p1")
	if err := h.videos.SetSummaryStatus("p1", videos.SummaryDone, ""); err != nil {
		t.Fatalf("set summary status: %v", err)
	}

	body := getJSON(t, h, "/api/pending")
	if !strings.Contains(body, `"summary_status":"done"`) {
		t.Fatalf("pending list is missing the summary status: %s", body)
	}
	if !strings.Contains(body, `"auto_summary":true`) {
		t.Fatalf("pending list is missing the channel opt-in: %s", body)
	}
	if !strings.Contains(body, `"has_subtitles":true`) {
		t.Fatalf("pending list is missing the captions flag: %s", body)
	}
}

// TestPendingList_noTranscriptSplitsOnCaptions is the distinction the card
// cannot make without this field. 'no_transcript' is recorded both for a video
// YouTube has no captions for and for one whose captions turned out to be
// music: same status, but the second has a transcript worth opening and the
// first has nothing at all behind the card.
func TestPendingList_noTranscriptSplitsOnCaptions(t *testing.T) {
	h := newPendingTestServer(t)
	h.seedChannel("UC1")

	// Captions on disk, no summary made of them — the music case.
	seedInboxRead(t, h, "music")
	if err := h.videos.SetSummaryStatus("music", videos.SummaryNoTranscript, ""); err != nil {
		t.Fatalf("set summary status: %v", err)
	}
	// No captions ever fetched.
	if err := h.ledger.Insert(channelvideos.Entry{
		VideoID: "silent", ChannelID: "UC1", Title: "No captions ever",
		URL: "https://www.youtube.com/watch?v=silent", DurationSeconds: 600, State: "pending",
	}); err != nil {
		t.Fatalf("insert: %v", err)
	}
	if err := h.videos.Upsert(videos.Video{ID: "silent", URL: "https://youtu.be/silent"}); err != nil {
		t.Fatalf("upsert: %v", err)
	}
	if err := h.videos.SetSummaryStatus("silent", videos.SummaryNoTranscript, ""); err != nil {
		t.Fatalf("set summary status: %v", err)
	}

	var got []struct {
		VideoID      string `json:"video_id"`
		HasSubtitles bool   `json:"has_subtitles"`
	}
	if err := json.Unmarshal([]byte(getJSON(t, h, "/api/pending")), &got); err != nil {
		t.Fatalf("decode: %v", err)
	}
	flags := map[string]bool{}
	for _, it := range got {
		flags[it.VideoID] = it.HasSubtitles
	}
	if !flags["music"] {
		t.Error("a video with captions but no summary reports no transcript to read")
	}
	if flags["silent"] {
		t.Error("a video that never got captions claims to have a transcript")
	}
}

// putJSON is putJSONWithCookie with a freshly-minted session, mirroring the
// postJSON helper these tests already use.
func putJSON(t *testing.T, h http.Handler, path string, body any) *httptest.ResponseRecorder {
	t.Helper()
	return putJSONWithCookie(t, h, loginAndGetCookie(t, h), path, body)
}

// TestChannelPut_autoSummary covers the per-channel opt-out over HTTP. The
// interesting case is the last one: auto_summary lives on the channel, not the
// subscription, so a request carrying only it must not be rejected for a
// channel that is merely added.
func TestChannelPut_autoSummary(t *testing.T) {
	h := newPendingTestServer(t)
	h.seedChannel("UC1")

	rr := putJSON(t, h, "/api/channels/UC1", map[string]any{"auto_summary": false})
	if rr.Code != http.StatusOK {
		t.Fatalf("status = %d, body = %s", rr.Code, rr.Body.String())
	}
	if !strings.Contains(rr.Body.String(), `"auto_summary":false`) {
		t.Fatalf("body = %s, want the stored value echoed back", rr.Body.String())
	}

	c, err := h.channels.Get("UC1")
	if err != nil || c == nil {
		t.Fatalf("get channel: %v", err)
	}
	if c.AutoSummary {
		t.Fatal("auto_summary was not persisted")
	}

	// And back on again, so the toggle is not one-way.
	if rr := putJSON(t, h, "/api/channels/UC1", map[string]any{"auto_summary": true}); rr.Code != http.StatusOK {
		t.Fatalf("status = %d", rr.Code)
	}
	if c, _ := h.channels.Get("UC1"); c == nil || !c.AutoSummary {
		t.Fatal("auto_summary did not go back on")
	}
}

// TestChannelPut_keepReads covers the second channel-level switch. It defaults
// ON (0042) — off purges a video on delete — and, living on the channel like
// auto_summary, it is settable on a channel that is merely added. The last
// assertion is the one worth having: a request that sets only one of the two
// must not report the other as off.
func TestChannelPut_keepReads(t *testing.T) {
	h := newPendingTestServer(t)
	h.seedChannel("UC1")

	c, err := h.channels.Get("UC1")
	if err != nil || c == nil {
		t.Fatalf("get channel: %v", err)
	}
	if !c.KeepReads {
		t.Fatal("keep_reads must default to on")
	}
	if rr := putJSON(t, h, "/api/channels/UC1", map[string]any{"keep_reads": false}); rr.Code != http.StatusOK {
		t.Fatalf("status = %d, body = %s", rr.Code, rr.Body.String())
	}

	rr := putJSON(t, h, "/api/channels/UC1", map[string]any{"keep_reads": true})
	if rr.Code != http.StatusOK {
		t.Fatalf("status = %d, body = %s", rr.Code, rr.Body.String())
	}
	if !strings.Contains(rr.Body.String(), `"keep_reads":true`) {
		t.Fatalf("body = %s, want the stored value echoed back", rr.Body.String())
	}
	if c, _ := h.channels.Get("UC1"); c == nil || !c.KeepReads {
		t.Fatal("keep_reads was not persisted")
	}

	// A request about the OTHER switch must leave this one alone, and say so.
	rr = putJSON(t, h, "/api/channels/UC1", map[string]any{"auto_summary": false})
	if rr.Code != http.StatusOK {
		t.Fatalf("status = %d, body = %s", rr.Code, rr.Body.String())
	}
	if !strings.Contains(rr.Body.String(), `"keep_reads":true`) {
		t.Fatalf("body = %s, want keep_reads reported as stored, not as its zero value", rr.Body.String())
	}
	if c, _ := h.channels.Get("UC1"); c == nil || !c.KeepReads {
		t.Fatal("a request about auto_summary turned keep_reads off")
	}
}

// The Inbox card shows what a read is about: its category and labels ride on
// the list, and a video peeq has not read yet carries neither.
func TestPendingList_carriesCategoryAndSubcategories(t *testing.T) {
	h := newPendingTestServer(t)
	h.seedChannel("UC1")
	seedInboxRead(t, h, "pc1")
	if err := h.videos.SetCategory("pc1", "sports"); err != nil {
		t.Fatalf("set category: %v", err)
	}
	if ok, err := h.videos.SetSubcategoriesIfCurrent(context.Background(), "pc1", "sports", "A summary.", []string{"sports/cycling"}); err != nil || !ok {
		t.Fatalf("label: %v, %v", ok, err)
	}
	if err := h.ledger.Insert(channelvideos.Entry{
		VideoID: "pc2", ChannelID: "UC1", Title: "unread",
		URL: "https://www.youtube.com/watch?v=pc2", State: "pending",
	}); err != nil {
		t.Fatalf("insert: %v", err)
	}

	var items []pendingItem
	if err := json.Unmarshal([]byte(getJSON(t, h, "/api/pending")), &items); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	byID := map[string]pendingItem{}
	for _, it := range items {
		byID[it.VideoID] = it
	}
	read := byID["pc1"]
	if read.Category != "sports" || len(read.Subcategories) != 1 || read.Subcategories[0].ID != "sports/cycling" || read.Subcategories[0].Label == "" {
		t.Fatalf("read = %+v, want sports with the cycling label", read)
	}
	unread := byID["pc2"]
	if unread.Category != "" || len(unread.Subcategories) != 0 {
		t.Fatalf("unread = %+v, want no category or labels", unread)
	}
}
