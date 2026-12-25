package summarize

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/trick77/peeq/internal/channels"
	"github.com/trick77/peeq/internal/faulttest"
	"github.com/trick77/peeq/internal/llm"
	"github.com/trick77/peeq/internal/videos"
	"github.com/trick77/peeq/internal/ytdlp"
)

// countingCompleter answers every prompt and counts the round trips. Counting
// is the point: these tests are about how many LLM calls a video costs, not
// about what the model said.
type countingCompleter struct {
	reply string
	calls int
}

func (c *countingCompleter) Complete(_ context.Context, m []llm.Message) (string, error) {
	c.calls++
	// The classify step wants a bare category id, and NormalizeCategory would
	// turn prose into "uncategorized" — which is also what a skipped classify
	// leaves behind. Answering it properly keeps the two distinguishable. The
	// subcategory prompt is checked first: "subcategory ids" contains
	// "category id".
	switch {
	case strings.Contains(m[0].Content, "subcategory ids"):
		return `{"subcategories":["models"]}`, nil
	case strings.Contains(m[0].Content, "category id"):
		return "ai", nil
	}
	return c.reply, nil
}

// writeVTT puts a minimal speech transcript at full. It has to read as speech:
// the worker routes music-only captions to no_transcript before any of the
// behaviour under test here can happen.
func writeVTT(t *testing.T, full string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	vtt := "WEBVTT\n\n" +
		"00:00:00.000 --> 00:00:02.000\nHello there, welcome to the video.\n\n" +
		"00:00:02.000 --> 00:00:04.000\nToday we will talk about testing Go workers.\n"
	if err := os.WriteFile(full, []byte(vtt), 0o644); err != nil {
		t.Fatalf("write vtt: %v", err)
	}
}

// writeInboxCaption puts a .vtt where the caption fetcher would have put it —
// under MediaDir/.summaries/<id>/ — and returns the MediaDir-relative path.
// Where the file lives is not incidental to these tests: it is half of what
// tells the worker this transcript was read to inform a decision rather than
// obtained by downloading.
func writeInboxCaption(t *testing.T, h *workerHarness, id string) string {
	t.Helper()
	rel := filepath.Join(ytdlp.SummaryDirName, id, id+".en.vtt")
	writeVTT(t, filepath.Join(h.mediaDir, rel))
	return rel
}

// seedTranscript stores the .vtt at rel on the video's row, the way the
// download worker and the caption fetcher now do, and keeps writing
// subtitle_path so the tests still describe where the file came from.
//
// The source follows the path: a caption under .summaries/ was read to inform
// an inbox decision, anything else arrived with a download. That is exactly the
// rule migration 0027 turned from a path-prefix guess into a stored fact.
func seedTranscript(t *testing.T, h *workerHarness, id, rel string) {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(h.mediaDir, rel))
	if err != nil {
		t.Fatalf("read seeded vtt: %v", err)
	}
	source := videos.TranscriptSourceDownload
	if strings.HasPrefix(filepath.ToSlash(rel), ytdlp.SummaryDirName+"/") {
		source = videos.TranscriptSourceCaption
	}
	if err := h.videos.SetTranscript(id, source, string(data)); err != nil {
		t.Fatalf("set transcript: %v", err)
	}
	if err := h.videos.SetAudioLanguage(id, "en"); err != nil {
		t.Fatalf("set subtitle: %v", err)
	}
}

// seedChannel writes a bare channels row with keep_reads set as given, and
// points the video at it. The flag reaches the worker through the join
// videoColumns already makes. A video with no channels row at all reads as on
// (0042), so a test about the off path seeds an off channel explicitly.
func seedChannel(t *testing.T, h *workerHarness, channelID, videoID string, keepReads bool) {
	t.Helper()
	if _, err := h.db.Exec(
		`INSERT INTO channels (id, keep_reads) VALUES (?, ?)
		 ON CONFLICT(id) DO UPDATE SET keep_reads = excluded.keep_reads`,
		channelID, keepReads); err != nil {
		t.Fatalf("seed channel: %v", err)
	}
	if _, err := h.db.Exec(`UPDATE videos SET channel_id = ? WHERE id = ?`, channelID, videoID); err != nil {
		t.Fatalf("point video at channel: %v", err)
	}
}

