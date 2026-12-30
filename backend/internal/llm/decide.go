package llm

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/trick77/ship/kit/logging"
	"github.com/trick77/toolkit/llmwire"
)

// ErrDecisionRefused is a decision whose model declined at least one question.
var ErrDecisionRefused = errors.New("the decision model refused a question")

// RequireDecisionModel checks id for the decision role, like requireModel for
// the chat roles. Exported because a Client may be built without one (the Ask
// client asks no decisions), so the boot check is the caller's. A nil reg is
// llmwire's default.
func RequireDecisionModel(reg *llmwire.Registry, id string) error {
	const envVar = "BACKEND_DECISION_MODEL"
	if reg == nil {
		reg = llmwire.Default()
	}
	if id == "" {
		return fmt.Errorf("%s is required; valid choices are %s", envVar, strings.Join(reg.DecisionModels(), ", "))
	}
	if _, err := reg.RequireDecision(id); err != nil {
		return fmt.Errorf("%s: %w", envVar, err)
	}
	return nil
}

// Decide asks the decision model every question about input and returns one
// answer each, in the order asked. Callers persist what comes back, so
// anything less is an error: a failed call, a reply that does not answer
// exactly the questions asked, and a refusal of even one of them.
//
// It shares the pacing of the chat calls. Its tokens are logged here and stay
// out of Totals, which is the chat model's spend.
func (c *Client) Decide(ctx context.Context, input string, questions ...llmwire.Question) ([]llmwire.Answer, error) {
	if c.decisionModel == "" {
		return nil, errors.New("decide: this client has no decision model")
	}
	info := CallFrom(ctx)
	pacedFor, err := c.pace(ctx)
	if err != nil {
		return nil, err
	}
	if pacedFor >= pacedLogThreshold {
		c.log.Debug("paced", append(info.LogAttrs(), "waited", pacedFor)...)
	}

	started := time.Now()
	stop := StartHeartbeat(ctx, c.log, c.heartbeat, "still waiting for decision", info.LogAttrs()...)
	defer stop()

	// Not streamed, so llmwire would bound it by the chat call's cap: a stalled
	// endpoint would hold the one summarize worker for that long. The answer
	// comes with the headers, so their bound is the right one.
	callCtx, cancel := context.WithTimeout(ctx, c.decideTimeout)
	defer cancel()
	resp, warnings, err := c.wire.Decide(callCtx, llmwire.DecideRequest{
		Model: c.decisionModel, Input: input, Questions: questions,
	})
	for _, w := range warnings {
		c.log.Debug("wire warning", append(info.LogAttrs(),
			"kind", string(w.Kind), "feature", w.Feature, "details", w.Details)...)
	}
	if err != nil {
		err = decisionError(err)
	} else {
		err = refusal(resp.Answers)
	}
	attrs := append(info.LogAttrs(), "model", c.decisionModel, "questions", len(questions), "duration", time.Since(started))
	if err != nil {
		c.log.Warn("decision failed", append(attrs, logging.Err(err))...)
		return nil, err
	}
	c.log.Debug("decision done", append(attrs,
		"tokens_in", llmwire.Tokens(resp.Usage.Input.Total),
		"tokens_cached", llmwire.Tokens(resp.Usage.Input.CacheRead))...)
	return resp.Answers, nil
}

func refusal(answers []llmwire.Answer) error {
	refused := 0
	for _, a := range answers {
		if a.Refused {
			refused++
		}
	}
	if refused > 0 {
		return fmt.Errorf("%w (%d of %d)", ErrDecisionRefused, refused, len(answers))
	}
	return nil
}

// decisionError is chatError for a decision.
func decisionError(err error) error {
	var apiErr *llmwire.APIError
	if errors.As(err, &apiErr) && apiErr.StatusCode != 0 {
		return Rephrase(err, fmt.Sprintf("decision failed with status %d: %s", apiErr.StatusCode, apiErr.Message))
	}
	return fmt.Errorf("decide: %w", err)
}
