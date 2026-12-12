package llm

import (
	"context"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/trick77/ship/kit/waittest"
	"github.com/trick77/toolkit/llmwire/llmwiretest"
)

// The SSE framing the fixtures build. The scanner lives in llmwire, so the
// fixtures own the strings they write.
const (
	dataPrefix = "data:"
	doneMarker = "[DONE]"

	// The bound names llmwire reports when it gives up. Pinned here as literals
	// on purpose, rather than imported: these strings are what an operator greps
	// for in a job log, so peeq's contract is the TEXT.
	stallHeaders = "no response headers"
	stallIdle    = "stream idle"
)

func discardLogger() *slog.Logger {
	return slog.New(slog.NewTextHandler(io.Discard, nil))
}

// sseEvent frames one payload as the endpoint frames it: a data line and a
// blank separator. The payload is flattened first: a raw newline inside it
// would end the data line early and split one event into two malformed ones.
func sseEvent(payload string) string {
	flat := strings.NewReplacer("\n", "", "\t", "").Replace(payload)
	return dataPrefix + " " + flat + "\n\n"
}

// sseStream renders the event sequence a real OpenAI-compatible endpoint
// sent: an empty opening delta carrying the role, the content, then a
// finish_reason chunk with "usage":null, then a separate usage chunk with an
// EMPTY choices array, then [DONE]. rawUsage empty omits that usage chunk.
func sseStream(content, rawUsage string) string {
	var b strings.Builder
	b.WriteString(sseEvent(`{"choices":[{"delta":{"content":"","role":"assistant","reasoning_content":null},"finish_reason":null,"index":0}]}`))
	b.WriteString(sseEvent(`{"choices":[{"delta":{"content":` + strconv.Quote(content) + `,"role":null,"reasoning_content":null},"finish_reason":null,"index":0}]}`))
	b.WriteString(sseEvent(`{"choices":[{"delta":{"content":null,"role":null,"reasoning_content":null},"finish_reason":"stop","index":0}],"usage":null}`))
	if rawUsage != "" {
		b.WriteString(sseEvent(`{"choices":[],"usage":` + rawUsage + `}`))
	}
	b.WriteString(sseEvent(doneMarker))
	return b.String()
}

// flush writes s and pushes it to the client immediately. Without the flush the
// server buffers the whole body and nothing streams.
func flush(t *testing.T, w http.ResponseWriter, s string) {
	t.Helper()
	if _, err := w.Write([]byte(s)); err != nil {
		return
	}
	w.(http.Flusher).Flush()
}

// fastBounds sets the bounds a test leaves open to a hang guard. Callers
// override only the bound under test, so the others cannot fire first.
func fastBounds(cfg Config) Config {
	if cfg.HeaderTimeout == 0 {
		cfg.HeaderTimeout = waittest.HangGuard
	}
	if cfg.StreamIdleTimeout == 0 {
		cfg.StreamIdleTimeout = waittest.HangGuard
	}
	if cfg.CallTimeout == 0 {
		cfg.CallTimeout = 2 * waittest.HangGuard
	}
	return cfg
}

func TestComplete_concatenatesContentDeltas(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		for _, part := range []string{"Hello", ", ", "world"} {
			flush(t, w, sseEvent(`{"choices":[{"delta":{"content":`+strconv.Quote(part)+`},"finish_reason":null,"index":0}]}`))
		}
		flush(t, w, sseEvent(`{"choices":[{"delta":{},"finish_reason":"stop","index":0}]}`))
		flush(t, w, sseEvent(doneMarker))
	}))
	defer srv.Close()

	c := mustClient(t, fastBounds(Config{BaseURL: srv.URL, Logger: discardLogger()}), srv.Client())
	got, err := c.Complete(context.Background(), []Message{{Role: "user", Content: "hi"}})
	if err != nil {
		t.Fatal(err)
	}
	if got != "Hello, world" {
		t.Fatalf("content = %q, want %q", got, "Hello, world")
	}
}

