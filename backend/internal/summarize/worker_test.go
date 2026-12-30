package summarize

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/trick77/peeq/internal/activity"
	"github.com/trick77/peeq/internal/llm"
	"github.com/trick77/peeq/internal/rag"
	"github.com/trick77/peeq/internal/store"
	"github.com/trick77/peeq/internal/summaryjobs"
	"github.com/trick77/peeq/internal/videos"
	"github.com/trick77/toolkit/llmwire/llmwiretest"
)

// failCompleter fails the test if it is ever called: used to prove that the
// no_transcript short-circuit and the classification never ask the chat model.
type failCompleter struct{ t *testing.T }

func (f failCompleter) Complete(_ context.Context, _ []llm.Message) (string, error) {
	f.t.Fatal("Completer.Complete should not be called here")
	return "", nil
}

// failEmbedder fails the test if it is ever called: used to prove the
// no_transcript short-circuit never reaches the Embedder.
type failEmbedder struct{ t *testing.T }

func (f failEmbedder) EmbedBatched(_ context.Context, _ []string) ([][]float32, error) {
	f.t.Fatal("Embedder.Embed should not be called for a no-transcript video")
	return nil, nil
}

// fakeWorkerCompleter dispatches canned replies by prompt content.
type fakeWorkerCompleter struct{}

func (fakeWorkerCompleter) Complete(_ context.Context, m []llm.Message) (string, error) {
	if len(m) > 0 {
		sys := promptText(m)
		if strings.Contains(sys, "cohesive summary") {
			return "Overall prose summary.", nil
		}
		if strings.Contains(sys, "JSON") {
			return `{"chapters":[{"ts":0,"title":"Opening"},{"ts":2,"title":"Testing"}],` +
				`"key_points":[{"ts":0,"text":"a point"}]}`, nil
		}
	}
	return "chunk summary", nil
}

// failingEmbedder always errors.
type failingEmbedder struct{}

func (failingEmbedder) EmbedBatched(_ context.Context, _ []string) ([][]float32, error) {
	return nil, errors.New("boom")
}

// fakeWorkerEmbedder returns a dim-length vector per input.
type fakeWorkerEmbedder struct{ dim int }

func (f fakeWorkerEmbedder) EmbedBatched(_ context.Context, inputs []string) ([][]float32, error) {
	out := make([][]float32, len(inputs))
	for i := range inputs {
		v := make([]float32, f.dim)
		v[0] = 1
		out[i] = v
	}
	return out, nil
}

// countingEmbedder records how many times Embed is called, to prove a resumed
// job does not re-embed, and how often each text was sent.
type countingEmbedder struct {
	dim   int
	calls int
	sent  map[string]int
}

func (c *countingEmbedder) EmbedBatched(_ context.Context, inputs []string) ([][]float32, error) {
	c.calls++
	if c.sent == nil {
		c.sent = map[string]int{}
	}
	for _, in := range inputs {
		c.sent[in]++
	}
	out := make([][]float32, len(inputs))
	for i := range inputs {
		v := make([]float32, c.dim)
		v[0] = 1
		out[i] = v
	}
	return out, nil
}

// fakeActivityRecorder captures the events failJob records.
type fakeActivityRecorder struct{ events []activity.Event }

func (f *fakeActivityRecorder) Record(e activity.Event) { f.events = append(f.events, e) }

// keyPointsFailCompleter answers the summary but fails the key-points
// call while kpFail > 0 (a negative value fails forever).
type keyPointsFailCompleter struct{ kpFail, kpCalls int }

func (c *keyPointsFailCompleter) Complete(ctx context.Context, m []llm.Message) (string, error) {
	sys := promptText(m)
	if !strings.Contains(sys, "cohesive summary") && strings.Contains(sys, "JSON") {
		c.kpCalls++
		if c.kpFail != 0 {
			c.kpFail--
			return "", errors.New("keypoints timeout")
		}
	}
	return fakeWorkerCompleter{}.Complete(ctx, m)
}

type workerHarness struct {
	db       *sql.DB
	videos   *videos.Store
	jobs     *summaryjobs.Store
	rag      *rag.Store
	decider  *fakeDecider
	mediaDir string
}

