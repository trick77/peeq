package summarize

import (
	"context"
	"testing"
	"time"

	"github.com/trick77/peeq/internal/channels"
	"github.com/trick77/peeq/internal/faulttest"
	"github.com/trick77/peeq/internal/llm"
	"github.com/trick77/peeq/internal/videos"
	"github.com/trick77/ship/kit/waittest"
)

// stepFaults answers every step like inDepthCompleter, except the steps named
// here, which run the given func instead. A func that returns "", nil lets the
// ordinary answer through, so it can change the world during the call.
type stepFaults map[string]func() (string, error)

func (f stepFaults) Complete(ctx context.Context, m []llm.Message) (string, error) {
	if fault := f[llm.CallFrom(ctx).Step]; fault != nil {
		if reply, err := fault(); reply != "" || err != nil {
			return reply, err
		}
	}
	llm.TotalsFrom(ctx).Add(llm.Usage{Requests: 1, Accounted: 1, PromptTokens: 10, TotalTokens: 10})
	return (&inDepthCompleter{}).Complete(ctx, m)
}

func failing() (string, error) { return "", faulttest.Err }

// hookEmbedder runs during on every embed call.
type hookEmbedder struct {
	countingEmbedder
	during func()
}

func (e *hookEmbedder) EmbedBatched(ctx context.Context, in []string) ([][]float32, error) {
	e.during()
	return e.countingEmbedder.EmbedBatched(ctx, in)
}

func newFaultWorker(h *workerHarness, c Completer, during func()) (*Worker, *faulttest.Logs) {
	log, logs := faulttest.Capture()
	if during == nil {
		during = func() {}
	}
	return NewWorker(WorkerDeps{
		Jobs: h.jobs, Videos: h.videos, Channels: channels.New(h.db), Rag: h.rag,
		Summarizer: New(c), Embedder: &hookEmbedder{countingEmbedder{dim: 1536}, during},
		EmbedModel: "test-model", EmbedDim: 1536, Logger: log,
	}), logs
}

func (h *workerHarness) exec(t *testing.T, query string, args ...any) {
	t.Helper()
	if _, err := h.db.Exec(query, args...); err != nil {
		t.Fatalf("%s: %v", query, err)
	}
}

// read returns one value as text.
func (h *workerHarness) read(t *testing.T, query string) string {
	t.Helper()
	var s string
	if err := h.db.QueryRow(query).Scan(&s); err != nil {
		t.Fatalf("%s: %v", query, err)
	}
	return s
}

