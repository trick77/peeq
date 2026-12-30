package summarize

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"testing"

	"github.com/trick77/peeq/internal/llm"
	"github.com/trick77/peeq/internal/videos"
	"github.com/trick77/toolkit/llmwire"
	"github.com/trick77/toolkit/llmwire/llmwiretest"
)

// newDeciding is a Summarizer whose chat side fails the test: classification
// has no LLM path.
func newDeciding(t *testing.T) (*Summarizer, *llmwiretest.Server) {
	t.Helper()
	client, srv := newStubChat(t, "")
	return New(failCompleter{t}, WithDecider(client)), srv
}

// sentQuestions is the last request's questions as they went out.
func sentQuestions(t *testing.T, srv *llmwiretest.Server) []map[string]any {
	t.Helper()
	raw, _ := srv.Last().Body["questions"].([]any)
	out := make([]map[string]any, len(raw))
	for i, q := range raw {
		out[i], _ = q.(map[string]any)
	}
	return out
}

func TestClassify_asksOneChoiceOverTheCategories(t *testing.T) {
	s, srv := newDeciding(t)
	srv.SetAnswer("category", llmwiretest.Choose("sports", 0.7))

	got, err := s.Classify(context.Background(), "Is aero worth it?", "A cycling video.", videos.ClassifiableCategories())
	if err != nil {
		t.Fatal(err)
	}
	if got.Key != "sports" || got.Probability != 0.7 {
		t.Fatalf("label = %+v, want sports at 0.7", got)
	}

	last := srv.Last()
	if last.Model() != llmwiretest.DecideModel {
		t.Errorf("asked %q, want the decision model", last.Model())
	}
	if last.Body["input"] != "TITLE: Is aero worth it?\n\nSUMMARY:\nA cycling video." {
		t.Errorf("input = %q", last.Body["input"])
	}
	qs := sentQuestions(t, srv)
	if len(qs) != 1 || qs[0]["type"] != "choice" {
		t.Fatalf("questions = %v, want one choice", qs)
	}
	instructions, _ := qs[0]["instructions"].(string)
	for _, want := range []string{"not by the institutions, agencies, countries or eras it mentions", "closest match even when the fit is imperfect"} {
		if !strings.Contains(instructions, want) {
			t.Errorf("instructions miss %q: %q", want, instructions)
		}
	}
	descriptions := map[string]any{}
	choices, _ := qs[0]["choices"].([]any)
	for _, c := range choices {
		o, _ := c.(map[string]any)
		value, _ := o["value"].(string)
		descriptions[value] = o["description"]
	}
	if len(choices) != len(videos.ClassifiableCategories()) {
		t.Errorf("%d choices offered, want every classifiable category", len(choices))
	}
	if _, offered := descriptions[videos.UncategorizedCategory]; offered {
		t.Error("the fallback was offered as an answer")
	}
	if got := descriptions["sports"]; got != "Sports & Fitness: athletics, cycling, running, gym, training and race coverage" {
		t.Errorf("hinted option described as %q", got)
	}
	if got := descriptions["gaming"]; got != "Gaming" {
		t.Errorf("unhinted option described as %q, want the bare label", got)
	}
}

// unusable is every way a decision can fail to answer, scripted for the
// question of that name. The answers are stored for good, so each must be an
// error and never read as "uncategorized" or "nothing fits".
var unusable = map[string]func(srv *llmwiretest.Server, question string){
	"server error": func(srv *llmwiretest.Server, _ string) { srv.SetError(http.StatusInternalServerError, "boom") },
	"refusal":      func(srv *llmwiretest.Server, q string) { srv.SetAnswer(q, llmwiretest.Refuse()) },
	"wrong shape":  func(srv *llmwiretest.Server, q string) { srv.SetAnswer(q, llmwiretest.Rate(0.5, 0.5)) },
}

func TestClassification_anUnusableAnswerIsAnError(t *testing.T) {
	ctx := context.Background()
	for name, breakIt := range unusable {
		t.Run(name, func(t *testing.T) {
			s, srv := newDeciding(t)
			breakIt(srv, "category")
			breakIt(srv, "ai/models")
			if got, err := s.Classify(ctx, "T", "S", videos.ClassifiableCategories()); err == nil || got != (Label{}) {
				t.Errorf("category = %+v, %v", got, err)
			}
			// The other questions of the same request are answered. That must
			// not carry the unanswered one.
			if got, err := s.ClassifySubcategories(ctx, "T", "S", "ai"); err == nil || got != nil {
				t.Errorf("video labels = %v, %v", got, err)
			}
			if got, err := s.ClassifyChannelSubcategories(ctx, "C", "", nil); err == nil || got != nil {
				t.Errorf("channel labels = %v, %v", got, err)
			}
		})
	}
	s, srv := newDeciding(t)
	srv.SetAnswer("category", llmwiretest.Refuse())
	if _, err := s.Classify(ctx, "T", "S", videos.ClassifiableCategories()); !errors.Is(err, llm.ErrDecisionRefused) {
		t.Errorf("err = %v, want the refusal named", err)
	}
	if _, err := New(failCompleter{t}).Classify(ctx, "T", "S", videos.ClassifiableCategories()); err == nil {
		t.Error("no error without a decider")
	}
}

// Every call is one request, so the vocabulary has to fit the limits of every
// decision model an operator may configure.
func TestClassification_fitsEveryDecisionModelsLimits(t *testing.T) {
	reg, checked := llmwire.Default(), 0
	for _, id := range reg.Models() {
		p, err := reg.Lookup(id)
		if err != nil || p.Endpoint != llmwire.EndpointDecisions {
			continue
		}
		checked++
		// The channel call asks one more, which it is mainly about.
		if limit, asked := p.Decision.MaxQuestions, len(videos.Subcategories)+1; limit > 0 && asked > limit {
			t.Errorf("%s takes %d questions, the channel call asks %d", id, limit, asked)
		}
		offered := max(len(videos.ClassifiableCategories()), len(videos.Subcategories))
		if limit := p.Decision.MaxOptions; limit > 0 && offered > limit {
			t.Errorf("%s takes %d options, a call may offer %d", id, limit, offered)
		}
	}
	if checked == 0 {
		t.Fatal("llmwire ships no decision model")
	}
}
