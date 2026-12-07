package rag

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
	"time"

	"github.com/trick77/peeq/internal/llm"
	"github.com/trick77/ship/kit/waittest"
)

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

func (s *syncBuf) String() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.String()
}

// embedRecords runs one Embed against handler and returns the log records it
// produced, parsed from slog's JSON output.
func embedRecords(t *testing.T, handler http.HandlerFunc, inputs []string) ([]map[string]any, error) {
	t.Helper()
	srv := httptest.NewServer(handler)
	defer srv.Close()
	var buf bytes.Buffer
	log := slog.New(slog.NewJSONHandler(&buf, &slog.HandlerOptions{Level: slog.LevelDebug}))
	c := mustEmbedClient(t, EmbedConfig{BaseURL: srv.URL, Logger: log}, srv.Client())
	_, err := c.Embed(context.Background(), inputs)

	var recs []map[string]any
	for _, line := range strings.Split(strings.TrimSpace(buf.String()), "\n") {
		if line == "" {
			continue
		}
		var m map[string]any
		if jerr := json.Unmarshal([]byte(line), &m); jerr != nil {
			t.Fatalf("log line is not JSON: %q", line)
		}
		recs = append(recs, m)
	}
	return recs, err
}

func TestEmbed_logsUsageOnSuccess(t *testing.T) {
	recs, err := embedRecords(t, func(w http.ResponseWriter, _ *http.Request) {
		json.NewEncoder(w).Encode(map[string]any{
			"data":  []map[string]any{{"index": 0, "embedding": []float32{0.1}}},
			"usage": map[string]any{"prompt_tokens": 4200, "total_tokens": 4200},
		})
	}, []string{"a"})
	if err != nil {
		t.Fatal(err)
	}
	if len(recs) != 1 || recs[0]["msg"] != "embed: request done" {
		t.Fatalf("records = %v", recs)
	}
	if recs[0]["embed_tokens_in"] != "4.2k" || recs[0]["inputs"] != float64(1) {
		t.Errorf("record = %v", recs[0])
	}
	if _, ok := recs[0]["duration_ms"]; !ok {
		t.Errorf("record has no duration_ms: %v", recs[0])
	}
}

func TestEmbed_logsEveryFailurePath(t *testing.T) {
	cases := []struct {
		name    string
		handler http.HandlerFunc
		inputs  []string
		wantErr string
	}{
		{
			name:    "non-2xx",
			handler: func(w http.ResponseWriter, _ *http.Request) { http.Error(w, "boom", http.StatusBadGateway) },
			inputs:  []string{"a"},
			wantErr: "embedding failed with status 502",
		},
		{
			name:    "undecodable body",
			handler: func(w http.ResponseWriter, _ *http.Request) { io.WriteString(w, "not json") },
			inputs:  []string{"a"},
			wantErr: "decode embed response",
		},
		{
			name: "count mismatch",
			handler: func(w http.ResponseWriter, _ *http.Request) {
				json.NewEncoder(w).Encode(map[string]any{"data": []map[string]any{{"index": 0, "embedding": []float32{0.1}}}})
			},
			inputs:  []string{"a", "b"},
			wantErr: "embedding count mismatch",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			recs, err := embedRecords(t, tc.handler, tc.inputs)
			if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
				t.Fatalf("err = %v, want containing %q", err, tc.wantErr)
			}
			if len(recs) != 1 || recs[0]["msg"] != "embed: request failed" || recs[0]["level"] != "WARN" {
				t.Fatalf("records = %v", recs)
			}
			if _, ok := recs[0]["duration_ms"]; !ok {
				t.Errorf("record has no duration_ms: %v", recs[0])
			}
		})
	}
}

func TestEmbed_logsTheVideoIdentityFromTheContext(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		json.NewEncoder(w).Encode(map[string]any{
			"data": []map[string]any{{"index": 0, "embedding": []float32{0.1}}},
		})
	}))
	defer srv.Close()
	var buf bytes.Buffer
	log := slog.New(slog.NewJSONHandler(&buf, &slog.HandlerOptions{Level: slog.LevelDebug}))
	c := mustEmbedClient(t, EmbedConfig{BaseURL: srv.URL, Logger: log}, srv.Client())

	// The summarize worker embeds inside a step context carrying the video.
	ctx := llm.WithStep(llm.WithCall(context.Background(), llm.CallInfo{
		VideoID: "vid1", Title: "A Title", Channel: "A Channel",
	}), "embedding")
	if _, err := c.Embed(ctx, []string{"a"}); err != nil {
		t.Fatal(err)
	}
	var rec map[string]any
	if err := json.Unmarshal([]byte(strings.TrimSpace(buf.String())), &rec); err != nil {
		t.Fatalf("log is not one JSON line: %q", buf.String())
	}
	for k, want := range map[string]any{
		"video_id": "vid1", "title": "A Title", "channel": "A Channel", "step": "embedding",
	} {
		if rec[k] != want {
			t.Errorf("%s = %v, want %v", k, rec[k], want)
		}
	}
}

func TestEmbed_heartbeatsWhileWaiting(t *testing.T) {
	release := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		<-release
		json.NewEncoder(w).Encode(map[string]any{
			"data": []map[string]any{{"index": 0, "embedding": []float32{0.1}}},
		})
	}))
	defer srv.Close()
	var buf syncBuf
	log := slog.New(slog.NewJSONHandler(&buf, &slog.HandlerOptions{Level: slog.LevelDebug}))
	c := mustEmbedClient(t, EmbedConfig{
		BaseURL: srv.URL, Logger: log, HeartbeatInterval: 10 * time.Millisecond,
	}, srv.Client())

	ctx := llm.WithCall(context.Background(), llm.CallInfo{VideoID: "vid1", Title: "A Title"})
	done := make(chan error, 1)
	go func() {
		_, err := c.Embed(ctx, []string{"a"})
		done <- err
	}()
	func() {
		// Also when the wait fails the test: a held handler blocks srv.Close.
		defer close(release)
		waittest.For(t, "two heartbeats are logged", func() bool {
			select {
			case err := <-done:
				t.Fatalf("the call returned before two heartbeats are logged: %v", err)
			default:
			}
			return strings.Count(buf.String(), "embed: still waiting for response") >= 2
		})
	}()
	if err := waittest.Recv(t, "the released call returns", done); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(buf.String(), `"title":"A Title"`) {
		t.Errorf("heartbeat lost identity: %s", buf.String())
	}
}

func TestEmbed_heartbeatDisabledByNegativeInterval(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		time.Sleep(30 * time.Millisecond)
		json.NewEncoder(w).Encode(map[string]any{
			"data": []map[string]any{{"index": 0, "embedding": []float32{0.1}}},
		})
	}))
	defer srv.Close()
	var buf bytes.Buffer
	log := slog.New(slog.NewJSONHandler(&buf, &slog.HandlerOptions{Level: slog.LevelDebug}))
	c := mustEmbedClient(t, EmbedConfig{BaseURL: srv.URL, Logger: log, HeartbeatInterval: -1}, srv.Client())
	if _, err := c.Embed(context.Background(), []string{"a"}); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(buf.String(), "still waiting") {
		t.Fatalf("heartbeat fired despite being disabled: %s", buf.String())
	}
}

func TestEmbed_emptyInputMakesNoRequestAndNoLog(t *testing.T) {
	recs, err := embedRecords(t, func(_ http.ResponseWriter, _ *http.Request) {
		t.Error("no request expected for empty input")
	}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(recs) != 0 {
		t.Fatalf("records = %v", recs)
	}
}