// Every step beside the summary is best-effort: when one fails, or its result
// cannot be stored, the job still ends done with the summary readable.
func TestProcessOne_bestEffortFailuresKeepTheSummary(t *testing.T) {
	const labels = `SELECT COUNT(*) FROM video_subcategories`
	for name, tc := range map[string]struct {
		arrange func(*testing.T, *workerHarness)
		faults  stepFaults
		msg     string
		lost    string // a query for what the failure cost
		want    string
	}{
		"classify": {faults: stepFaults{"classify": failing}, msg: "classify failed",
			lost: `SELECT category FROM videos`, want: videos.UncategorizedCategory},
		"category": {arrange: func(t *testing.T, h *workerHarness) { faulttest.Block(t, h.db, "UPDATE OF category ON videos") },
			msg: "set category failed", lost: `SELECT category FROM videos`, want: videos.UncategorizedCategory},
		"label state": {arrange: func(t *testing.T, h *workerHarness) {
			h.exec(t, `UPDATE videos SET category = 'ai'`)
			faulttest.Hide(t, h.db, "video_subcategory_state", "video_id")
		}, msg: "read subcategory state failed", lost: labels, want: "0"},
		"labels": {arrange: func(t *testing.T, h *workerHarness) {
			faulttest.Block(t, h.db, "INSERT ON video_subcategory_state")
		}, msg: "set subcategories failed", lost: labels, want: "0"},
		"key points": {faults: stepFaults{"keypoints": func() (string, error) { return "Sorry, no.", nil }},
			msg: "key points reply was not JSON; storing none", lost: `SELECT key_points IN ('', '[]') FROM videos`, want: "1"},
		"usage": {arrange: func(t *testing.T, h *workerHarness) {
			faulttest.Block(t, h.db, "UPDATE OF chat_prompt_tokens ON videos")
		}, msg: "recording chat usage failed", lost: `SELECT chat_prompt_tokens FROM videos`, want: "0"},
		"in-depth read": {arrange: func(t *testing.T, h *workerHarness) { faulttest.Hide(t, h.db, "video_in_depth", "body") },
			msg: "in-depth read failed, indexing without it", lost: `SELECT COUNT(*) FROM transcript_chunks WHERE kind = 'indepth'`, want: "0"},
		"in-depth step": {arrange: func(t *testing.T, h *workerHarness) { faulttest.Hide(t, h.db, "video_in_depth", "body") },
			msg: "read in-depth summary failed", lost: `SELECT COUNT(*) FROM video_in_depth`, want: "0"},
		"in-depth queue": {arrange: func(t *testing.T, h *workerHarness) { faulttest.Block(t, h.db, "INSERT ON in_depth_retry") },
			faults: stepFaults{"indepth": failing}, msg: "queue in-depth retry failed",
			lost: `SELECT COUNT(*) FROM in_depth_retry`, want: "0"},
		"in-depth attempts": {arrange: func(t *testing.T, h *workerHarness) { faulttest.Hide(t, h.db, "in_depth_retry", "attempts") },
			faults: stepFaults{"indepth": failing}, msg: "read in-depth retry attempts failed",
			lost: `SELECT COUNT(*) FROM in_depth_retry`, want: "0"},
		// Spans over every cue are bad data: filtering by them would leave the
		// model nothing to read.
		"sponsor spans": {arrange: func(t *testing.T, h *workerHarness) {
			if err := h.videos.SetSponsorblockSegments("d1", `[{"category":"sponsor","start_time":0,"end_time":9999}]`); err != nil {
				t.Fatal(err)
			}
		}, msg: "sponsor segments cover the whole transcript, filter skipped", lost: `SELECT key_points <> '' FROM videos`, want: "1"},
	} {
		t.Run(name, func(t *testing.T) {
			h := newWorkerHarness(t)
			seedDownloaded(t, h, "d1")
			if tc.arrange != nil {
				tc.arrange(t, h)
			}
			w, logs := newFaultWorker(h, tc.faults, nil)

			mustProcess(t, w)

			logs.Want(t, tc.msg, "area", "summarize", "video_id", "d1")
			if got := h.read(t, `SELECT summary_status || '/' || summary FROM videos`); got != "done/Overall prose summary." {
				t.Errorf("summary = %q, want it done", got)
			}
			if got := h.read(t, `SELECT state FROM summary_jobs`); got != "done" {
				t.Errorf("job = %q, want done", got)
			}
			if got := h.read(t, `SELECT COUNT(*) > 0 FROM transcript_chunks`); got != "1" {
				t.Error("video not indexed")
			}
			if got := h.read(t, tc.lost); got != tc.want {
				t.Errorf("%s = %q, want %q", tc.lost, got, tc.want)
			}
		})
	}
}

// A classify reply that names no category leaves the video uncategorized, and
// the subcategories stay unanswered: the marker would hide the video from the
// sweep that labels it once a category is found.
func TestProcessOne_unusableClassifyReplyLeavesSubcategoriesOpen(t *testing.T) {
	h := newWorkerHarness(t)
	seedDownloaded(t, h, "d1")
	w, _ := newFaultWorker(h, stepFaults{"classify": func() (string, error) { return "Sorry, no.", nil }}, nil)

	mustProcess(t, w)

	if got := h.read(t, `SELECT category FROM videos`); got != videos.UncategorizedCategory {
		t.Fatalf("category = %q, want it uncategorized", got)
	}
	if got := h.read(t, `SELECT COUNT(*) FROM video_subcategory_state`); got != "0" {
		t.Errorf("%s subcategory markers, want none under no category", got)
	}
}

