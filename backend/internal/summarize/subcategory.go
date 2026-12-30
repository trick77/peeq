package summarize

import (
	"cmp"
	"context"
	"slices"
	"strconv"
	"strings"

	"github.com/trick77/peeq/internal/videos"
	"github.com/trick77/toolkit/llmwire"
)

// subcategoryThreshold is how likely a subcategory must be to be kept.
// PROVISIONAL: the coin-flip point, not a measurement. Settle it with
// TestCompareDecisions, which reports the agreement at several thresholds.
const subcategoryThreshold = 0.5

// ClassifySubcategories labels a video with up to videos.MaxSubcategories of
// its own category's subcategories, from the title and the short summary, best
// first. None is an answer: nothing fits. A category without subcategories
// ('uncategorized') needs no call.
func (s *Summarizer) ClassifySubcategories(ctx context.Context, title, summary, category string) ([]Label, error) {
	rated, err := s.rateVideo(ctx, title, summary, category)
	return pickLabels(rated, subcategoryThreshold), err
}

func (s *Summarizer) rateVideo(ctx context.Context, title, summary, category string) ([]Label, error) {
	return s.rate(ctx, "video", videoInput(title, summary), videos.SubcategoriesFor(category))
}

// ClassifyChannelSubcategories labels a channel with up to
// videos.MaxSubcategories keys from the whole vocabulary — a channel spans
// what its videos span, so its labels may cross categories — from its name,
// description and recent titles.
func (s *Summarizer) ClassifyChannelSubcategories(ctx context.Context, name, description string, titles []string) ([]Label, error) {
	var b strings.Builder
	b.WriteString("CHANNEL: " + name)
	if d := strings.TrimSpace(description); d != "" {
		b.WriteString("\n\nDESCRIPTION:\n" + d)
	}
	if len(titles) > 0 {
		b.WriteString("\n\nRECENT VIDEO TITLES:")
		for _, t := range titles {
			b.WriteString("\n- " + t)
		}
	}
	rated, err := s.rate(ctx, "channel", b.String(), videos.Subcategories)
	return pickLabels(rated, subcategoryThreshold), err
}

// mainQuestion names the choice that orders the labels. The first label is the
// primary one, and the yes/no answers cannot pick it: clear ones all sit at 1.
const mainQuestion = "main_subcategory"

// rate asks, in one request, how likely each of allowed is for the subject
// ("video" or "channel") that input describes, and which one it is mainly
// about. The labels come back best first by that choice, then by their own
// probability.
func (s *Summarizer) rate(ctx context.Context, subject, input string, allowed []videos.Subcategory) ([]Label, error) {
	if len(allowed) == 0 {
		return nil, nil
	}
	questions := make([]llmwire.Question, len(allowed), len(allowed)+1)
	var options []llmwire.Option
	for i, sc := range allowed {
		questions[i] = llmwire.PredicateQuestion(sc.Key(), subcategoryStatement(subject, sc))
		if sc.ID != videos.OtherSubcategory {
			options = append(options, llmwire.Option{Value: sc.Key(),
				Description: videos.CategoryLabel(sc.Category) + ", " + describe(sc.Label, sc.Hint)})
		}
	}
	if len(options) > 1 {
		questions = append(questions, llmwire.ChoiceQuestion(mainQuestion,
			"Which subcategory is the "+subject+" mainly about? Judge by what it is about, "+aboutNotMentions, options...))
	}
	answers, err := s.decide(ctx, input, questions...)
	if err != nil {
		return nil, err
	}
	rated := make([]Label, len(allowed))
	for i, a := range answers[:len(allowed)] {
		rated[i] = Label{Key: a.Name, Probability: *a.Probability}
	}
	var main llmwire.Answer
	if len(answers) > len(allowed) {
		main = answers[len(allowed)]
	}
	slices.SortStableFunc(rated, func(a, b Label) int {
		return cmp.Or(
			cmp.Compare(optionProbability(main, b.Key), optionProbability(main, a.Key)),
			cmp.Compare(b.Probability, a.Probability))
	})
	return rated, nil
}

// subcategoryStatement is the statement whose truth decides a subcategory.
// Each question stands alone, so 'other' has to name the siblings it is the
// alternative to.
func subcategoryStatement(subject string, sc videos.Subcategory) string {
	category := videos.CategoryLabel(sc.Category)
	judge := " Judge by what the " + subject + " is about, " + aboutNotMentions
	if sc.ID != videos.OtherSubcategory {
		return "The " + subject + " is substantially about this subcategory of " + category + ": " +
			describe(sc.Label, sc.Hint) + "." + judge
	}
	var siblings []string
	for _, sib := range videos.SubcategoriesFor(sc.Category) {
		if sib.ID != videos.OtherSubcategory {
			siblings = append(siblings, sib.Label)
		}
	}
	return "The " + subject + " is substantially about " + category +
		", but about none of these subcategories of it: " + strings.Join(siblings, "; ") + "." + judge
}

// pickLabels keeps the rated labels at or above threshold, in rate's order, at
// most videos.MaxSubcategories. An 'other' counts only when nothing else
// reached the threshold: asked on its own it can be likely beside a real one.
func pickLabels(rated []Label, threshold float64) []Label {
	var fits, others []Label
	for _, l := range rated {
		switch {
		case l.Probability < threshold:
		case strings.HasSuffix(l.Key, "/"+videos.OtherSubcategory):
			others = append(others, l)
		default:
			fits = append(fits, l)
		}
	}
	if len(fits) == 0 {
		fits = others
	}
	return fits[:min(len(fits), videos.MaxSubcategories)]
}

func labelKeys(labels []Label) []string {
	var keys []string
	for _, l := range labels {
		keys = append(keys, l.Key)
	}
	return keys
}

// labelAttrs renders labels for a log line, the probabilities in their order.
func labelAttrs(labels []Label) []any {
	probabilities := make([]string, len(labels))
	for i, l := range labels {
		probabilities[i] = strconv.FormatFloat(l.Probability, 'f', 2, 64)
	}
	return []any{"subcategories", strings.Join(labelKeys(labels), ","), "probabilities", strings.Join(probabilities, ",")}
}