// TestInboxVideoIsCategorizedButNotIndexed is the inbox read's cost line. A
// video peeq read to help decide whether to download it gets the prose (short
// and in depth) and its category and subcategories, so Search, MCP and the
// Inbox card can tell what it is about. Key points and, on a channel with
// keep_reads off, embeddings stay deferred: those are investments in a video
// the library keeps, and this one may still be ignored.
func TestInboxVideoIsCategorizedButNotIndexed(t *testing.T) {
	h := newWorkerHarness(t)
	rel := writeInboxCaption(t, h, "inbox1")

	if err := h.videos.Upsert(videos.Video{ID: "inbox1", URL: "https://youtu.be/inbox1"}); err != nil {
		t.Fatalf("upsert: %v", err)
	}
	seedChannel(t, h, "UCoff", "inbox1", false)
	seedTranscript(t, h, "inbox1", rel)
	if err := h.videos.SetStatus("inbox1", videos.StatusNew, ""); err != nil {
		t.Fatalf("set status: %v", err)
	}
	if _, err := h.jobs.Enqueue("inbox1"); err != nil {
		t.Fatalf("enqueue: %v", err)
	}

	// countingEmbedder would record any embedding call; failCompleter-style
	// counting on the completer tells us how many LLM round trips happened.
	completer := &countingCompleter{reply: "A summary of the video."}
	embedder := &countingEmbedder{dim: 1536}
	w := NewWorker(WorkerDeps{
		Jobs: h.jobs, Videos: h.videos, Rag: h.rag,
		Summarizer: New(completer), Embedder: embedder,
		EmbedModel: "test-model", EmbedDim: 1536})
	if _, err := w.processOne(t.Context()); err != nil {
		t.Fatalf("processOne: %v", err)
	}

	v, err := h.videos.Get("inbox1")
	if err != nil || v == nil {
		t.Fatalf("get: %v", err)
	}
	if v.Summary == "" {
		t.Fatal("expected the prose summary to be written")
	}
	if v.SummaryStatus != videos.SummaryDone {
		t.Fatalf("summary_status = %q, want done", v.SummaryStatus)
	}
	if v.Category != "ai" {
		t.Fatalf("category = %q, want ai (inbox reads are classified)", v.Category)
	}
	subs, err := h.videos.SubcategoriesCtx(t.Context(), "inbox1")
	if err != nil {
		t.Fatalf("subcategories: %v", err)
	}
	if len(subs) != 1 || subs[0] != "ai/models" {
		t.Fatalf("subcategories = %v, want [ai/models]", subs)
	}
	if v.EmbedModel != "" {
		t.Fatalf("embed_model = %q, want empty (no embedding)", v.EmbedModel)
	}
	// The column defaults to an empty JSON array, so "" and "[]" both mean
	// "nothing was written"; anything else means the deferred step ran.
	if v.KeyPoints != "" && v.KeyPoints != "[]" {
		t.Fatalf("key_points = %q, want empty (no key-points call)", v.KeyPoints)
	}
	if embedder.calls != 0 {
		t.Fatalf("embedder called %d times, want 0", embedder.calls)
	}
	// Four calls: summary, classify, subcategories, in-depth. Anything more
	// means a deferred step ran anyway.
	if completer.calls != 4 {
		t.Fatalf("completer called %d times, want exactly 4 (summary + classify + subcategories + in-depth)", completer.calls)
	}
}

