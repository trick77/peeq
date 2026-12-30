package summarize

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/trick77/peeq/internal/activity"
	"github.com/trick77/peeq/internal/llm"
	"github.com/trick77/peeq/internal/store"
	"github.com/trick77/peeq/internal/videos"
)

// retryClock is a settable WorkerDeps.Now. It starts an hour past the real
// time: rows the store stamps with datetime('now') must be due on it. Every
// other row's time is set from this clock, so the offset changes nothing else.
type retryClock struct{ t time.Time }

func newRetryClock() *retryClock {
	return &retryClock{t: time.Now().UTC().Add(time.Hour).Truncate(time.Second)}
}
func (c *retryClock) now() time.Time                  { return c.t }
func (c *retryClock) advance(d time.Duration)         { c.t = c.t.Add(d) }
func (c *retryClock) after(d time.Duration) time.Time { return c.t.Add(d) }

// flakyEmbedder fails its first fail calls, then embeds like countingEmbedder.
type flakyEmbedder struct {
	countingEmbedder
	fail int
}

func (f *flakyEmbedder) EmbedBatched(ctx context.Context, inputs []string) ([][]float32, error) {
	if f.fail > 0 {
		f.fail--
		return nil, errors.New("embedder down")
	}
	return f.countingEmbedder.EmbedBatched(ctx, inputs)
}

type retryWorkerOpts struct {
	emb      Embedder
	phases   *[]string
	activity activity.Recorder
}

func newRetryWorker(h *workerHarness, c *inDepthCompleter, clock *retryClock, o retryWorkerOpts) *Worker {
	emb := o.emb
	if emb == nil {
		emb = &countingEmbedder{dim: 1536}
	}
	d := WorkerDeps{
		Jobs: h.jobs, Videos: h.videos, Rag: h.rag,
		Summarizer: h.summarizer(c), Embedder: emb,
		EmbedModel: "test-model", EmbedDim: 1536,
		Now: clock.now, Activity: o.activity,
	}
	if o.phases != nil {
		d.OnPhase = func(id, status, phase string) { *o.phases = append(*o.phases, id+" "+status+" "+phase) }
	}
	return NewWorker(d)
}

func mustProcess(t *testing.T, w *Worker) bool {
	t.Helper()
	did, err := w.processOne(t.Context())
	if err != nil {
		t.Fatalf("processOne: %v", err)
	}
	return did
}

func retryRow(t *testing.T, h *workerHarness, id string) (attempts int, nextAt, lastErr string, ok bool) {
	t.Helper()
	err := h.db.QueryRow(`SELECT attempts, next_at, last_error FROM in_depth_retry WHERE video_id = ?`, id).
		Scan(&attempts, &nextAt, &lastErr)
	if err != nil {
		return 0, "", "", false
	}
	return attempts, nextAt, lastErr, true
}

func sqlTime(t time.Time) string { return store.FormatTime(t) }

// The bug this exists for: a job whose in-depth call failed finished done and
// nothing ever asked again. Now the failure is queued with its cause, and an
// idle turn past the backoff writes the text, indexes its sections, tells an
// open page, and clears the queue. A restart in between changes nothing: the
// queue is in the database.
func TestInDepthRetry_aFailedJobStepIsRetriedUntilWritten(t *testing.T) {
	h := newWorkerHarness(t)
	seedDownloaded(t, h, "d1")
	c := &inDepthCompleter{failInDepth: 1}
	clock := newRetryClock()

	mustProcess(t, newRetryWorker(h, c, clock, retryWorkerOpts{}))
	wantInDepth(t, h, "d1", "")
	attempts, nextAt, lastErr, ok := retryRow(t, h, "d1")
	if !ok || attempts != 1 || nextAt != sqlTime(clock.after(2*time.Minute)) || !strings.Contains(lastErr, "in-depth timeout") {
		t.Fatalf("retry row = %v attempts=%d next_at=%s last_error=%q; want queued, 1, +2m, the cause", ok, attempts, nextAt, lastErr)
	}

	// A fresh worker: the process restarted.
	var phases []string
	w := newRetryWorker(h, c, clock, retryWorkerOpts{phases: &phases})
	if mustProcess(t, w) {
		t.Fatal("retried before its backoff ran out")
	}
	clock.advance(2 * time.Minute)
	if !mustProcess(t, w) {
		t.Fatal("due retry did nothing")
	}
	wantInDepth(t, h, "d1", inDepthReply)
	if got := inDepthChunks(t, h, "d1"); len(got) != 1 {
		t.Fatalf("indepth chunks = %q, want the section indexed", got)
	}
	if _, _, _, ok := retryRow(t, h, "d1"); ok {
		t.Fatal("retry row left after success")
	}
	if len(phases) == 0 || phases[len(phases)-1] != "d1 done " {
		t.Fatalf("phases = %q, want a final done so an open page refetches", phases)
	}
	if mustProcess(t, w) {
		t.Fatal("did work with nothing queued")
	}
	if c.calls["indepth"] != 2 || c.calls["summary"] != 1 || c.calls["keypoints"] != 1 {
		t.Fatalf("calls = %v, want only the in-depth call repeated", c.calls)
	}
}