func newWorkerHarness(t *testing.T) *workerHarness {
	t.Helper()
	db, err := store.Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatalf("open db: %v", err)
	}
	if err := store.Migrate(t.Context(), db); err != nil {
		t.Fatalf("migrate: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })

	return &workerHarness{
		db:     db,
		videos: videos.New(db),
		// No backoff ladder: these tests drive attempt 2 straight after attempt 1
		// and assert on what the retry does, not on how long it waits.
		jobs:     summaryjobs.NewWithBackoff(db, nil),
		rag:      rag.NewStore(db),
		decider:  newFakeDecider(t),
		mediaDir: t.TempDir()}
}

// summarizer is c for the prose and the harness's decider for the labels.
func (h *workerHarness) summarizer(c Completer) *Summarizer { return New(c, WithDecider(h.decider)) }

func newTestWorker(h *workerHarness, c Completer, e Embedder) *Worker {
	return NewWorker(WorkerDeps{
		Jobs: h.jobs, Videos: h.videos, Rag: h.rag,
		Summarizer: h.summarizer(c), Embedder: e,
		EmbedModel: "test-model", EmbedDim: 1536})
}

func chunkKindCounts(t *testing.T, h *workerHarness, videoID string) map[string]int {
	t.Helper()
	rows, err := h.db.Query(`SELECT kind, COUNT(*) FROM transcript_chunks WHERE video_id=? GROUP BY kind`, videoID)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	out := map[string]int{}
	for rows.Next() {
		var k string
		var n int
		if err := rows.Scan(&k, &n); err != nil {
			t.Fatal(err)
		}
		out[k] = n
	}
	return out
}

func TestWorkerNoTranscriptShortCircuits(t *testing.T) {
	h := newWorkerHarness(t)
	if err := h.videos.Upsert(videos.Video{ID: "v1", URL: "https://youtu.be/v1"}); err != nil {
		t.Fatalf("upsert video: %v", err)
	}
	jobID, err := h.jobs.Enqueue("v1")
	if err != nil {
		t.Fatalf("enqueue: %v", err)
	}

	did, err := newTestWorker(h, failCompleter{t: t}, failEmbedder{t: t}).processOne(t.Context())
	if err != nil || !did {
		t.Fatalf("processOne did=%v err=%v", did, err)
	}
	v, _ := h.videos.Get("v1")
	if v.SummaryStatus != "no_transcript" {
		t.Fatalf("summary_status = %q, want no_transcript", v.SummaryStatus)
	}
	var state string
	if err := h.db.QueryRow(`SELECT state FROM summary_jobs WHERE id = ?`, jobID).Scan(&state); err != nil || state != "done" {
		t.Fatalf("job state = %q (err %v), want done", state, err)
	}
}

// The happy path: summary, category, transcript/summary/chapter chunks at the
// current recipe rev, and the phase events the Player follows. Embedding runs
// after the summary is done, so it must emit done, never running: Player.tsx
// would otherwise swap the summary for the spinner until embedding finished.
func TestWorkerHappyPathPersistsSummaryAndChunks(t *testing.T) {
	h := newWorkerHarness(t)
	seedVideo(t, h, "v2")

	var events []string
	w := NewWorker(WorkerDeps{
		Jobs: h.jobs, Videos: h.videos, Rag: h.rag,
		Summarizer: h.summarizer(fakeWorkerCompleter{}), Embedder: fakeWorkerEmbedder{dim: 1536},
		EmbedModel: "test-model", EmbedDim: 1536,
		OnPhase: func(id, status, phase string) { events = append(events, id+":"+status+":"+phase) }})
	did, err := w.processOne(t.Context())
	if err != nil || !did {
		t.Fatalf("processOne did=%v err=%v", did, err)
	}

	v, _ := h.videos.Get("v2")
	if v.SummaryStatus != "done" || v.Summary == "" {
		t.Fatalf("summary_status=%q summary=%q, want done with text", v.SummaryStatus, v.Summary)
	}
	if v.Category != "ai" {
		t.Fatalf("category = %q, want ai", v.Category)
	}
	if v.EmbedRev != rag.ChunkRecipeRev {
		t.Errorf("embed_rev = %d, want %d", v.EmbedRev, rag.ChunkRecipeRev)
	}
	kinds := chunkKindCounts(t, h, "v2")
	if kinds[rag.KindTranscript] == 0 || kinds[rag.KindSummary] != 1 || kinds[rag.KindChapter] == 0 {
		t.Fatalf("chunk kinds = %v, want transcript, one summary and chapter chunks", kinds)
	}
	var start int
	if err := h.db.QueryRow(`SELECT start_seconds FROM transcript_chunks WHERE video_id='v2' AND kind='summary'`).Scan(&start); err != nil || start != 0 {
		t.Errorf("summary chunk start_seconds = %d (err %v), want 0", start, err)
	}

	joined := strings.Join(events, " ")
	for _, want := range []string{"v2:running:", "v2:done:keypoints", "v2:done:embedding"} {
		if !strings.Contains(joined, want) {
			t.Errorf("no %q event: %v", want, events)
		}
	}
	if strings.Contains(joined, "v2:running:embedding") {
		t.Errorf("embedding emitted running after the summary was done: %v", events)
	}
	if events[len(events)-1] != "v2:done:" {
		t.Errorf("last event = %q, want the terminal done with no phase", events[len(events)-1])
	}
}

// A decision that did not answer is logged, not fatal, and leaves nothing
// behind: the job finishes done, the video stays in the sweep's backlog, and
// the sweep of a later process labels it.
func TestUnusableDecisionsLeaveTheVideoForTheSweep(t *testing.T) {
	for name, breakIt := range unusable {
		for _, step := range []struct{ question, category string }{
			{"category", videos.UncategorizedCategory},
			{"ai/models", "ai"},
		} {
			t.Run(name+"/"+step.question, func(t *testing.T) {
				h := newWorkerHarness(t)
				seedVideo(t, h, "v7")
				if step.category != videos.UncategorizedCategory {
					h.exec(t, `UPDATE videos SET category = 'ai'`)
				}
				breakIt(h.decider.srv, step.question)
				w := newTestWorker(h, fakeWorkerCompleter{}, fakeWorkerEmbedder{dim: 1536})
				if !mustProcess(t, w) {
					t.Fatal("no job processed")
				}
				// The idle turns of the same process try and park it.
				for i := 0; i < 5 && mustProcess(t, w); i++ {
				}
				v, _ := h.videos.Get("v7")
				if v.SummaryStatus != "done" || v.Category != step.category {
					t.Fatalf("status=%q category=%q, want done + %s", v.SummaryStatus, v.Category, step.category)
				}
				if got := h.read(t, `SELECT COUNT(*) FROM video_subcategory_state`); got != "0" {
					t.Fatal("subcategories recorded as answered")
				}

				h.decider.srv.SetError(0, "")
				h.decider.srv.SetAnswer("category", llmwiretest.Choose("ai", 0.9))
				setSubcategories(h.decider.srv, map[string]float64{"ai/models": 0.9})
				next := newTestWorker(h, fakeWorkerCompleter{}, fakeWorkerEmbedder{dim: 1536})
				for i := 0; i < 5 && mustProcess(t, next); i++ {
				}
				if got := h.read(t, `SELECT category || ' ' || (SELECT group_concat(subcategory) FROM video_subcategories) FROM videos`); got != "ai ai/models" {
					t.Fatalf("labels after the sweep = %q", got)
				}
			})
		}
	}
}

// failJob must surface a non-nil error (Run only logs when err != nil) while
// the finished summary stays 'done' and the video reads as not indexed.
func TestProcessOneReturnsErrorOnEmbedFailure(t *testing.T) {
	h := newWorkerHarness(t)
	seedVideo(t, h, "v4")

	did, err := newTestWorker(h, fakeWorkerCompleter{}, failingEmbedder{}).processOne(t.Context())
	if !did || err == nil {
		t.Fatalf("did=%v err=%v, want true + non-nil so Run logs the failure", did, err)
	}
	v, _ := h.videos.Get("v4")
	if v.SummaryStatus != "done" || v.Summary == "" {
		t.Errorf("status=%q summary=%q, want the summary kept as done", v.SummaryStatus, v.Summary)
	}
	if v.Indexed() {
		t.Error("Indexed() = true after the embedding failed")
	}
}

// A terminally failed job writes exactly one Activity row, a requeued one none.
// A job dying at key points or embedding leaves summary_status='done' behind,
// so this row is the only trace outside the log.
func TestTerminalFailureRecordsExactlyOneActivityRow(t *testing.T) {
	cases := []struct {
		name      string
		completer Completer
		summary   string
	}{
		{"keypoints", keypointsErrCompleter{}, "keypoints failed"},
		{"embedding", fakeWorkerCompleter{}, "embedding failed"},
	}
	run := func(t *testing.T, id string, maxAttempts int, c Completer) *fakeActivityRecorder {
		h := newWorkerHarness(t)
		seedVideo(t, h, id)
		if _, err := h.db.Exec(`UPDATE summary_jobs SET max_attempts = ? WHERE video_id = ?`, maxAttempts, id); err != nil {
			t.Fatalf("set max_attempts: %v", err)
		}
		rec := &fakeActivityRecorder{}
		w := NewWorker(WorkerDeps{
			Jobs: h.jobs, Videos: h.videos, Rag: h.rag,
			Summarizer: h.summarizer(c), Embedder: failingEmbedder{},
			EmbedModel: "test-model", EmbedDim: 1536, Activity: rec})
		if _, err := w.processOne(t.Context()); err == nil {
			t.Fatal("processOne err = nil, want the seeded failure")
		}
		return rec
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			rec := run(t, "term-"+tc.name, 1, tc.completer)
			if len(rec.events) != 1 {
				t.Fatalf("recorded %d rows, want 1: %+v", len(rec.events), rec.events)
			}
			e := rec.events[0]
			if e.Kind != activity.KindSummary || e.Outcome != activity.OutcomeWarn ||
				e.SubjectID != "term-"+tc.name || e.Summary != tc.summary || e.Detail == "" {
				t.Fatalf("event = %+v, want summary/warn %q with detail", e, tc.summary)
			}
			if rec := run(t, "retry-"+tc.name, 3, tc.completer); len(rec.events) != 0 {
				t.Fatalf("recorded %d rows on a retry, want 0", len(rec.events))
			}
		})
	}
}

