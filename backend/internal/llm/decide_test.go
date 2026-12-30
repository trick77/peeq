package llm

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/trick77/toolkit/llmwire"
	"github.com/trick77/toolkit/llmwire/llmwiretest"
)

func decide(c *Client) ([]llmwire.Answer, error) {
	return c.Decide(context.Background(), "a text",
		llmwire.PredicateQuestion("a", "Is it a?"), llmwire.PredicateQuestion("b", "Is it b?"))
}

func TestDecide_asksTheDecisionModelAndLogsTheCall(t *testing.T) {
	log, buf := capture()
	c, srv := fakeClient(t, Config{DecisionModel: llmwiretest.DecideModel, Logger: log})
	srv.SetAnswer("a", llmwiretest.Predicate(0.25))
	srv.SetAnswer("b", llmwiretest.Predicate(0.75))

	totals := &Totals{}
	answers, err := c.Decide(WithTotals(context.Background(), totals), "a text",
		llmwire.PredicateQuestion("a", "Is it a?"), llmwire.PredicateQuestion("b", "Is it b?"))
	if err != nil {
		t.Fatal(err)
	}
	if len(answers) != 2 || *answers[0].Probability != 0.25 || *answers[1].Probability != 0.75 {
		t.Fatalf("answers = %+v", answers)
	}
	last := srv.Last()
	if last.Path != "/decisions" || last.Model() != llmwiretest.DecideModel || last.Body["input"] != "a text" {
		t.Fatalf("request = %s %v", last.Path, last.Body)
	}
	// The totals are the chat model's spend, shown as such on the video.
	if got := totals.Snapshot(); got != (Usage{}) {
		t.Errorf("decision booked as chat spend: %+v", got)
	}
	rec := find(buf.records(t), "decision done")
	if rec == nil || rec["model"] != llmwiretest.DecideModel || rec["questions"] != float64(2) || rec["duration"] == nil {
		t.Errorf("done line = %v", rec)
	}
}

// The answers are persisted, so everything short of one usable answer per
// question is an error, a single refusal included.
func TestDecide_anythingShortOfEveryAnswerIsAnError(t *testing.T) {
	for name, tc := range map[string]struct {
		arrange func(*llmwiretest.Server)
		is      error
		says    string
	}{
		"server error": {func(s *llmwiretest.Server) { s.SetError(http.StatusInternalServerError, "boom") }, nil, "decision failed with status 500"},
		"rate limit":   {func(s *llmwiretest.Server) { s.SetError(http.StatusTooManyRequests, "slow") }, llmwire.ErrRateLimited, "decision failed with status 429"},
		"wrong shape":  {func(s *llmwiretest.Server) { s.SetAnswer("b", llmwiretest.Choose("x", 1)) }, llmwire.ErrResponseShape, ""},
		"one refusal":  {func(s *llmwiretest.Server) { s.SetAnswer("b", llmwiretest.Refuse()) }, ErrDecisionRefused, ""},
	} {
		t.Run(name, func(t *testing.T) {
			log, buf := capture()
			c, srv := fakeClient(t, Config{DecisionModel: llmwiretest.DecideModel, Logger: log})
			tc.arrange(srv)
			answers, err := decide(c)
			if err == nil || answers != nil {
				t.Fatalf("answers = %v, err = %v; want only an error", answers, err)
			}
			if tc.is != nil && !errors.Is(err, tc.is) {
				t.Errorf("err = %v, want it to be %v", err, tc.is)
			}
			if !strings.Contains(err.Error(), tc.says) {
				t.Errorf("err = %q, want %q", err, tc.says)
			}
			if rec := find(buf.records(t), "decision failed"); rec == nil || rec["err"] == nil {
				t.Errorf("failure not logged: %v", rec)
			}
		})
	}
}

// The caller sets no deadline and the call cap is minutes long, so only the
// decision's own bound can end this.
func TestDecide_aStalledEndpointIsAbandoned(t *testing.T) {
	c, srv := fakeClient(t, Config{DecisionModel: llmwiretest.DecideModel, HeaderTimeout: 50 * time.Millisecond, CallTimeout: time.Hour})
	_, release := srv.Hold()
	defer release()

	done := make(chan error, 1)
	go func() {
		_, err := decide(c)
		done <- err
	}()
	select {
	case err := <-done:
		if err == nil {
			t.Fatal("a call nobody answered succeeded")
		}
	case <-time.After(30 * time.Second):
		t.Fatal("still waiting for a stalled endpoint")
	}
}

func TestDecide_withoutADecisionModelIsAnError(t *testing.T) {
	c, srv := fakeClient(t, Config{})
	if _, err := decide(c); err == nil {
		t.Fatal("no error from a client that has no decision model")
	}
	if n := len(srv.Requests()); n != 0 {
		t.Fatalf("%d requests sent", n)
	}
}

func TestRequireDecisionModel_namesTheVariableAndTheChoices(t *testing.T) {
	reg := llmwiretest.Registry()
	for name, id := range map[string]string{
		"unset": "", "unknown": "no-such-model", "chat model": llmwiretest.ChatModel, "embeddings model": llmwiretest.EmbedModel,
	} {
		t.Run(name, func(t *testing.T) {
			err := RequireDecisionModel(reg, id)
			if err == nil {
				t.Fatal("accepted")
			}
			for _, want := range []string{"BACKEND_DECISION_MODEL", id, llmwiretest.DecideModel} {
				if !strings.Contains(err.Error(), want) {
					t.Errorf("err = %q, want it to mention %q", err, want)
				}
			}
			if id == "" {
				return
			}
			_, err = NewClient(Config{Model: llmwiretest.ChatModel, DecisionModel: id, Registry: reg, BaseURL: "http://127.0.0.1:1", APIKey: "k"}, nil)
			if err == nil || !strings.Contains(err.Error(), "BACKEND_DECISION_MODEL") {
				t.Errorf("NewClient err = %v", err)
			}
		})
	}
	if err := RequireDecisionModel(reg, llmwiretest.DecideModel); err != nil {
		t.Fatal(err)
	}
}
