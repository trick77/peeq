package llm

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
)

// capture returns a debug-level JSON logger writing into buf, plus a reader for
// the records it collected. slog writes each record as one JSON line.
func capture() (*slog.Logger, *syncBuf) {
	buf := &syncBuf{}
	return slog.New(slog.NewJSONHandler(buf, &slog.HandlerOptions{Level: slog.LevelDebug})), buf
}

// syncBuf is a bytes.Buffer safe for the heartbeat goroutine to write to while
// the test reads it.
type syncBuf struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (s *syncBuf) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.Write(p)
}

// records parses the captured lines into maps.
func (s *syncBuf) records(t *testing.T) []map[string]any {
	t.Helper()
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []map[string]any
	for _, line := range strings.Split(strings.TrimSpace(s.b.String()), "\n") {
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

// find returns the first record whose msg matches, or nil.
func find(recs []map[string]any, msg string) map[string]any {
	for _, r := range recs {
		if r["msg"] == msg {
			return r
		}
	}
	return nil
}

const usageJSON = `{"prompt_tokens":1200,"completion_tokens":340,"total_tokens":1540,` +
	`"prompt_tokens_details":{"cached_tokens":800},` +
	`"completion_tokens_details":{"reasoning_tokens":250}}`

// usageBody is the whole event stream for a one-word answer that reports usage.
var usageBody = sseStream("ok", usageJSON)

func TestComplete_logsUsageAndCallIdentity(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		io.WriteString(w, usageBody)
	}))
	defer srv.Close()
	log, buf := capture()
	c := mustClient(t, Config{BaseURL: srv.URL, Logger: log}, srv.Client())

	totals := &Totals{}
	ctx := WithTotals(WithCall(context.Background(), CallInfo{VideoID: "vid1", Title: "A Title", Channel: "A Channel"}), totals)
	if _, err := c.Complete(WithStep(ctx, "summary"), []Message{{Role: "user", Content: "hi"}}); err != nil {
		t.Fatal(err)
	}

	got := totals.Snapshot()
	tokensOnly := got
	tokensOnly.InferenceNanos, tokensOnly.PacedNanos = 0, 0
	want := Usage{Requests: 1, Accounted: 1, PromptTokens: 1200, CachedTokens: 800, CompletionTokens: 340,
		ReasoningTokens: 250, TotalTokens: 1540}
	if tokensOnly != want {
		t.Fatalf("totals = %+v, want %+v", tokensOnly, want)
	}

	done := find(buf.records(t), "llm: request done")
	if done == nil {
		t.Fatal("no 'llm: request done' record")
	}
	for k, want := range map[string]any{
		"step": "summary", "video_id": "vid1", "title": "A Title", "channel": "A Channel",
		"chat_tokens_in": "1.2k", "chat_tokens_cached": "800", "chat_tokens_total": "1.5k",
	} {
		if done[k] != want {
			t.Errorf("%s = %v, want %v", k, done[k], want)
		}
	}
}

// The accumulator has to outlive an identity change beneath it: WithCall
// REPLACES the whole CallInfo, and the Ask handler's two model calls each build
// their own. A Totals carried on CallInfo silently stopped accounting.
func TestComplete_totalsSurviveANestedWithCall(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		io.WriteString(w, usageBody)
	}))
	defer srv.Close()
	log, _ := capture()
	c := mustClient(t, Config{BaseURL: srv.URL, Logger: log}, srv.Client())

	totals := &Totals{}
	ctx := WithTotals(context.Background(), totals)
	inner := WithCall(ctx, CallInfo{Step: "understand"})
	if _, err := c.Complete(inner, []Message{{Role: "user", Content: "hi"}}); err != nil {
		t.Fatal(err)
	}
	if got := totals.Snapshot(); got.Requests != 1 || got.PromptTokens == 0 {
		t.Fatalf("nested WithCall dropped the accumulator: %+v", got)
	}
}

// The failure line logs its cause under `err` (AGENTS.md: never `error`) and
// never the endpoint URL.
func TestComplete_failureLogsErrKeyAndNoURL(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		http.Error(w, "boom", http.StatusInternalServerError)
	}))
	defer srv.Close()
	log, buf := capture()
	c := mustClient(t, Config{BaseURL: srv.URL + "/v1?key=secret", Logger: log}, srv.Client())

	ctx := WithCall(context.Background(), CallInfo{VideoID: "vid1"})
	_, err := c.Complete(WithStep(ctx, "summary"), []Message{{Role: "user", Content: "hi"}})
	if err == nil || !strings.Contains(err.Error(), "chat failed with status 500") {
		t.Fatalf("err = %v", err)
	}
	rec := find(buf.records(t), "llm: request failed")
	if rec == nil {
		t.Fatal("no 'llm: request failed' record")
	}
	if rec["level"] != "WARN" || rec["video_id"] != "vid1" || rec["err"] == nil {
		t.Errorf("failure record = %v", rec)
	}
	if _, ok := rec["error"]; ok {
		t.Errorf("failure record uses key `error`, want `err`: %v", rec)
	}
	all, _ := json.Marshal(buf.records(t))
	if strings.Contains(string(all), "key=secret") {
		t.Errorf("a log line carries the endpoint query: %s", all)
	}
}