// rag.Chunk overlaps chunks, so non-first chunks start mid-cue; the old prefix
// match silently put start_seconds at 0 for most chunks.
func TestWorkerChunkTimestampsAreExactAndMonotonic(t *testing.T) {
	h := newWorkerHarness(t)
	relPath := "v3/captions.en.vtt"
	full := filepath.Join(h.mediaDir, relPath)
	if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	var vtt strings.Builder
	vtt.WriteString("WEBVTT\n\n")
	for _, s := range []int{0, 30, 90, 150} {
		fmt.Fprintf(&vtt, "00:%02d:%02d.000 --> 00:%02d:%02d.000\n", s/60, s%60, (s+2)/60, (s+2)%60)
		for i := range 200 {
			fmt.Fprintf(&vtt, "w%ds%d ", s, i)
		}
		vtt.WriteString("\n\n")
	}
	if err := os.WriteFile(full, []byte(vtt.String()), 0o644); err != nil {
		t.Fatalf("write vtt: %v", err)
	}
	if err := h.videos.Upsert(videos.Video{ID: "v3", URL: "https://youtu.be/v3"}); err != nil {
		t.Fatalf("upsert video: %v", err)
	}
	seedTranscript(t, h, "v3", relPath)
	if _, err := h.jobs.Enqueue("v3"); err != nil {
		t.Fatalf("enqueue: %v", err)
	}
	if _, err := newTestWorker(h, fakeWorkerCompleter{}, fakeWorkerEmbedder{dim: 1536}).processOne(t.Context()); err != nil {
		t.Fatalf("processOne: %v", err)
	}

	rows, err := h.db.Query(`SELECT start_seconds FROM transcript_chunks WHERE video_id = 'v3' AND kind = 'transcript' ORDER BY ordinal`)
	if err != nil {
		t.Fatalf("query chunks: %v", err)
	}
	defer rows.Close()
	var starts []int
	for rows.Next() {
		var s int
		if err := rows.Scan(&s); err != nil {
			t.Fatalf("scan: %v", err)
		}
		starts = append(starts, s)
	}
	if len(starts) < 2 || starts[0] != 0 {
		t.Fatalf("starts = %v, want several chunks starting at 0", starts)
	}
	anyNonZero := false
	for i, s := range starts {
		if i > 0 && s < starts[i-1] {
			t.Fatalf("start_seconds not non-decreasing: %v", starts)
		}
		anyNonZero = anyNonZero || s > 0
	}
	if !anyNonZero {
		t.Fatalf("all chunks start at 0 (prefix-match bug regressed): %v", starts)
	}
}