// Reasoning deltas are the liveness signal a long thinking phase produces, and
// they must not reach the caller as output.
func TestComplete_countsReasoningDeltasButExcludesThemFromTheResult(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		for _, part := range []string{"The user", " wants", " a count"} {
			flush(t, w, sseEvent(`{"choices":[{"delta":{"content":null,"reasoning_content":`+strconv.Quote(part)+`},"index":0}]}`))
		}
		flush(t, w, sseEvent(`{"choices":[{"delta":{"content":"1"},"finish_reason":"stop","index":0}]}`))
		flush(t, w, sseEvent(doneMarker))
	}))
	defer srv.Close()

	c := mustClient(t, fastBounds(Config{BaseURL: srv.URL, Logger: discardLogger()}), srv.Client())
	got, err := c.Complete(context.Background(), []Message{{Role: "user", Content: "hi"}})
	if err != nil {
		t.Fatal(err)
	}
	if got != "1" {
		t.Fatalf("content = %q, want %q — reasoning must not leak into the answer", got, "1")
	}
}

// Each bound failure must name itself: the bug that prompted the rewrite was a
// log line that could not say which of them had happened.

func TestComplete_namesTheHeaderBoundWhenNothingArrives(t *testing.T) {
	release := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, _ *http.Request) {
		<-release // never writes, so no headers are ever sent
	}))
	defer srv.Close()
	defer close(release)

	c := mustClient(t, fastBounds(Config{BaseURL: srv.URL, Logger: discardLogger(), HeaderTimeout: 80 * time.Millisecond}), srv.Client())
	_, err := c.Complete(context.Background(), []Message{{Role: "user", Content: "hi"}})
	if err == nil || !strings.Contains(err.Error(), stallHeaders) {
		t.Fatalf("err = %v, want it to name %q", err, stallHeaders)
	}
}

func TestComplete_namesTheIdleBoundAndHowFarItGot(t *testing.T) {
	release := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		flush(t, w, sseEvent(`{"choices":[{"delta":{"content":"partial"},"index":0}]}`))
		flush(t, w, sseEvent(`{"choices":[{"delta":{"reasoning_content":"hmm"},"index":0}]}`))
		<-release
	}))
	defer srv.Close()
	defer close(release)

	c := mustClient(t, fastBounds(Config{BaseURL: srv.URL, Logger: discardLogger(), StreamIdleTimeout: 80 * time.Millisecond}), srv.Client())
	_, err := c.Complete(context.Background(), []Message{{Role: "user", Content: "hi"}})
	if err == nil || !strings.Contains(err.Error(), stallIdle) {
		t.Fatalf("err = %v, want it to name %q", err, stallIdle)
	}
}

// AGENTS.md: the idle bound re-arms on `data:` frames only, never keepalives.
// A comment proves the socket is alive and says nothing about the model making
// progress, so a `: ping` on a timer must not hold a stalled model open until
// the call cap.
func TestComplete_keepalivesDoNotHoldOffTheIdleBound(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		for i := 0; i < 10; i++ {
			flush(t, w, ": ping\n\n")
			time.Sleep(20 * time.Millisecond)
		}
		flush(t, w, sseStream("survived", ""))
	}))
	defer srv.Close()

	c := mustClient(t, fastBounds(Config{BaseURL: srv.URL, Logger: discardLogger(), StreamIdleTimeout: 80 * time.Millisecond}), srv.Client())
	_, err := c.Complete(context.Background(), []Message{{Role: "user", Content: "hi"}})
	if err == nil || !strings.Contains(err.Error(), stallIdle) {
		t.Fatalf("err = %v, want the idle bound %q: comments are not progress", err, stallIdle)
	}
}

