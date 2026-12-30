package summarize

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/trick77/peeq/internal/channels"
	"github.com/trick77/peeq/internal/llm"
	"github.com/trick77/peeq/internal/videos"
	"github.com/trick77/toolkit/llmwire"
	"github.com/trick77/toolkit/llmwire/llmwiretest"
)

// subcatDecider records the step of every call, and fails or refuses a video
// whose title says so.
type subcatDecider struct {
	*fakeDecider
	steps []string
}

func (d *subcatDecider) Decide(ctx context.Context, input string, questions ...llmwire.Question) ([]llmwire.Answer, error) {
	d.steps = append(d.steps, llm.CallFrom(ctx).Step)
	setSubcategories(d.srv, map[string]float64{"sports/cycling": 0.9, "tech/wearables": 0.8})
	switch {
	case strings.HasPrefix(input, "TITLE: v-poison"):
		return nil, errors.New("boom")
	case strings.HasPrefix(input, "TITLE: v-refused"):
		d.srv.SetAnswer("sports/running", llmwiretest.Refuse())
	}
	return d.fakeDecider.Decide(ctx, input, questions...)
}

func TestIdleSweep_subcategorizesVideosThenChannelsThenRests(t *testing.T) {
	h := newWorkerHarness(t)
	ch := channels.New(h.db)
	ctx := context.Background()
	if err := ch.Upsert(channels.Channel{ID: "UCgcn", Name: "GCN", Description: "Cycling."}); err != nil {
		t.Fatal(err)
	}
	if err := ch.MarkAdded("UCgcn", "2026-07-20 10:00:00"); err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{"v-ok", "v-poison", "v-refused"} {
		if err := h.videos.Upsert(videos.Video{ID: id, URL: "u-" + id, Title: id + " title", ChannelID: "UCgcn"}); err != nil {
			t.Fatal(err)
		}
		if _, err := h.db.Exec(`UPDATE videos SET status='downloaded', summary='s' WHERE id=?`, id); err != nil {
			t.Fatal(err)
		}
		if err := h.videos.SetCategory(id, "sports"); err != nil {
			t.Fatal(err)
		}
	}

	decider := &subcatDecider{fakeDecider: h.decider}
	now := time.Date(2026, 10, 26, 12, 0, 0, 0, time.UTC)
	w := NewWorker(WorkerDeps{
		Jobs: h.jobs, Videos: h.videos, Channels: ch, Rag: h.rag,
		Summarizer: New(failCompleter{t}, WithDecider(decider)), Embedder: fakeWorkerEmbedder{dim: 1536},
		EmbedModel: "test-model", EmbedDim: 1536, Now: func() time.Time { return now },
	})

	// Four working turns: the three videos (two give no answer and are
	// parked), then the channel.
	for i := range 4 {
		if did, err := w.processOne(ctx); err != nil || !did {
			t.Fatalf("turn %d: did=%v err=%v", i, did, err)
		}
	}
	if got, _ := h.videos.SubcategoriesCtx(ctx, "v-ok"); !slices.Equal(got, []string{"sports/cycling"}) {
		t.Fatalf("v-ok = %v", got)
	}
	if got, _ := h.videos.SubcategoriesCtx(ctx, "v-poison"); len(got) != 0 {
		t.Fatalf("v-poison = %v, want none", got)
	}
	// Neither non-answer is recorded as "nothing fits": a fresh process (no
	// parked ids) is offered both again.
	var owed int
	if err := h.db.QueryRow(`SELECT count(*) FROM videos v WHERE id IN ('v-poison','v-refused')
		AND NOT EXISTS (SELECT 1 FROM video_subcategory_state s WHERE s.video_id = v.id)`).Scan(&owed); err != nil || owed != 2 {
		t.Fatalf("unanswered videos still owed = %d (%v), want 2", owed, err)
	}
	keys, manual, _ := ch.Subcategories(ctx, "UCgcn")
	if manual || !slices.Equal(keys, []string{"sports/cycling", "tech/wearables"}) {
		t.Fatalf("channel = %v manual=%v", keys, manual)
	}

	// Nothing left (the poison video is parked): idle, and the empty pass
	// rests the sweep instead of rescanning every poll.
	if did, err := w.processOne(ctx); err != nil || did {
		t.Fatalf("drained turn: did=%v err=%v", did, err)
	}
	if err := h.videos.SetCategory("v-ok", "tech"); err != nil {
		t.Fatal(err)
	}
	before := len(decider.steps)
	if did, _ := w.processOne(ctx); did || len(decider.steps) != before {
		t.Fatalf("swept during the idle hold: did=%v calls=%v", did, decider.steps[before:])
	}
	now = now.Add(subcategoryIdleHold + time.Second)
	if did, err := w.processOne(ctx); err != nil || !did {
		t.Fatalf("after the hold: did=%v err=%v", did, err)
	}
	if last := decider.steps[len(decider.steps)-1]; last != "subcategories" {
		t.Fatalf("calls = %v; the re-categorized video should be asked again", decider.steps)
	}
}