// A key-points timeout must not discard the summary or embeddings or regress
// the status, classify must not sit behind it, and the retry re-runs only key
// points plus a reindex that embeds only the new chapter text.
func TestWorkerResumable_keyPointsFailureKeepsSummaryAndRetriesOnlyKeyPoints(t *testing.T) {
	h := newWorkerHarness(t)
	seedVideo(t, h, "v3")
	completer := &keyPointsFailCompleter{kpFail: 1}
	embedder := &countingEmbedder{dim: 1536}
	w := newTestWorker(h, completer, embedder)

	if _, err := w.processOne(t.Context()); err == nil {
		t.Fatal("expected the key-points failure to surface")
	}
	v, _ := h.videos.Get("v3")
	if v.Summary == "" || v.EmbedModel == "" || v.SummaryStatus != "done" || v.Category != "ai" {
		t.Fatalf("after attempt 1: summary=%q embed_model=%q status=%q category=%q; want all kept",
			v.Summary, v.EmbedModel, v.SummaryStatus, v.Category)
	}
	var state string
	if err := h.db.QueryRow(`SELECT state FROM summary_jobs WHERE video_id = 'v3'`).Scan(&state); err != nil || state != "pending" {
		t.Fatalf("job state = %q (err %v), want pending", state, err)
	}

	if _, err := w.processOne(t.Context()); err != nil {
		t.Fatalf("processOne retry: %v", err)
	}
	v, _ = h.videos.Get("v3")
	if !strings.Contains(v.KeyPoints, "a point") {
		t.Errorf("key points not set on retry: %q", v.KeyPoints)
	}
	for text, n := range embedder.sent {
		if n > 1 {
			t.Errorf("text embedded %d times across the two attempts: %.40q", n, text)
		}
	}
	if v.EmbedRev != rag.ChunkRecipeRev {
		t.Errorf("embed_rev = %d, want %d", v.EmbedRev, rag.ChunkRecipeRev)
	}
	if kinds := chunkKindCounts(t, h, "v3"); kinds[rag.KindChapter] == 0 {
		t.Errorf("retry did not index the chapters: %v", kinds)
	}
	if completer.kpCalls != 2 {
		t.Errorf("key-points calls = %d, want 2", completer.kpCalls)
	}
	if err := h.db.QueryRow(`SELECT state FROM summary_jobs WHERE video_id = 'v3'`).Scan(&state); err != nil || state != "done" {
		t.Errorf("job state after retry = %q (err %v), want done", state, err)
	}
}

