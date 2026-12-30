package summarize

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/trick77/peeq/internal/llm"
	"github.com/trick77/peeq/internal/videos"
	"github.com/trick77/toolkit/llmwire"
	"github.com/trick77/toolkit/llmwire/llmwiretest"
)

// A manual measurement, not a test of anything: how the configured decision
// model labels videos that already carry labels, and which subcategoryThreshold
// agrees best with them. Re-run it after changing BACKEND_DECISION_MODEL, the
// questions or the vocabulary.
//
// Skipped unless PEEQ_DECISION_COMPARE=1: it calls the real endpoint and costs
// real tokens, four requests per video. PEEQ_DECISION_VIDEOS is the absolute
// path of a JSON array of {id,title,summary,category,subcategories}, the
// subcategories as "category/id" keys, best first. From the repo root:
//
//	set -a; . ./.env; set +a
//	cd backend && PEEQ_DECISION_COMPARE=1 PEEQ_DECISION_VIDEOS=/path/videos.json go test ./internal/summarize/ -run TestCompareDecisions -v -timeout 30m

type labelledVideo struct {
	ID            string   `json:"id"`
	Title         string   `json:"title"`
	Summary       string   `json:"summary"`
	Category      string   `json:"category"`
	Subcategories []string `json:"subcategories"`
}

var compareThresholds = []float64{0.3, 0.4, 0.5, 0.6, 0.7, 0.8, 0.9}

func TestCompareDecisions(t *testing.T) {
	if os.Getenv("PEEQ_DECISION_COMPARE") != "1" {
		t.Skip("manual: set PEEQ_DECISION_COMPARE=1 (calls the real decision endpoint)")
	}
	raw, err := os.ReadFile(os.Getenv("PEEQ_DECISION_VIDEOS"))
	if err != nil {
		t.Fatalf("PEEQ_DECISION_VIDEOS: %v", err)
	}
	var vids []labelledVideo
	if err := json.Unmarshal(raw, &vids); err != nil {
		t.Fatalf("PEEQ_DECISION_VIDEOS: %v", err)
	}
	model := os.Getenv("BACKEND_DECISION_MODEL")
	if err := llm.RequireDecisionModel(nil, model); err != nil {
		t.Fatalf("%v — load .env first", err)
	}
	client, err := llm.NewClient(llm.Config{Model: os.Getenv("BACKEND_CHAT_MODEL"), DecisionModel: model}, nil)
	if err != nil {
		t.Fatalf("%v — load .env first", err)
	}
	fmt.Printf("decision model %s, %d videos\n", model, len(vids))
	compareDecisions(t.Context(), os.Stdout, New(client, WithDecider(client)), vids)
}

// compareDecisions labels every video twice and reports the agreement with its
// stored labels and between the two runs. The subcategories are asked under
// the stored category, so a category disagreement does not blur them.
func compareDecisions(ctx context.Context, out io.Writer, s *Summarizer, vids []labelledVideo) {
	var disagreements []string
	matched, stable, compared := 0, 0, 0
	type ratedVideo struct {
		stored []string
		runs   [2][]Label
	}
	var rated []ratedVideo
	for _, v := range vids {
		var categories [2]llmwire.Answer
		rv := ratedVideo{stored: v.Subcategories}
		var err error
		for run := range 2 {
			if categories[run], err = s.askCategory(ctx, v.Title, v.Summary, videos.ClassifiableCategories()); err != nil {
				break
			}
			if rv.runs[run], err = s.rateVideo(ctx, v.Title, v.Summary, v.Category); err != nil {
				break
			}
		}
		if err != nil {
			_, _ = fmt.Fprintf(out, "SKIPPED %s %q: %v\n", v.ID, v.Title, err)
			continue
		}
		compared++
		rated = append(rated, rv)
		first, second := categories[0], categories[1]
		if first.Choice == second.Choice {
			stable++
		}
		if first.Choice == v.Category {
			matched++
		}
		if first.Choice != v.Category || second.Choice != v.Category {
			line := fmt.Sprintf("  %s %q: stored %s", v.ID, v.Title, v.Category)
			for run, a := range categories {
				line += fmt.Sprintf(" | run %d chose %s at %.2f, stored at %.2f", run+1,
					a.Choice, optionProbability(a, a.Choice), optionProbability(a, v.Category))
			}
			disagreements = append(disagreements, line)
		}
	}

	_, _ = fmt.Fprintf(out, "category: %d of %d agree with the stored one (run 1), %d of %d the same in both runs\n",
		matched, compared, stable, compared)
	for _, line := range disagreements {
		_, _ = fmt.Fprintln(out, line)
	}
	if compared == 0 {
		return
	}

	_, _ = fmt.Fprintln(out, "subcategories (run 1 against the stored ones; same = both runs give the same set)")
	_, _ = fmt.Fprintln(out, "threshold  exact set  same first  overlap  labels/video  none  same")
	for _, threshold := range compareThresholds {
		var exact, first, none, same, labels int
		var overlap float64
		for _, rv := range rated {
			got, again := labelKeys(pickLabels(rv.runs[0], threshold)), labelKeys(pickLabels(rv.runs[1], threshold))
			share := setOverlap(got, rv.stored)
			overlap += share
			labels += len(got)
			if share == 1 {
				exact++
			}
			if slices.Equal(got[:min(1, len(got))], rv.stored[:min(1, len(rv.stored))]) {
				first++
			}
			if len(got) == 0 {
				none++
			}
			if setOverlap(got, again) == 1 {
				same++
			}
		}
		n := float64(compared)
		_, _ = fmt.Fprintf(out, "%9.2f  %9d  %10d  %7.2f  %12.2f  %4d  %4d\n",
			threshold, exact, first, overlap/n, float64(labels)/n, none, same)
	}
}

// setOverlap is the shared part of two label sets, 1 when they are equal.
func setOverlap(a, b []string) float64 {
	shared := 0
	for _, key := range a {
		if slices.Contains(b, key) {
			shared++
		}
	}
	union := len(a) + len(b) - shared
	if union == 0 {
		return 1
	}
	return float64(shared) / float64(union)
}

// The report itself, on the fake: a comparison that miscounts would settle the
// threshold on a wrong number.
func TestCompareDecisions_report(t *testing.T) {
	s, srv := newDeciding(t)
	srv.SetAnswer("category", llmwiretest.Choose("ai", 0.8))
	setSubcategories(srv, map[string]float64{"ai/models": 0.95, "ai/infra": 0.55, "tech/phones": 0.65})

	var out strings.Builder
	compareDecisions(context.Background(), &out, s, []labelledVideo{
		{ID: "a", Title: "Agrees", Category: "ai", Subcategories: []string{"ai/models"}},
		{ID: "b", Title: "Differs", Category: "tech", Subcategories: []string{"tech/phones", "tech/audio"}},
	})

	for _, want := range []string{
		"category: 1 of 2 agree with the stored one (run 1), 2 of 2 the same in both runs\n",
		`b "Differs": stored tech | run 1 chose ai at 0.80, stored at `,
		"     0.50          0           2     0.50          1.50     0     2\n",
		"     0.60          1           2     0.75          1.00     0     2\n",
		"     0.70          1           1     0.50          0.50     1     2\n",
	} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("report misses %q:\n%s", want, out.String())
		}
	}
	if n := len(srv.Requests()); n != 8 {
		t.Errorf("%d requests, want two runs of two decisions per video", n)
	}
}
