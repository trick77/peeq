package llm

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/trick77/toolkit/llmwire"
	"github.com/trick77/toolkit/llmwire/llmwiretest"
)

// The tests here assert what peeq ASKS for — which model, which reasoning
// intent, how long an answer may be — against llmwiretest's synthetic models.
// How a real model spells those on the wire is llmwire's to know and test.

// fakeClient is a Client on an llmwiretest fake, recording every request.
func fakeClient(t *testing.T, cfg Config) (*Client, *llmwiretest.Server) {
	t.Helper()
	srv := llmwiretest.NewServer(t)
	cfg.BaseURL, cfg.APIKey = srv.URL, "k"
	if cfg.Logger == nil {
		cfg.Logger = discardLogger()
	}
	return mustClient(t, cfg, srv.Server.Client()), srv
}

func complete(ctx context.Context, t *testing.T, c *Client) string {
	t.Helper()
	out, err := c.Complete(ctx, []Message{{Role: "user", Content: "hi"}})
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func TestComplete_sendsTheConfiguredModelAndReturnsContent(t *testing.T) {
	c, srv := fakeClient(t, Config{})
	if out := complete(context.Background(), t, c); out != llmwiretest.Reply {
		t.Fatalf("content = %q, want %q", out, llmwiretest.Reply)
	}
	last := srv.Last()
	if last.Path != "/chat/completions" {
		t.Errorf("path = %s", last.Path)
	}
	if got := last.Header.Get("Authorization"); got != "Bearer k" {
		t.Errorf("Authorization = %q", got)
	}
	if last.Model() != llmwiretest.ChatModel {
		t.Errorf("model = %q, want the configured %q", last.Model(), llmwiretest.ChatModel)
	}
	if !last.Stream() {
		t.Error("request did not stream")
	}
	if got := last.Reasoning(); got != "" {
		t.Errorf("reasoning = %q, want none sent by default (the model's default)", got)
	}
}

func TestComplete_reasoningIntentsReachTheWire(t *testing.T) {
	c, srv := fakeClient(t, Config{})
	for _, tc := range []struct {
		intent Reasoning
		want   string
	}{
		{ReasoningMinimal, llmwiretest.MinimalSent},
		{ReasoningBalanced, llmwiretest.BalancedSent},
	} {
		complete(WithReasoning(context.Background(), tc.intent), t, c)
		if got := srv.Last().Reasoning(); got != tc.want {
			t.Errorf("%s: reasoning sent = %q, want %q", tc.intent, got, tc.want)
		}
	}
}

// The cap a call sets is for its ANSWER; the reasoning allowance on top is the
// model profile's, added by llmwire for the level the intent resolved to.
func TestComplete_maxAnswerTokensAddsTheReasoningAllowance(t *testing.T) {
	c, srv := fakeClient(t, Config{})
	const n = 300
	for _, tc := range []struct {
		intent Reasoning
		want   int
	}{
		{ReasoningDefault, n + llmwire.DefaultReasoningOverhead},
		{ReasoningMinimal, n + llmwiretest.MinimalOverhead},
		{ReasoningBalanced, n + llmwiretest.BalancedOverhead},
	} {
		complete(WithMaxAnswerTokens(WithReasoning(context.Background(), tc.intent), n), t, c)
		if got, ok := srv.Last().MaxTokens(); !ok || got != tc.want {
			t.Errorf("%s: wire cap = %d (sent %v), want %d", tc.intent, got, ok, tc.want)
		}
	}
}

// ShortGate routes to the gate model and nothing else does; the reasoning
// intent is a separate choice and never moves a call.
func TestComplete_shortGateRoutesToTheGateModel(t *testing.T) {
	c, srv := fakeClient(t, Config{GateModel: llmwiretest.BudgetModel})
	complete(ShortGate(context.Background()), t, c)
	if got := srv.Last().Model(); got != llmwiretest.BudgetModel {
		t.Fatalf("gate call reached %q, want the gate model %q", got, llmwiretest.BudgetModel)
	}
	complete(WithReasoning(context.Background(), ReasoningMinimal), t, c)
	if got := srv.Last().Model(); got != llmwiretest.ChatModel {
		t.Fatalf("minimal reasoning moved the call to %q; only ShortGate picks the gate model", got)
	}
}

// Every model fact is llmwire's, so a model that cannot do what peeq asks of
// it is refused at construction, with the choices that would work.
func TestNewClient_refusesAModelThatCannotFillTheRole(t *testing.T) {
	reg := llmwiretest.Registry()
	for _, tc := range []struct {
		name string
		cfg  Config
		want []string
	}{
		{"no chat model", Config{}, []string{"BACKEND_CHAT_MODEL", llmwiretest.ChatModel}},
		// The budget model takes no json_object, which the key-points call needs.
		{"chat model lacks json", Config{Model: llmwiretest.BudgetModel}, []string{"BACKEND_CHAT_MODEL", "json_object", llmwiretest.ChatModel}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tc.cfg.Registry, tc.cfg.BaseURL, tc.cfg.APIKey = reg, "http://127.0.0.1:1", "k"
			_, err := NewClient(tc.cfg, nil)
			if err == nil {
				t.Fatal("NewClient accepted it")
			}
			for _, w := range tc.want {
				if !strings.Contains(err.Error(), w) {
					t.Errorf("err = %q, want it to mention %q", err, w)
				}
			}
		})
	}
}