// How a job settles when the summary itself does not come: retried on a panic
// or a failure, and untouched on a shutdown, which is no failure at all.
func TestProcessOne_summaryNotWritten(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	for msg, tc := range map[string]struct {
		ctx    context.Context
		fault  func() (string, error)
		block  string
		job    string // state/attempts
		status string
	}{
		"recovered from panic": {ctx: t.Context(), fault: func() (string, error) { panic("bad reply") },
			job: "pending/1", status: videos.SummaryError},
		"set error status failed": {ctx: t.Context(), fault: failing, block: "UPDATE OF summary_status ON videos",
			job: "pending/1", status: videos.SummaryPending},
		"interrupted by shutdown": {ctx: ctx, fault: func() (string, error) { cancel(); return "", context.Canceled },
			job: "running/1", status: videos.SummaryRunning},
	} {
		t.Run(msg, func(t *testing.T) {
			h := newWorkerHarness(t)
			seedDownloaded(t, h, "d1")
			if tc.block != "" {
				faulttest.Block(t, h.db, tc.block)
			}
			w, logs := newFaultWorker(h, stepFaults{"summary": tc.fault}, nil)

			_, _ = w.processOne(tc.ctx)

			logs.Want(t, msg, "area", "summarize")
			if got := h.read(t, `SELECT state || '/' || attempts FROM summary_jobs`); got != tc.job {
				t.Errorf("job = %s, want %s", got, tc.job)
			}
			if got := h.read(t, `SELECT summary_status FROM videos`); got != tc.status {
				t.Errorf("summary_status = %q, want %q", got, tc.status)
			}
		})
	}
}

// A re-download without usable captions drops the old analysis. What cannot be
// dropped is logged, and the video still ends as having no transcript.
func TestProcessOne_staleAnalysisThatCannotBeCleared(t *testing.T) {
	for msg, breakIt := range map[string]func(*testing.T, *workerHarness){
		"clear stale summary failed": func(t *testing.T, h *workerHarness) { faulttest.Block(t, h.db, "UPDATE OF summary ON videos") },
		"clear stale chunks failed":  func(t *testing.T, h *workerHarness) { faulttest.Hide(t, h.db, "transcript_chunks", "video_id") },
	} {
		t.Run(msg, func(t *testing.T) {
			h := newWorkerHarness(t)
			seedDownloaded(t, h, "d1")
			h.exec(t, `UPDATE videos SET summary = 'old'`)
			h.exec(t, `UPDATE video_transcripts SET vtt = 'WEBVTT'`)
			breakIt(t, h)
			w, logs := newFaultWorker(h, failCompleter{t}, nil)

			mustProcess(t, w)

			logs.Want(t, msg, "video_id", "d1", "level", "ERROR")
			if got := h.read(t, `SELECT summary_status FROM videos`); got != videos.SummaryNoTranscript {
				t.Errorf("summary_status = %q, want no_transcript", got)
			}
		})
	}
}

// The channel's reads are switched off while an inbox read is being indexed:
// the index must go again, and if it cannot the read itself stays usable.
func TestInboxRead_switchOffDuringTheJob(t *testing.T) {
	const dropBlocked = "UPDATE OF embed_model ON videos WHEN NEW.embed_model = ''"
	inbox := func(t *testing.T) *workerHarness {
		h := newWorkerHarness(t)
		if err := h.videos.Upsert(videos.Video{ID: "i1", URL: "u"}); err != nil {
			t.Fatal(err)
		}
		seedTranscript(t, h, "i1", writeInboxCaption(t, h, "i1"))
		seedChannel(t, h, "UC1", "i1", true)
		if _, err := h.jobs.Enqueue("i1"); err != nil {
			t.Fatal(err)
		}
		return h
	}
	wantDone := func(t *testing.T, h *workerHarness) {
		t.Helper()
		if got := h.read(t, `SELECT summary_status || '/' || (SELECT state FROM summary_jobs) FROM videos`); got != "done/done" {
			t.Errorf("summary/job = %s, want done/done", got)
		}
	}

	t.Run("index cannot be dropped", func(t *testing.T) {
		h := inbox(t)
		faulttest.Block(t, h.db, dropBlocked)
		w, logs := newFaultWorker(h, stepFaults{}, func() { h.exec(t, `UPDATE channels SET keep_reads = 0`) })
		mustProcess(t, w)
		logs.Want(t, "drop index after switch-off failed", "video_id", "i1", "err", "forced failure")
		wantDone(t, h)
	})
	// Unreadable counts as off: an index written against the switch would
	// outlive the purge that already ran.
	t.Run("switch cannot be read", func(t *testing.T) {
		h := inbox(t)
		w, logs := newFaultWorker(h, stepFaults{"classify": func() (string, error) {
			faulttest.Hide(t, h.db, "channels", "keep_reads")
			return "", nil
		}}, nil)
		mustProcess(t, w)
		logs.Want(t, "read keep_reads failed", "video_id", "i1", "err", "keep_reads")
		wantDone(t, h)
		if got := h.read(t, `SELECT COUNT(*) FROM transcript_chunks`); got != "0" {
			t.Errorf("%s chunks indexed, want none", got)
		}
	})
	t.Run("retry's index cannot be dropped", func(t *testing.T) {
		h := inbox(t)
		first, _ := newFaultWorker(h, stepFaults{"indepth": failing}, nil)
		mustProcess(t, first)
		h.exec(t, `UPDATE in_depth_retry SET next_at = '2000-01-01 00:00:00'`)
		faulttest.Block(t, h.db, dropBlocked)
		w, logs := newFaultWorker(h, stepFaults{}, func() { h.exec(t, `UPDATE channels SET keep_reads = 0`) })
		mustProcess(t, w)
		logs.Want(t, "drop index after switch-off failed", "video_id", "i1", "err", "forced failure")
		wantInDepth(t, h, "i1", inDepthReply)
		if _, _, _, queued := retryRow(t, h, "i1"); queued {
			t.Error("retry still queued: the text would be written again")
		}
	})
}