// The other half of that rule: a reasoning delta IS a data frame, so a model
// that thinks for a long time before saying anything is not a stalled one.
func TestComplete_reasoningDeltasHoldOffTheIdleBound(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		// 1.2s in all, past the 1s bound that only re-arming holds off.
		for i := 0; i < 12; i++ {
			flush(t, w, sseEvent(`{"choices":[{"delta":{"reasoning_content":"thinking"},"index":0}]}`))
			time.Sleep(100 * time.Millisecond)
		}
		flush(t, w, sseStream("survived", ""))
	}))
	defer srv.Close()

	c := mustClient(t, fastBounds(Config{BaseURL: srv.URL, Logger: discardLogger(), StreamIdleTimeout: time.Second}), srv.Client())
	got, err := c.Complete(context.Background(), []Message{{Role: "user", Content: "hi"}})
	if err != nil {
		t.Fatalf("a thinking model was treated as a stalled one: %v", err)
	}
	if got != "survived" {
		t.Fatalf("content = %q, want %q", got, "survived")
	}
}

// A stream that simply stops is an error, not a short answer: a dropped
// connection ends the scan exactly like a finished one, so accepting what
// arrived would persist a truncated summary as a complete one.
func TestComplete_reportsAStreamThatEndsWithNothing(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		flush(t, w, sseEvent(`{"choices":[{"delta":{"content":"half an ans"},"index":0}]}`))
	}))
	defer srv.Close()

	_, err := mustClient(t, fastBounds(Config{BaseURL: srv.URL, Logger: discardLogger()}), srv.Client()).
		Complete(context.Background(), []Message{{Role: "user", Content: "hi"}})
	if err == nil || !strings.Contains(err.Error(), "without finish_reason") {
		t.Fatalf("err = %v, want it to name the missing completion", err)
	}
}

// Deltas reach the callback in order and whole: a caller relaying to a browser
// and a caller buffering must see exactly the same text.
func TestCompleteStream_deliversDeltasInOrder(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		flush(t, w, sseEvent(`{"choices":[{"delta":{"content":"one "}}]}`))
		flush(t, w, sseEvent(`{"choices":[{"delta":{"content":"two"},"finish_reason":"stop"}]}`))
		flush(t, w, sseEvent(doneMarker))
	}))
	defer srv.Close()

	var got []string
	whole, err := mustClient(t, fastBounds(Config{BaseURL: srv.URL, Logger: discardLogger()}), srv.Client()).
		CompleteStream(context.Background(), []Message{{Role: "user", Content: "hi"}}, func(d string) {
			got = append(got, d)
		})
	if err != nil {
		t.Fatalf("CompleteStream: %v", err)
	}
	if strings.Join(got, "") != whole || len(got) != 2 {
		t.Errorf("streamed %q but returned %q; they must agree", got, whole)
	}
}

// A "length" finish without FailOnCut is not an error (retrying would cut it
// again), but not silent either.
func TestComplete_warnsWhenTheAnswerEndedEarly(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		flush(t, w, sseEvent(`{"choices":[{"delta":{"content":"cut off mid-"},"finish_reason":"length","index":0}]}`))
		flush(t, w, sseEvent(doneMarker))
	}))
	defer srv.Close()

	log, buf := capture()
	c := mustClient(t, fastBounds(Config{BaseURL: srv.URL, Logger: log}), srv.Client())
	got, err := c.Complete(context.Background(), []Message{{Role: "user", Content: "hi"}})
	if err != nil {
		t.Fatalf("a length-limited answer must not be an error: %v", err)
	}
	if got != "cut off mid-" {
		t.Fatalf("content = %q", got)
	}
	rec := find(buf.records(t), "llm: answer ended early")
	if rec == nil || rec["finish_reason"] != "length" {
		t.Fatalf("a cut-short answer was accepted silently: %v", rec)
	}
}

// mustClient is NewClient for a test whose Config names its fake server. The
// model and registry default to llmwiretest's synthetic chat model.
func mustClient(t testing.TB, cfg Config, hc *http.Client) *Client {
	t.Helper()
	if cfg.Model == "" {
		cfg.Model = llmwiretest.ChatModel
	}
	if cfg.Registry == nil {
		cfg.Registry = llmwiretest.Registry()
	}
	c, err := NewClient(cfg, hc)
	if err != nil {
		t.Fatalf("NewClient: %v", err)
	}
	return c
}