// TestInboxVideoOnAKeepReadsChannelIsIndexed is what the channel setting buys.
// The same video on an opted-in channel is chunked and embedded as well as
// summarized and categorized, so it is findable in Search — and key points
// remain deferred.
func TestInboxVideoOnAKeepReadsChannelIsIndexed(t *testing.T) {
	h := newWorkerHarness(t)
	rel := writeInboxCaption(t, h, "inbox-keep")

	if err := h.videos.Upsert(videos.Video{ID: "inbox-keep", URL: "https://youtu.be/inbox-keep"}); err != nil {
		t.Fatalf("upsert: %v", err)
	}
	seedTranscript(t, h, "inbox-keep", rel)
	if err := h.videos.SetStatus("inbox-keep", videos.StatusNew, ""); err != nil {
		t.Fatalf("set status: %v", err)
	}
	seedChannel(t, h, "UCkeep", "inbox-keep", true)
	if _, err := h.jobs.Enqueue("inbox-keep"); err != nil {
		t.Fatalf("enqueue: %v", err)
	}

	completer := &countingCompleter{reply: "A summary of the video."}
	embedder := &countingEmbedder{dim: 1536}
	w := NewWorker(WorkerDeps{
		Jobs: h.jobs, Videos: h.videos, Rag: h.rag,
		Summarizer: New(completer), Embedder: embedder,
		EmbedModel: "test-model", EmbedDim: 1536})
	if _, err := w.processOne(t.Context()); err != nil {
		t.Fatalf("processOne: %v", err)
	}

	v, err := h.videos.Get("inbox-keep")
	if err != nil || v == nil {
		t.Fatalf("get: %v", err)
	}
	if v.SummaryStatus != videos.SummaryDone {
		t.Fatalf("summary_status = %q, want done", v.SummaryStatus)
	}
	if v.EmbedModel == "" {
		t.Fatal("expected the read to be embedded on a keep_reads channel")
	}
	if indexed, herr := h.rag.HasChunks(t.Context(), "inbox-keep"); herr != nil || !indexed {
		t.Fatalf("no chunks written: indexed=%v (err %v)", indexed, herr)
	}
	if embedder.calls == 0 {
		t.Fatal("embedder never called")
	}
	// Categorized like every inbox read; key points stay deferred: keeping the
	// reading is not the same as treating the video as one the library holds.
	if v.Category != "ai" {
		t.Fatalf("category = %q, want ai", v.Category)
	}
	if v.KeyPoints != "" && v.KeyPoints != "[]" {
		t.Fatalf("key_points = %q, want them still deferred", v.KeyPoints)
	}
	if completer.calls != 4 {
		t.Fatalf("completer called %d times, want exactly 4 (summary + classify + subcategories + in-depth)", completer.calls)
	}
}

// An inbox read's summary is done before its index is written: an embedder
// outage retries the job and leaves the summary the card shows alone.
func TestInboxRead_embedFailureKeepsTheSummary(t *testing.T) {
	h := newWorkerHarness(t)
	if err := h.videos.Upsert(videos.Video{ID: "i1", URL: "u"}); err != nil {
		t.Fatal(err)
	}
	seedTranscript(t, h, "i1", writeInboxCaption(t, h, "i1"))
	seedChannel(t, h, "UC1", "i1", true)
	if _, err := h.jobs.Enqueue("i1"); err != nil {
		t.Fatal(err)
	}
	log, logs := faulttest.Capture()
	w := NewWorker(WorkerDeps{
		Jobs: h.jobs, Videos: h.videos, Channels: channels.New(h.db), Rag: h.rag,
		Summarizer: New(stepFaults{}), Embedder: failingEmbedder{},
		EmbedModel: "test-model", EmbedDim: 1536, Logger: log,
	})

	if _, err := w.processOne(t.Context()); err == nil {
		t.Fatal("processOne: no error, want the embed failure")
	}

	logs.Want(t, "step failed", "step", "embedding", "video_id", "i1")
	if got := h.read(t, `SELECT summary_status FROM videos`); got != videos.SummaryDone {
		t.Errorf("summary_status = %q, want done", got)
	}
	if got := h.read(t, `SELECT state FROM summary_jobs`); got != "pending" {
		t.Errorf("job = %q, want it pending for a retry", got)
	}
}

