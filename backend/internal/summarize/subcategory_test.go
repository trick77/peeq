package summarize

import (
	"context"
	"slices"
	"strings"
	"testing"

	"github.com/trick77/peeq/internal/videos"
	"github.com/trick77/toolkit/llmwire/llmwiretest"
)

func TestClassifySubcategories_asksOnePredicatePerSubcategory(t *testing.T) {
	s, srv := newDeciding(t)
	setSubcategories(srv, map[string]float64{"sports/fitness": 0.8, "sports/cycling": 0.95})

	got, err := s.ClassifySubcategories(context.Background(), "Watts", "A training video.", "sports")
	if err != nil {
		t.Fatal(err)
	}
	if want := []Label{{"sports/cycling", 0.95}, {"sports/fitness", 0.8}}; !slices.Equal(got, want) {
		t.Fatalf("labels = %v, want %v", got, want)
	}

	if n := len(srv.Requests()); n != 1 {
		t.Errorf("%d requests, want one", n)
	}
	if input := srv.Last().Body["input"]; input != "TITLE: Watts\n\nSUMMARY:\nA training video." {
		t.Errorf("input = %q", input)
	}
	var want []string
	for _, sc := range videos.SubcategoriesFor("sports") {
		want = append(want, sc.Key())
	}
	if names := srv.Last().Questions(); !slices.Equal(names, append(want, mainQuestion)) {
		t.Fatalf("asked %v, want only the category's own %v and the main one", names, want)
	}
	for _, q := range sentQuestions(t, srv)[:len(want)] {
		instructions, _ := q["instructions"].(string)
		if q["type"] != "predicate" || !strings.Contains(instructions, "Sports & Fitness") || !strings.Contains(instructions, aboutNotMentions) {
			t.Errorf("question = %v", q)
		}
		switch q["name"] {
		case "sports/cycling":
			if !strings.Contains(instructions, "Cycling: racing, training, bike fitting, bikes and gear.") {
				t.Errorf("hint missing: %q", instructions)
			}
		case "sports/other":
			// Asked on its own, so it has to say what it is the alternative to.
			if !strings.Contains(instructions, "none of these") || !strings.Contains(instructions, "Cycling; Running; Fitness") {
				t.Errorf("'other' does not name its siblings: %q", instructions)
			}
		}
	}
}

// Clear yes/no answers all sit at 1, so without the choice the order of the
// vocabulary would pick the primary label and what the cap drops.
func TestClassifyChannelSubcategories_theMainOneLeadsATie(t *testing.T) {
	s, srv := newDeciding(t)
	setSubcategories(srv, map[string]float64{"ai/models": 1, "ai/infra": 1, "sports/cycling": 1, "tech/wearables": 1})
	srv.SetAnswer(mainQuestion, llmwiretest.Choose("tech/wearables", 0.9))

	got, err := s.ClassifyChannelSubcategories(context.Background(), "C", "", nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != videos.MaxSubcategories || got[0] != (Label{"tech/wearables", 1}) {
		t.Fatalf("labels = %v, want tech/wearables first of %d", got, videos.MaxSubcategories)
	}

	// The choice orders, it does not admit: below the threshold stays out.
	setSubcategories(srv, map[string]float64{"ai/models": 1})
	if got, err = s.ClassifyChannelSubcategories(context.Background(), "C", "", nil); err != nil || !slices.Equal(labelKeys(got), []string{"ai/models"}) {
		t.Fatalf("labels = %v, %v", got, err)
	}
}

func TestPickLabels(t *testing.T) {
	for name, tc := range map[string]struct {
		rated []Label
		want  []string
	}{
		"at the threshold counts, below does not": {[]Label{{"ai/infra", 0.5}, {"ai/models", 0.499}}, []string{"ai/infra"}},
		"the first survive the cap, in order": {[]Label{{"ai/building", 0.6}, {"ai/models", 0.7}, {"ai/infra", 0.8}, {"ai/business", 0.9}},
			[]string{"ai/building", "ai/models", "ai/infra"}},
		"nothing fits":                       {[]Label{{"ai/infra", 0.1}, {"ai/other", 0.4}}, nil},
		"other yields to a real one":         {[]Label{{"ai/infra", 0.5}, {"ai/other", 0.99}}, []string{"ai/infra"}},
		"other when nothing else fits":       {[]Label{{"ai/infra", 0.4}, {"ai/other", 0.8}}, []string{"ai/other"}},
		"other yields across categories too": {[]Label{{"ai/other", 0.9}, {"tech/phones", 0.6}}, []string{"tech/phones"}},
	} {
		if got := labelKeys(pickLabels(tc.rated, 0.5)); !slices.Equal(got, tc.want) {
			t.Errorf("%s: %v, want %v", name, got, tc.want)
		}
	}
}

// A valid reply in which nothing reaches the threshold is an answer.
func TestClassifySubcategories_nothingFitsIsNoError(t *testing.T) {
	s, srv := newDeciding(t)
	setSubcategories(srv, nil)
	if got, err := s.ClassifySubcategories(context.Background(), "T", "S", "ai"); err != nil || len(got) != 0 {
		t.Fatalf("got %v, %v", got, err)
	}
}

func TestClassifySubcategories_noListNoCall(t *testing.T) {
	s, srv := newDeciding(t)
	got, err := s.ClassifySubcategories(context.Background(), "T", "S", videos.UncategorizedCategory)
	if err != nil || got != nil || len(srv.Requests()) != 0 {
		t.Fatalf("got %v, %v after %d requests", got, err, len(srv.Requests()))
	}
}

func TestClassifyChannelSubcategories_offersEveryKeyAndReadsTitles(t *testing.T) {
	s, srv := newDeciding(t)
	setSubcategories(srv, map[string]float64{"tech/wearables": 0.9, "sports/cycling": 0.7, "news/other": 0.95})

	got, err := s.ClassifyChannelSubcategories(context.Background(), "DC Rainmaker", "Sports tech reviews.",
		[]string{"Garmin Edge 1060 review", "Apple Watch Ultra 4"})
	if err != nil {
		t.Fatal(err)
	}
	if keys := labelKeys(got); !slices.Equal(keys, []string{"tech/wearables", "sports/cycling"}) {
		t.Fatalf("labels = %v", got)
	}
	if names := srv.Last().Questions(); !slices.Equal(names, append(videos.SubcategoryKeys(), mainQuestion)) {
		t.Fatalf("asked %d questions, want the whole vocabulary", len(names))
	}
	input, _ := srv.Last().Body["input"].(string)
	for _, want := range []string{"DC Rainmaker", "Sports tech reviews.", "- Garmin Edge 1060 review"} {
		if !strings.Contains(input, want) {
			t.Errorf("input misses %q: %q", want, input)
		}
	}
	if first, _ := sentQuestions(t, srv)[0]["instructions"].(string); !strings.HasPrefix(first, "The channel is ") {
		t.Errorf("question is not about the channel: %q", first)
	}
}