// The wait grows to a day and stays there. A video that is itself the problem
// is given up at the last attempt, with one Activity row, and its parked row
// keeps the boot backfill from starting over. An outage is never given up.
func TestInDepthRetry_givesUpOnlyOnTheVideosOwnFault(t *testing.T) {
	const day = 24 * time.Hour
	for name, tc := range map[string]struct {
		err    error
		giveUp bool
	}{
		"content filter": {fmt.Errorf("%w: finish_reason=content_filter", llm.ErrEndedEarly), true},
		"outage":         {errors.New("in-depth timeout"), false},
	} {
		t.Run(name, func(t *testing.T) {
			h := newWorkerHarness(t)
			seedDownloaded(t, h, "d1")
			c := &inDepthCompleter{failInDepth: 1 << 30, err: tc.err}
			clock := newRetryClock()
			rec := &fakeActivityRecorder{}
			w := newRetryWorker(h, c, clock, retryWorkerOpts{activity: rec})
			mustProcess(t, w)
			jobRows := len(rec.events)

			for i, wait := range []time.Duration{2 * time.Minute, 10 * time.Minute, time.Hour, 6 * time.Hour, day, day, day, day, day} {
				if len(rec.events) != jobRows {
					t.Fatalf("Activity row before the last attempt: %+v", rec.events[jobRows:])
				}
				clock.advance(wait)
				if !mustProcess(t, w) {
					t.Fatalf("retry %d not due after %v", i+1, wait)
				}
			}
			if attempts, _, _, ok := retryRow(t, h, "d1"); !ok || attempts != maxInDepthAttempts {
				t.Fatalf("retry row = %v attempts=%d; want kept at %d", ok, attempts, maxInDepthAttempts)
			}
			w.backfillInDepth()
			clock.advance(day)
			if again := mustProcess(t, w); again == tc.giveUp {
				t.Fatalf("tried again = %v, want %v", again, !tc.giveUp)
			}
			got := rec.events[jobRows:]
			if !tc.giveUp {
				if len(got) != 0 {
					t.Fatalf("Activity = %+v, want none", got)
				}
				return
			}
			if len(got) != 1 || got[0].Outcome != activity.OutcomeWarn || got[0].SubjectID != "d1" ||
				got[0].Summary != "in-depth summary given up" || !strings.Contains(got[0].Detail, "content_filter") {
				t.Fatalf("Activity = %+v, want one warning with the cause", got)
			}
		})
	}
}

// The text is kept when only the index failed; the next turn embeds without
// paying for the chat call again.
func TestInDepthRetry_embedFailureRetriesOnlyTheEmbed(t *testing.T) {
	h := newWorkerHarness(t)
	seedDownloaded(t, h, "d1")
	c := &inDepthCompleter{failInDepth: 1}
	clock := newRetryClock()
	emb := &flakyEmbedder{countingEmbedder: countingEmbedder{dim: 1536}}
	w := newRetryWorker(h, c, clock, retryWorkerOpts{emb: emb})
	mustProcess(t, w)

	emb.fail = 1
	clock.advance(2 * time.Minute)
	mustProcess(t, w)
	wantInDepth(t, h, "d1", inDepthReply)
	if attempts, _, lastErr, ok := retryRow(t, h, "d1"); !ok || attempts != 2 || !strings.Contains(lastErr, "embedder down") {
		t.Fatalf("retry row = %v attempts=%d last_error=%q; want kept, 2, the embed error", ok, attempts, lastErr)
	}

	clock.advance(10 * time.Minute)
	mustProcess(t, w)
	if c.calls["indepth"] != 2 {
		t.Fatalf("in-depth calls = %d, want no third call", c.calls["indepth"])
	}
	if got := inDepthChunks(t, h, "d1"); len(got) != 1 {
		t.Fatalf("indepth chunks = %q, want the section indexed", got)
	}
	if _, _, _, ok := retryRow(t, h, "d1"); ok {
		t.Fatal("retry row left after success")
	}
}

// Inbox reads: the text is written; an index is only touched where the
// channel keeps its reads, and never created where it does not.
func TestInDepthRetry_inboxReadIndexesOnlyAKeptRead(t *testing.T) {
	for _, keep := range []bool{false, true} {
		h := newWorkerHarness(t)
		rel := writeInboxCaption(t, h, "i1")
		if err := h.videos.Upsert(videos.Video{ID: "i1", URL: "https://youtu.be/i1"}); err != nil {
			t.Fatalf("upsert: %v", err)
		}
		seedTranscript(t, h, "i1", rel)
		if err := h.videos.SetStatus("i1", videos.StatusNew, ""); err != nil {
			t.Fatalf("set status: %v", err)
		}
		seedChannel(t, h, "UCx", "i1", keep)
		if _, err := h.jobs.Enqueue("i1"); err != nil {
			t.Fatalf("enqueue: %v", err)
		}
		c := &inDepthCompleter{failInDepth: 1}
		clock := newRetryClock()
		emb := &countingEmbedder{dim: 1536}
		w := newRetryWorker(h, c, clock, retryWorkerOpts{emb: emb})
		mustProcess(t, w)
		calls := emb.calls

		clock.advance(2 * time.Minute)
		mustProcess(t, w)
		wantInDepth(t, h, "i1", inDepthReply)
		chunks := inDepthChunks(t, h, "i1")
		if keep && len(chunks) != 1 {
			t.Fatalf("keep_reads: indepth chunks = %q, want the section indexed", chunks)
		}
		if !keep && (len(chunks) != 0 || emb.calls != calls) {
			t.Fatalf("no keep_reads: chunks=%q embed calls %d→%d, want no index", chunks, calls, emb.calls)
		}
		if _, _, _, ok := retryRow(t, h, "i1"); ok {
			t.Fatalf("keep=%v: retry row left after success", keep)
		}
	}
}