// TestDownloadingAnInboxVideoSkipsTheSummaryAndRunsTheRest is the other half of
// the promise, and the reason the feature is worth building: deciding to
// download must not pay for the expensive call a second time.
//
// It reproduces the real handover — the download repoints subtitle_path out of
// .summaries/ and into the media directory, and a fresh summary job is queued —
// then asserts the second pass spends nothing on prose or category and
// everything on the steps the inbox pass deferred.
func TestDownloadingAnInboxVideoSkipsTheSummaryAndRunsTheRest(t *testing.T) {
	h := newWorkerHarness(t)
	inboxRel := writeInboxCaption(t, h, "inbox2")

	if err := h.videos.Upsert(videos.Video{ID: "inbox2", URL: "https://youtu.be/inbox2"}); err != nil {
		t.Fatalf("upsert: %v", err)
	}
	seedTranscript(t, h, "inbox2", inboxRel)
	if err := h.videos.SetStatus("inbox2", videos.StatusNew, ""); err != nil {
		t.Fatalf("set status: %v", err)
	}
	if _, err := h.jobs.Enqueue("inbox2"); err != nil {
		t.Fatalf("enqueue: %v", err)
	}

	completer := &countingCompleter{reply: "A summary of the video."}
	embedder := &countingEmbedder{dim: 1536}
	w := NewWorker(WorkerDeps{
		Jobs: h.jobs, Videos: h.videos, Rag: h.rag,
		Summarizer: New(completer), Embedder: embedder,
		EmbedModel: "test-model", EmbedDim: 1536})
	if _, err := w.processOne(t.Context()); err != nil {
		t.Fatalf("inbox pass: %v", err)
	}
	afterInbox := completer.calls

	// The download: captions now live with the media, and the status says so.
	downloadedRel := filepath.Join("UC123", "inbox2", "inbox2.en.vtt")
	writeVTT(t, filepath.Join(h.mediaDir, downloadedRel))
	seedTranscript(t, h, "inbox2", downloadedRel)
	if err := h.videos.SetStatus("inbox2", videos.StatusDownloaded, ""); err != nil {
		t.Fatalf("set status: %v", err)
	}
	if _, err := h.jobs.Enqueue("inbox2"); err != nil {
		t.Fatalf("enqueue: %v", err)
	}

	completer.reply = `{"key_points":[{"ts":0,"text":"a point"}]}`
	if _, err := w.processOne(t.Context()); err != nil {
		t.Fatalf("post-download pass: %v", err)
	}

	v, err := h.videos.Get("inbox2")
	if err != nil || v == nil {
		t.Fatalf("get: %v", err)
	}
	if v.Summary != "A summary of the video." {
		t.Fatalf("summary = %q, want the one written from the inbox read", v.Summary)
	}
	if v.EmbedModel == "" {
		t.Fatal("expected the deferred embedding step to have run after download")
	}
	if v.KeyPoints == "" || v.KeyPoints == "[]" {
		t.Fatalf("key_points = %q, want the deferred step to have run after download", v.KeyPoints)
	}
	// One call in the second pass — key points — and none for the summary or
	// the category the inbox read already paid for.
	if got := completer.calls - afterInbox; got != 1 {
		t.Fatalf("second pass made %d LLM calls, want 1 (key points only)", got)
	}
}

// TestOrdinaryNewVideoIsNotTreatedAsAnInboxRead guards the trap that 'new' is
// the videos.status column DEFAULT, and the state a CANCELLED download is
// returned to. A row that merely happens to be 'new' — with a transcript from a
// real download — must get the full pipeline, or cancelling a download would
// quietly cost that video its category, embeddings and key points forever.
func TestOrdinaryNewVideoIsNotTreatedAsAnInboxRead(t *testing.T) {
	h := newWorkerHarness(t)
	rel := filepath.Join("UC123", "v-cancelled", "v-cancelled.en.vtt")
	writeVTT(t, filepath.Join(h.mediaDir, rel))

	if err := h.videos.Upsert(videos.Video{ID: "v-cancelled", URL: "https://youtu.be/v-cancelled"}); err != nil {
		t.Fatalf("upsert: %v", err)
	}
	seedTranscript(t, h, "v-cancelled", rel)
	// Exactly what download.Worker.settleCanceled leaves behind.
	if err := h.videos.SetStatus("v-cancelled", videos.StatusNew, ""); err != nil {
		t.Fatalf("set status: %v", err)
	}
	if _, err := h.jobs.Enqueue("v-cancelled"); err != nil {
		t.Fatalf("enqueue: %v", err)
	}

	completer := &countingCompleter{reply: `{"key_points":[{"ts":0,"text":"a point"}]}`}
	embedder := &countingEmbedder{dim: 1536}
	w := NewWorker(WorkerDeps{
		Jobs: h.jobs, Videos: h.videos, Rag: h.rag,
		Summarizer: New(completer), Embedder: embedder,
		EmbedModel: "test-model", EmbedDim: 1536})
	if _, err := w.processOne(t.Context()); err != nil {
		t.Fatalf("processOne: %v", err)
	}

	v, err := h.videos.Get("v-cancelled")
	if err != nil || v == nil {
		t.Fatalf("get: %v", err)
	}
	if v.EmbedModel == "" {
		t.Fatal("a 'new' video whose transcript came from a download must still be embedded")
	}
	if v.KeyPoints == "" || v.KeyPoints == "[]" {
		t.Fatalf("key_points = %q; a 'new' video whose transcript came from a download must still get them", v.KeyPoints)
	}
}