// Reprocess wipes the summary and clears embed_rev but keeps the chunks. A
// key-points failure must still re-index via the fallback, or the old summary
// stays served by search.
func TestFallbackReindexesAReprocessedVideoWithStaleRev(t *testing.T) {
	h := newWorkerHarness(t)
	seedVideo(t, h, "vr1")
	if err := h.rag.ReplaceVideoChunks(t.Context(), "vr1",
		rag.IndexMeta{Model: "test-model", Dim: 1536, Rev: rag.ChunkRecipeRev},
		[]rag.ChunkRow{{Ordinal: 0, Text: "the OLD summary", Kind: rag.KindSummary}},
		[][]float32{make([]float32, 1536)}); err != nil {
		t.Fatal(err)
	}
	if _, err := h.db.Exec(`UPDATE videos SET embed_rev = 0 WHERE id = 'vr1'`); err != nil {
		t.Fatal(err)
	}

	if _, err := newTestWorker(h, &keyPointsFailCompleter{kpFail: -1}, fakeWorkerEmbedder{dim: 1536}).processOne(t.Context()); err == nil {
		t.Fatal("expected the key-points failure to be reported")
	}
	var stale int
	if err := h.db.QueryRow(`SELECT COUNT(*) FROM transcript_chunks WHERE video_id='vr1' AND text='the OLD summary'`).Scan(&stale); err != nil {
		t.Fatal(err)
	}
	if stale != 0 {
		t.Error("the wiped summary is still indexed and would still be served by search")
	}
	kinds := chunkKindCounts(t, h, "vr1")
	if kinds[rag.KindTranscript] == 0 || kinds[rag.KindChapter] != 0 {
		t.Errorf("chunk kinds = %v, want transcript chunks and no invented chapters", kinds)
	}
}

