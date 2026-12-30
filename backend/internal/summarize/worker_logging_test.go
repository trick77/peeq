package summarize

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/trick77/peeq/internal/llm"
	"github.com/trick77/peeq/internal/videos"
)

// logBuf collects slog JSON records.
type logBuf struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (l *logBuf) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.Write(p)
}

func (l *logBuf) records(t *testing.T) []map[string]any {
	t.Helper()
	l.mu.Lock()
	defer l.mu.Unlock()
	var out []map[string]any
	for _, line := range strings.Split(strings.TrimSpace(l.b.String()), "\n") {
		if line == "" {
			continue
		}
		var m map[string]any
		if err := json.Unmarshal([]byte(line), &m); err != nil {
			t.Fatalf("log line is not JSON: %q", line)
		}
		out = append(out, m)
	}
	return out
}

// findRec returns the first record with this msg, or nil.
func findRec(recs []map[string]any, msg string) map[string]any {
	for _, r := range recs {
		if r["msg"] == msg {
			return r
		}
	}
	return nil
}

func captureLogger() (*slog.Logger, *logBuf) {
	buf := &logBuf{}
	return slog.New(slog.NewJSONHandler(buf, &slog.HandlerOptions{Level: slog.LevelDebug})), buf
}

// usageCompleter answers like fakeWorkerCompleter but also books token usage
// against whatever Totals the worker attached to the context, standing in for
// the real llm.Client.
type usageCompleter struct {
	mu    sync.Mutex
	steps []string
}

func (u *usageCompleter) Complete(ctx context.Context, m []llm.Message) (string, error) {
	u.mu.Lock()
	u.steps = append(u.steps, llm.CallFrom(ctx).Step)
	u.mu.Unlock()
	llm.TotalsFrom(ctx).Add(llm.Usage{
		Requests: 1, Accounted: 1,
		PromptTokens: 1000, CompletionTokens: 200, TotalTokens: 1200,
		InferenceNanos: int64(250 * time.Millisecond)})

	sys := promptText(m)
	switch {
	case strings.Contains(sys, "cohesive summary"):
		return "Overall prose summary.", nil
	case strings.Contains(sys, "JSON"):
		return `{"key_points":[{"ts":0,"text":"a point"}]}`, nil
	}
	return "chunk summary", nil
}

// keypointsErrCompleter succeeds up to the fragile last call, then fails it —
// the shape that makes the queue retry a job.
type keypointsErrCompleter struct{}

func (keypointsErrCompleter) Complete(_ context.Context, m []llm.Message) (string, error) {
	sys := promptText(m)
	switch {
	case strings.Contains(sys, "cohesive summary"):
		return "Overall prose summary.", nil
	case strings.Contains(sys, "JSON"):
		return "", errors.New("keypoints boom")
	}
	return "chunk summary", nil
}

// seedVideo writes a subtitle file, upserts a titled video with a channel, and
// enqueues its summary job.
func seedVideo(t *testing.T, h *workerHarness, id string) {
	t.Helper()
	relPath := id + "/captions.en.vtt"
	full := filepath.Join(h.mediaDir, relPath)
	if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	vtt := "WEBVTT\n\n00:00:00.000 --> 00:00:02.000\nHello there, welcome to the video.\n\n" +
		"00:00:02.000 --> 00:00:04.000\nToday we will talk about testing Go workers.\n"
	if err := os.WriteFile(full, []byte(vtt), 0o644); err != nil {
		t.Fatalf("write vtt: %v", err)
	}
	if err := h.videos.Upsert(videos.Video{
		ID: id, URL: "https://youtu.be/" + id, Title: "A Test Video", ChannelName: "A Test Channel"}); err != nil {
		t.Fatalf("upsert video: %v", err)
	}
	seedTranscript(t, h, id, relPath)
	if _, err := h.jobs.Enqueue(id); err != nil {
		t.Fatalf("enqueue: %v", err)
	}
}

// The run's spend is banked on the video row, which is what the Details panel
// reads.
func TestWorkerBanksTheRunsSpend(t *testing.T) {
	h := newWorkerHarness(t)
	seedVideo(t, h, "v1")
	log, buf := captureLogger()
	comp := &usageCompleter{}

	w := NewWorker(WorkerDeps{
		Jobs: h.jobs, Videos: h.videos, Rag: h.rag,
		Summarizer: h.summarizer(comp), Embedder: fakeWorkerEmbedder{dim: 1536},
		EmbedModel: "test-model", EmbedDim: 1536, Logger: log})
	if _, err := w.processOne(context.Background()); err != nil {
		t.Fatalf("processOne: %v", err)
	}
	recs := buf.records(t)
	if fin := findRec(recs, "analysis finished"); fin == nil || fin["outcome"] != "done" {
		t.Fatalf("finished record = %v", fin)
	}
	// A label's line says how sure the decision was.
	var labels []any
	for _, r := range recs {
		for _, key := range []string{"category", "probability", "subcategories", "probabilities"} {
			if r[key] != nil {
				labels = append(labels, r[key])
			}
		}
	}
	if want := []any{"ai", 0.9, "ai/models", "0.90"}; !slices.Equal(labels, want) {
		t.Errorf("logged labels = %v, want %v", labels, want)
	}
	v, err := h.videos.Get("v1")
	if err != nil {
		t.Fatal(err)
	}
	calls := int64(len(comp.steps))
	if calls == 0 || v.ChatUsage.PromptTokens != 1000*calls || v.ChatUsage.CompletionTokens != 200*calls {
		t.Errorf("banked tokens = %+v, want %d calls' worth", v.ChatUsage, calls)
	}
}

// AGENTS.md: the cause logs under `err`, never `error`. The job has attempts
// left, so the line must not read as final.
func TestWorkerLogsAFailedStepUnderErr(t *testing.T) {
	h := newWorkerHarness(t)
	seedVideo(t, h, "v3")
	log, buf := captureLogger()
	w := NewWorker(WorkerDeps{
		Jobs: h.jobs, Videos: h.videos, Rag: h.rag,
		Summarizer: h.summarizer(keypointsErrCompleter{}), Embedder: fakeWorkerEmbedder{dim: 1536},
		EmbedModel: "test-model", EmbedDim: 1536, Logger: log})
	if _, err := w.processOne(context.Background()); err == nil {
		t.Fatal("expected processOne to surface the key-points failure")
	}

	recs := buf.records(t)
	rec := findRec(recs, "step failed")
	if rec == nil {
		t.Fatal("no retry record")
	}
	if rec["step"] != "keypoints" || rec["area"] != "summarize" {
		t.Errorf("record = %v, want step keypoints in area summarize", rec)
	}
	if e, _ := rec["err"].(string); !strings.Contains(e, "keypoints boom") {
		t.Errorf("err = %v, want the cause", rec["err"])
	}
	if _, ok := rec["error"]; ok {
		t.Errorf("record uses key `error`: %v", rec)
	}
	if rec["will_retry"] != true {
		t.Errorf("will_retry = %v, want true", rec["will_retry"])
	}
}
