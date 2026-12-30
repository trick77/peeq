package summarize

import (
	"context"
	"testing"

	"github.com/trick77/peeq/internal/llm"
	"github.com/trick77/peeq/internal/videos"
	"github.com/trick77/toolkit/llmwire"
	"github.com/trick77/toolkit/llmwire/llmwiretest"
)

// fakeDecider answers the classification steps through a real llm.Client on an
// llmwiretest fake: every video is 'ai' and 'ai/models' until srv is scripted
// otherwise. It counts the calls per step, and runs the step's fault first.
type fakeDecider struct {
	client *llm.Client
	srv    *llmwiretest.Server
	calls  map[string]int
	faults stepFaults
}

func newFakeDecider(t *testing.T) *fakeDecider {
	t.Helper()
	client, srv := newStubChat(t, "")
	srv.SetAnswer("category", llmwiretest.Choose("ai", 0.9))
	setSubcategories(srv, map[string]float64{"ai/models": 0.9})
	return &fakeDecider{client: client, srv: srv, calls: map[string]int{}}
}

// setSubcategories scripts every subcategory question: the given ones with
// their probability, all others with 0. An unscripted one would answer 1.
func setSubcategories(srv *llmwiretest.Server, likely map[string]float64) {
	for _, key := range videos.SubcategoryKeys() {
		srv.SetAnswer(key, llmwiretest.Predicate(likely[key]))
	}
}

func (d *fakeDecider) Decide(ctx context.Context, input string, questions ...llmwire.Question) ([]llmwire.Answer, error) {
	step := llm.CallFrom(ctx).Step
	d.calls[step]++
	if fault := d.faults[step]; fault != nil {
		if _, err := fault(); err != nil {
			return nil, err
		}
	}
	return d.client.Decide(ctx, input, questions...)
}