// A process killed between marking a video downloaded and enqueueing its
// summary leaves no job; Run's boot sweep must adopt it.
func TestWorkerRunBackfillsDownloadedVideosWithNoJob(t *testing.T) {
	h := newWorkerHarness(t)
	if err := h.videos.Upsert(videos.Video{ID: "v1", URL: "https://youtu.be/v1"}); err != nil {
		t.Fatalf("upsert video: %v", err)
	}
	if _, err := h.db.Exec(`UPDATE videos SET status='downloaded' WHERE id='v1'`); err != nil {
		t.Fatalf("mark downloaded: %v", err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel() // Run does its boot sweep, then returns before claiming anything.
	newTestWorker(h, failCompleter{t: t}, failEmbedder{t: t}).Run(ctx)

	var state string
	if err := h.db.QueryRow(`SELECT state FROM summary_jobs WHERE video_id='v1'`).Scan(&state); err != nil || state != "pending" {
		t.Fatalf("backfilled job state=%q (err %v), want pending", state, err)
	}
}

// With the queue empty the worker classifies an uncategorized backlog video,
// then its subcategories, then reports did=false: true on an empty backlog
// would spin the Run loop past its poll interval.
func TestProcessOneIdleSweepClassifiesBacklog(t *testing.T) {
	h := newWorkerHarness(t)
	if err := h.videos.Upsert(videos.Video{ID: "v-backlog", URL: "https://youtu.be/v-backlog", Title: "A video"}); err != nil {
		t.Fatalf("upsert: %v", err)
	}
	if _, err := h.db.Exec(`UPDATE videos SET status='downloaded' WHERE id='v-backlog'`); err != nil {
		t.Fatalf("mark downloaded: %v", err)
	}
	if err := h.videos.SetSummaryText("v-backlog", "Overall prose summary."); err != nil {
		t.Fatalf("set summary: %v", err)
	}
	w := newTestWorker(h, fakeWorkerCompleter{}, fakeWorkerEmbedder{dim: 1536})

	if did, err := w.processOne(t.Context()); err != nil || !did {
		t.Fatalf("classify turn: did=%v err=%v", did, err)
	}
	if v, _ := h.videos.Get("v-backlog"); v.Category != "ai" {
		t.Fatalf("category = %q, want ai", v.Category)
	}
	if did, err := w.processOne(t.Context()); err != nil || !did {
		t.Fatalf("subcategory turn: did=%v err=%v", did, err)
	}
	if did, err := w.processOne(t.Context()); err != nil || did {
		t.Fatalf("drained turn: did=%v err=%v, want false", did, err)
	}
}

// The worker reads the row before the slow summary call; a category the user
// picks meanwhile must survive the classify write.
func TestClassifyDoesNotOverwriteAPickMadeDuringTheJob(t *testing.T) {
	h := newWorkerHarness(t)
	seedVideo(t, h, "v8")
	c := completerFunc(func(ctx context.Context, m []llm.Message) (string, error) {
		if strings.Contains(promptText(m), "cohesive summary") {
			if err := h.videos.SetCategory("v8", "gaming"); err != nil {
				t.Errorf("simulate manual pick: %v", err)
			}
		}
		return fakeWorkerCompleter{}.Complete(ctx, m)
	})
	if _, err := newTestWorker(h, c, fakeWorkerEmbedder{dim: 1536}).processOne(t.Context()); err != nil {
		t.Fatalf("processOne: %v", err)
	}
	if v, _ := h.videos.Get("v8"); v.Category != "gaming" {
		t.Fatalf("category = %q, want gaming: the classifier overwrote a manual pick", v.Category)
	}
}

// A music video's [Music] captions once got an invented summary that was also
// embedded. Re-analysis settles it as no_transcript without an LLM call and
// takes the old chunks with it, even though handleReprocess already blanked
// the row the worker reads.
func TestWorkerMusicOnlyTranscriptDiscardsStaleAnalysis(t *testing.T) {
	h := newWorkerHarness(t)
	relPath := "v9/captions.en.vtt"
	full := filepath.Join(h.mediaDir, relPath)
	if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	var b strings.Builder
	b.WriteString("WEBVTT\n\n")
	frags := []string{
		"[Music] I play games with", "[Music] you yeah", "[Music] I'm give a",
		"[Music] back I give it", "[Music]", "[Music] you scar", "[Music] I get my",
		"[Music] [Applause]", "[Music] back", "[Music] oh"}
	for i, f := range frags {
		fmt.Fprintf(&b, "00:00:%02d.000 --> 00:00:%02d.000\n%s\n\n", i*3, i*3+3, f)
	}
	if err := os.WriteFile(full, []byte(b.String()), 0o644); err != nil {
		t.Fatalf("write vtt: %v", err)
	}
	if err := h.videos.Upsert(videos.Video{ID: "v9", URL: "https://youtu.be/v9", DurationSeconds: 200}); err != nil {
		t.Fatalf("upsert video: %v", err)
	}
	seedTranscript(t, h, "v9", relPath)
	if err := h.videos.SetSummary("v9", "A thoughtful essay on trust.",
		`[{"ts":0,"title":"Intro","source":"mimo"}]`, `[{"ts":5,"text":"Invented."}]`); err != nil {
		t.Fatalf("seed summary: %v", err)
	}
	if err := h.rag.ReplaceVideoChunks(t.Context(), "v9", rag.IndexMeta{Model: "test-model", Dim: 1536, Rev: rag.ChunkRecipeRev},
		[]rag.ChunkRow{{Ordinal: 0, Text: "A thoughtful essay on trust.", Kind: "summary"}},
		[][]float32{make([]float32, 1536)}); err != nil {
		t.Fatalf("seed chunks: %v", err)
	}
	// What handleReprocess does: wipe the row, leave the chunks to the worker.
	if err := h.videos.ClearSummary("v9"); err != nil {
		t.Fatalf("clear summary: %v", err)
	}
	if err := h.videos.SetSummaryStatus("v9", "pending", ""); err != nil {
		t.Fatalf("reset status: %v", err)
	}
	if _, err := h.jobs.Enqueue("v9"); err != nil {
		t.Fatalf("enqueue: %v", err)
	}

	if _, err := newTestWorker(h, failCompleter{t: t}, failEmbedder{t: t}).processOne(t.Context()); err != nil {
		t.Fatalf("processOne: %v", err)
	}
	v, _ := h.videos.Get("v9")
	if v.SummaryStatus != "no_transcript" || v.Summary != "" || v.Chapters != "" || v.KeyPoints != "" {
		t.Fatalf("status=%q summary=%q chapters=%q key_points=%q, want no_transcript and cleared",
			v.SummaryStatus, v.Summary, v.Chapters, v.KeyPoints)
	}
	if kinds := chunkKindCounts(t, h, "v9"); len(kinds) != 0 {
		t.Fatalf("stale chunks left: %v", kinds)
	}
}

// Tombstone() blanks the transcript, so a retention-swept video takes the "no
// subtitle" path; that path must keep the summary it was archived with.
func TestWorkerNoSubtitleFileKeepsTheStoredSummary(t *testing.T) {
	h := newWorkerHarness(t)
	if err := h.videos.Upsert(videos.Video{ID: "v10", URL: "https://youtu.be/v10"}); err != nil {
		t.Fatalf("upsert video: %v", err)
	}
	if err := h.videos.SetSummary("v10", "The archived summary.", "", ""); err != nil {
		t.Fatalf("seed summary: %v", err)
	}
	if _, err := h.jobs.Enqueue("v10"); err != nil {
		t.Fatalf("enqueue: %v", err)
	}
	if _, err := newTestWorker(h, failCompleter{t: t}, failEmbedder{t: t}).processOne(t.Context()); err != nil {
		t.Fatalf("processOne: %v", err)
	}
	if v, _ := h.videos.Get("v10"); v.Summary != "The archived summary." {
		t.Fatalf("summary = %q, want the archived summary kept", v.Summary)
	}
}

// sponsorSpyCompleter records every prompt and answers key points with a
// chapter and a point inside the sponsor read.
type sponsorSpyCompleter struct{ seen *[]string }

func (c sponsorSpyCompleter) Complete(ctx context.Context, m []llm.Message) (string, error) {
	for _, msg := range m {
		*c.seen = append(*c.seen, msg.Content)
	}
	if sys := promptText(m); !strings.Contains(sys, "cohesive summary") && strings.Contains(sys, "JSON") {
		return `{"chapters":[{"ts":8,"title":"The sponsor offer"},{"ts":20,"title":"Real topic"}],` +
			`"key_points":[{"ts":8,"text":"use code PEEQ"},{"ts":20,"text":"a real point"}]}`, nil
	}
	return fakeWorkerCompleter{}.Complete(ctx, m)
}

// A sponsor read must not reach the summarizer, and anything the model still
// times inside one must not be persisted.
func TestWorkerWithholdsSponsorSegmentsFromTheSummarizer(t *testing.T) {
	h := newWorkerHarness(t)
	relPath := "v9/captions.en.vtt"
	writeVTTText(t, filepath.Join(h.mediaDir, relPath), "WEBVTT\n\n"+
		"00:00:00.000 --> 00:00:04.000\nWelcome back to the channel today.\n\n"+
		"00:00:06.000 --> 00:00:10.000\nThis episode is sponsored by AcmeVPN use code PEEQ.\n\n"+
		"00:00:12.000 --> 00:00:16.000\nAcmeVPN keeps your traffic private and fast.\n\n"+
		"00:00:20.000 --> 00:00:24.000\nAnyway the actual topic is Go worker testing.\n")
	if err := h.videos.Upsert(videos.Video{ID: "v9", URL: "https://youtu.be/v9"}); err != nil {
		t.Fatalf("upsert video: %v", err)
	}
	if err := h.videos.SetSponsorblockSegments("v9", `[{"category":"sponsor","start_time":5,"end_time":18}]`); err != nil {
		t.Fatalf("set segments: %v", err)
	}
	seedTranscript(t, h, "v9", relPath)
	if _, err := h.jobs.Enqueue("v9"); err != nil {
		t.Fatalf("enqueue: %v", err)
	}

	var seen []string
	if _, err := newTestWorker(h, sponsorSpyCompleter{seen: &seen}, fakeWorkerEmbedder{dim: 1536}).processOne(t.Context()); err != nil {
		t.Fatalf("processOne: %v", err)
	}
	prompts := strings.Join(seen, "\n")
	if strings.Contains(prompts, "AcmeVPN") || strings.Contains(prompts, "code PEEQ") {
		t.Error("the sponsor read reached the summarizer")
	}
	if !strings.Contains(prompts, "actual topic is Go worker testing") {
		t.Fatal("real content was stripped too")
	}
	v, _ := h.videos.Get("v9")
	if strings.Contains(v.Chapters, "sponsor offer") || strings.Contains(v.KeyPoints, "code PEEQ") {
		t.Errorf("an artifact inside the sponsor read was persisted: chapters=%s key_points=%s", v.Chapters, v.KeyPoints)
	}
	if !strings.Contains(v.Chapters, "Real topic") || !strings.Contains(v.KeyPoints, "a real point") {
		t.Errorf("artifacts outside the sponsor read were dropped: chapters=%s key_points=%s", v.Chapters, v.KeyPoints)
	}
}

func writeVTTText(t *testing.T, full, vtt string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	if err := os.WriteFile(full, []byte(vtt), 0o644); err != nil {
		t.Fatalf("write vtt: %v", err)
	}
}