func TestComplete_pacesRequestsByInterval(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		io.WriteString(w, sseStream("ok", ""))
	}))
	defer srv.Close()

	c := mustClient(t, Config{BaseURL: srv.URL, RequestInterval: 100 * time.Millisecond}, srv.Client())
	start := time.Now()
	for i := 0; i < 2; i++ {
		if _, err := c.Complete(context.Background(), []Message{{Role: "user", Content: "hi"}}); err != nil {
			t.Fatalf("complete %d: %v", i, err)
		}
	}
	if elapsed := time.Since(start); elapsed < 100*time.Millisecond {
		t.Errorf("two paced calls took %v, want >= the 100ms interval between them", elapsed)
	}
}

// sseFinish streams one content delta and a custom finish_reason.
func sseFinish(content, reason string) string {
	return sseEvent(`{"choices":[{"delta":{"content":"`+content+`","role":"assistant"},"finish_reason":null,"index":0}]}`) +
		sseEvent(`{"choices":[{"delta":{"content":null},"finish_reason":"`+reason+`","index":0}],"usage":null}`) +
		sseEvent(doneMarker)
}

func finishServer(t *testing.T, reason string) *Client {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		io.WriteString(w, sseFinish("partial", reason))
	}))
	t.Cleanup(srv.Close)
	return mustClient(t, Config{BaseURL: srv.URL, Logger: discardLogger()}, srv.Client())
}

func TestComplete_failOnEarlyFinish(t *testing.T) {
	// content_filter under the flag → error, so a truncated answer is not
	// persisted (the summary call retries instead). Without the flag the
	// partial content is success — what every other caller relies on.
	broken := finishServer(t, "network_error")
	if _, err := broken.Complete(FailOnEarlyFinish(context.Background()), []Message{{Role: "user", Content: "hi"}}); err == nil || IsPromptFault(err) {
		t.Errorf("network_error: %v, want an error that is not the prompt's", err)
	}
	c := finishServer(t, "content_filter")
	if _, err := c.Complete(FailOnEarlyFinish(context.Background()), []Message{{Role: "user", Content: "hi"}}); !IsPromptFault(err) {
		t.Error("want an error when content_filter ends the answer under FailOnEarlyFinish")
	}
	if out, err := c.Complete(context.Background(), []Message{{Role: "user", Content: "hi"}}); err != nil || out != "partial" {
		t.Fatalf("without the flag: out=%q err=%v, want partial/nil", out, err)
	}
	// length is tolerated even under the flag: that cut is our own cap.
	lc := finishServer(t, "length")
	if out, err := lc.Complete(FailOnEarlyFinish(context.Background()), []Message{{Role: "user", Content: "hi"}}); err != nil || out != "partial" {
		t.Fatalf("length under flag: out=%q err=%v, want partial/nil", out, err)
	}
}

// FailOnCut also refuses a cut at our own cap: a reasoning model that spent
// the budget thinking does not cut the same way twice. A context-window
// finish stays tolerated: that prompt is too big every time.
func TestComplete_failOnCut(t *testing.T) {
	_, err := finishServer(t, "length").Complete(FailOnCut(context.Background()), []Message{{Role: "user", Content: "hi"}})
	if err == nil || !strings.Contains(err.Error(), "finish_reason=length") {
		t.Fatalf("length under FailOnCut: err=%v, want an error naming the cut", err)
	}
	out, err := finishServer(t, "model_context_window_exceeded").Complete(FailOnCut(context.Background()), []Message{{Role: "user", Content: "hi"}})
	if err != nil || out != "partial" {
		t.Fatalf("context-window cut under FailOnCut: out=%q err=%v, want partial/nil", out, err)
	}
}

// JSON mode is opt-in and off by default: the summary and Ask answers are prose.
func TestComplete_jsonObjectIsOptIn(t *testing.T) {
	c, srv := fakeClient(t, Config{})
	complete(context.Background(), t, c)
	if rf, present := srv.Last().Body["response_format"]; present {
		t.Fatalf("response_format sent without opting in: %v", rf)
	}
	complete(AsJSONObject(context.Background()), t, c)
	rf, _ := srv.Last().Body["response_format"].(map[string]any)
	if rf == nil || rf["type"] != "json_object" {
		t.Fatalf("response_format = %v, want type %q", srv.Last().Body["response_format"], "json_object")
	}
}
