package summarize

import (
	"context"
	"errors"

	"github.com/trick77/peeq/internal/videos"
	"github.com/trick77/toolkit/llmwire"
)

// Decider is the subset of llm.Client classification needs: one answer per
// question, in order, or an error. A refused question is an error too. The
// answers are stored and never asked again, so a failure that read as an
// answer would be permanent.
type Decider interface {
	Decide(ctx context.Context, input string, questions ...llmwire.Question) ([]llmwire.Answer, error)
}

// WithDecider sets what answers the category and subcategory questions.
// Without one they fail, and the videos stay unlabelled.
func WithDecider(d Decider) Option {
	return func(s *Summarizer) { s.decider = d }
}

func (s *Summarizer) decide(ctx context.Context, input string, questions ...llmwire.Question) ([]llmwire.Answer, error) {
	if s.decider == nil {
		return nil, errors.New("summarize: no decider configured")
	}
	return s.decider.Decide(ctx, input, questions...)
}

// Label is one label the decision model gave, with how likely it says it is.
type Label struct {
	// Key is a category id or a "category/id" subcategory key.
	Key         string
	Probability float64
}

// aboutNotMentions is the tie-break every classification question carries. A
// summary of a nuclear-weapons history or a UFO investigation is dense with
// Pentagon, Cold War and congressional vocabulary, and without it a model read
// that vocabulary as the topic and answered 'politics'.
const aboutNotMentions = "not by the institutions, agencies, countries or eras it mentions."

const categoryQuestion = "Which category is the video about? Classify by what the video is about, " + aboutNotMentions +
	" Choose the closest match even when the fit is imperfect."

// Classify picks the one category of allowed that a video fits best, from its
// title and its generated summary. Callers pass videos.ClassifiableCategories(),
// which excludes the 'uncategorized' fallback: the choice is forced on purpose,
// because a rough but real category is more useful in the Library than a
// bucket nobody browses.
func (s *Summarizer) Classify(ctx context.Context, title, summary string, allowed []videos.Category) (Label, error) {
	answer, err := s.askCategory(ctx, title, summary, allowed)
	if err != nil {
		return Label{}, err
	}
	return Label{Key: answer.Choice, Probability: optionProbability(answer, answer.Choice)}, nil
}

func (s *Summarizer) askCategory(ctx context.Context, title, summary string, allowed []videos.Category) (llmwire.Answer, error) {
	options := make([]llmwire.Option, len(allowed))
	for i, c := range allowed {
		options[i] = llmwire.Option{Value: c.ID, Description: describe(c.Label, c.Hint)}
	}
	answers, err := s.decide(ctx, videoInput(title, summary),
		llmwire.ChoiceQuestion("category", categoryQuestion, options...))
	if err != nil {
		return llmwire.Answer{}, err
	}
	return answers[0], nil
}

// optionProbability is what a choice answer gave the option value, 0 when it
// was not offered.
func optionProbability(a llmwire.Answer, value string) float64 {
	for _, o := range a.Options {
		if o.Value == value {
			return o.Probability
		}
	}
	return 0
}

func videoInput(title, summary string) string {
	return "TITLE: " + title + "\n\nSUMMARY:\n" + summary
}

// describe is a label with the hint that separates it from its neighbours.
func describe(label, hint string) string {
	if hint == "" {
		return label
	}
	return label + ": " + hint
}