// A due in-depth retry that does not end in a text: what becomes of its row.
func TestInDepthRetry_withoutAText(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	for msg, tc := range map[string]struct {
		ctx      context.Context
		fault    func() (string, error)
		arrange  string
		queued   bool
		attempts int
	}{
		"in-depth retry recovered from panic": {ctx: t.Context(), fault: func() (string, error) { panic("bad reply") }, queued: true, attempts: 2},
		"in-depth retry interrupted":          {ctx: ctx, fault: func() (string, error) { cancel(); return "", context.Canceled }, queued: true, attempts: 1},
		"in-depth retry dropped":              {ctx: t.Context(), arrange: `DELETE FROM video_transcripts`},
	} {
		t.Run(msg, func(t *testing.T) {
			h := newWorkerHarness(t)
			seedDownloaded(t, h, "d1")
			first, _ := newFaultWorker(h, stepFaults{"indepth": failing}, nil)
			mustProcess(t, first)
			h.exec(t, `UPDATE in_depth_retry SET next_at = '2000-01-01 00:00:00'`)
			if tc.arrange != "" {
				h.exec(t, tc.arrange)
			}
			w, logs := newFaultWorker(h, stepFaults{"indepth-retry": tc.fault}, nil)

			_, _ = w.inDepthOne(tc.ctx)

			logs.Want(t, msg, "area", "summarize", "video_id", "d1")
			if attempts, _, _, queued := retryRow(t, h, "d1"); queued != tc.queued || attempts != tc.attempts {
				t.Errorf("retry queued = %v after %d attempts, want %v after %d", queued, attempts, tc.queued, tc.attempts)
			}
			wantInDepth(t, h, "d1", "")
		})
	}
}

// The idle sweeps have no job to fail. An item that breaks one is parked, so
// the next turn does not pay for the same failure again; one the user settled
// during the call is left as the user set it.
func TestIdleSweeps_failuresParkTheItem(t *testing.T) {
	uncategorized := func(t *testing.T, h *workerHarness) {
		h.exec(t, `INSERT INTO videos (id, url, title, summary, summary_status) VALUES ('d1', 'u', 'T', 'S.', 'done')`)
	}
	channel := func(t *testing.T, h *workerHarness) {
		h.exec(t, `INSERT INTO channels (id, name, added_at) VALUES ('UC1', 'GCN', '2026-07-20 10:00:00')`)
	}
	for msg, tc := range map[string]struct {
		seed     func(*testing.T, *workerHarness)
		step     string
		fault    func(*testing.T, *workerHarness) (string, error)
		id       [2]string
		category string
	}{
		"backlog classify failed": {uncategorized, "classify-backlog",
			func(*testing.T, *workerHarness) (string, error) { return failing() },
			[2]string{"video_id", "d1"}, videos.UncategorizedCategory},
		"backlog set category failed": {uncategorized, "classify-backlog",
			func(t *testing.T, h *workerHarness) (string, error) {
				faulttest.Block(t, h.db, "UPDATE OF category ON videos")
				return "ai", nil
			}, [2]string{"video_id", "d1"}, videos.UncategorizedCategory},
		"backlog video was categorized meanwhile; keeping it": {uncategorized, "classify-backlog",
			func(t *testing.T, h *workerHarness) (string, error) {
				if err := h.videos.SetCategory("d1", "gaming"); err != nil {
					t.Error(err)
				}
				return "ai", nil
			}, [2]string{"video_id", "d1"}, "gaming"},
		"channel titles failed": {func(t *testing.T, h *workerHarness) {
			channel(t, h)
			h.exec(t, `DROP INDEX idx_videos_channel_status`) // the titles query names it
		}, "", nil, [2]string{"channel_id", "UC1"}, ""},
		"channel subcategories failed": {channel, "channel-subcategories",
			func(*testing.T, *workerHarness) (string, error) { return failing() },
			[2]string{"channel_id", "UC1"}, ""},
		"set channel subcategories failed": {channel, "channel-subcategories",
			func(t *testing.T, h *workerHarness) (string, error) {
				faulttest.Block(t, h.db, "INSERT ON channel_subcategory_state")
				return `{"subcategories":["sports/cycling"]}`, nil
			}, [2]string{"channel_id", "UC1"}, ""},
	} {
		t.Run(msg, func(t *testing.T) {
			h := newWorkerHarness(t)
			tc.seed(t, h)
			calls := 0
			faults := stepFaults{}
			if tc.fault != nil {
				faults[tc.step] = func() (string, error) { calls++; return tc.fault(t, h) }
			}
			w, logs := newFaultWorker(h, faults, nil)

			if !mustProcess(t, w) {
				t.Error("the turn reported an empty backlog")
			}
			logs.Want(t, msg, "area", "summarize", tc.id[0], tc.id[1])

			for i := 0; i < 5 && mustProcess(t, w); i++ {
			}
			if tc.fault != nil && calls != 1 {
				t.Errorf("asked the model %d times, want the item parked after 1", calls)
			}
			if tc.category != "" {
				if got := h.read(t, `SELECT category FROM videos`); got != tc.category {
					t.Errorf("category = %q, want %q", got, tc.category)
				}
			}
			if got := h.read(t, `SELECT COUNT(*) FROM channel_subcategory_state`); got != "0" {
				t.Error("channel recorded as answered")
			}
		})
	}
}

// Nothing the worker reads at boot is worth dying for: it logs, polls again,
// and works the queue once the database answers.
func TestRun_unreadableQueueIsRetried(t *testing.T) {
	h := newWorkerHarness(t)
	seedDownloaded(t, h, "d1")
	faulttest.Hide(t, h.db, "summary_jobs", "state")
	faulttest.Hide(t, h.db, "in_depth_retry", "video_id")
	w, logs := newFaultWorker(h, stepFaults{}, nil)
	w.d.PollInterval = 10 * time.Millisecond

	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan struct{})
	go func() { defer close(done); w.Run(ctx) }()
	t.Cleanup(func() { cancel(); waittest.Done(t, "worker stopped", done) })

	waittest.For(t, "a failed claim", func() bool { return logs.Has("process failed", "area", "summarize", "err", "state") })
	logs.Want(t, "reset orphans failed", "err", "state")
	logs.Want(t, "in-depth backfill failed", "err", "video_id")
	h.exec(t, `ALTER TABLE in_depth_retry RENAME COLUMN video_id_hidden TO video_id`)
	h.exec(t, `ALTER TABLE summary_jobs RENAME COLUMN state_hidden TO state`)
	waittest.For(t, "the job to finish", func() bool {
		var n int
		err := h.db.QueryRow(`SELECT COUNT(*) FROM summary_jobs WHERE state = 'done'`).Scan(&n)
		return err == nil && n == 1
	})
}

// The missing-jobs sweep failing at boot costs that sweep only.
func TestRun_failedJobBackfillStillWorksTheQueue(t *testing.T) {
	h := newWorkerHarness(t)
	seedDownloaded(t, h, "d1")
	h.exec(t, `INSERT INTO videos (id, url, status) VALUES ('d2', 'u', 'downloaded')`)
	faulttest.Block(t, h.db, "INSERT ON summary_jobs")
	w, logs := newFaultWorker(h, stepFaults{}, nil)

	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan struct{})
	go func() { defer close(done); w.Run(ctx) }()
	t.Cleanup(func() { cancel(); waittest.Done(t, "worker stopped", done) })

	waittest.For(t, "the job to finish", func() bool {
		var n int
		err := h.db.QueryRow(`SELECT COUNT(*) FROM summary_jobs WHERE state = 'done'`).Scan(&n)
		return err == nil && n == 1
	})
	logs.Want(t, "backfill missing jobs failed", "area", "summarize", "err", "forced failure")
}
