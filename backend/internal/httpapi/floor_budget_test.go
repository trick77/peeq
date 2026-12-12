package httpapi

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/trick77/peeq/internal/mcpserver"
	"github.com/trick77/peeq/internal/rag"
	"github.com/trick77/peeq/internal/videos"
	"github.com/trick77/ship/kit/waittest"
)

// slowFloorRag lets every AND rung through and holds the OR floor until its ctx
// ends, then fails the way sqlite does on an interrupt: an error that is not
// ctx.Err(). That is the production shape — the floor ran 23 s and took the
// whole search down with it.
type slowFloorRag struct {
	RagStore
}

func (f slowFloorRag) SearchFTSFiltered(ctx context.Context, match string, n int, flt rag.Filter) ([]rag.Hit, error) {
	if strings.Contains(match, " OR ") {
		<-ctx.Done()
		return nil, errors.New("sqlite3: interrupted")
	}
	return f.RagStore.SearchFTSFiltered(ctx, match, n, flt)
}

// slowFloorServer seeds v1, which the keyword rungs find, and v2, which only
// the vector lane finds.
func slowFloorServer(t *testing.T) *server {
	t.Helper()
	deps, _, ragStore := searchTestDepsWithStores(t)
	for _, v := range []videos.Video{{ID: "v1", URL: "u1", Title: "Cramp"}, {ID: "v2", URL: "u2", Title: "Hydration"}} {
		if err := deps.Videos.Upsert(v); err != nil {
			t.Fatal(err)
		}
	}
	seedChunks(t, ragStore, "v1", []rag.ChunkRow{{Ordinal: 0, Text: "the electrolytes you replace matter", StartSeconds: 10}})
	seedChunks(t, ragStore, "v2", []rag.ChunkRow{{Ordinal: 0, Text: "drink before the long ride", StartSeconds: 20}})
	return &server{
		rag:      slowFloorRag{RagStore: ragStore},
		videos:   deps.Videos,
		embedder: &fakeEmbedder{vec: dim1536(1.0)},
	}
}

func resultIDs(res mcpserver.SearchResult) []string {
	var ids []string
	for _, v := range res.Videos {
		ids = append(ids, v.Video.ID)
	}
	return ids
}

// The floor gets half of what is left of the tool deadline; the vector lane runs
// beside the ladder, so a floor that times out costs its own rows and nothing
// else.
func TestMCPSearchSurvivesASlowFloor(t *testing.T) {
	testee := slowFloorServer(t)
	ctx, cancel := context.WithTimeout(t.Context(), 4*time.Second)
	defer cancel()

	res, err := mcpLibrary{s: testee}.Search(ctx, mcpserver.SearchQuery{Text: "electrolytes replace", Videos: 10})

	if err != nil {
		t.Fatalf("search failed: %v", err)
	}
	if ctx.Err() != nil {
		t.Error("the floor ate the whole deadline")
	}
	ids := resultIDs(res)
	if !slices.Contains(ids, "v1") || !slices.Contains(ids, "v2") {
		t.Errorf("videos = %v, want v1 (keyword) and v2 (semantic)", ids)
	}
	if !res.KeywordPartial || res.KeywordFailed || res.SemanticDegraded {
		t.Errorf("notes: partial=%v failed=%v semanticDegraded=%v, want partial only",
			res.KeywordPartial, res.KeywordFailed, res.SemanticDegraded)
	}
}

// A caller giving up (loom's Stop) is not the ladder's budget running out. The
// rung reads err, and an empty search reports the cancel.
func TestAskLanesOuterCancelIsNotALadderTimeout(t *testing.T) {
	testee := slowFloorServer(t)
	testee.embedder = nil
	ctx, cancel := context.WithCancel(t.Context())
	time.AfterFunc(100*time.Millisecond, cancel)

	_, diag := testee.askLanes(ctx, "electrolytes zirconium", "", rag.Filter{}, nil)

	if diag.ftsTimedOut || !diag.ftsFailed {
		t.Errorf("timedOut=%v failed=%v, want a failure: the caller cancelled", diag.ftsTimedOut, diag.ftsFailed)
	}
	last := diag.rungs[len(diag.rungs)-1]
	if !strings.Contains(last, "=err/") {
		t.Errorf("last rung %q, want err", last)
	}

	ctx2, cancel2 := context.WithCancel(t.Context())
	time.AfterFunc(100*time.Millisecond, cancel2)
	if _, err := (mcpLibrary{s: testee}).Search(ctx2, mcpserver.SearchQuery{Text: "electrolytes zirconium", Videos: 10}); !errors.Is(err, context.Canceled) {
		t.Errorf("err = %v, want context.Canceled", err)
	}
}

// Ask (SSE) and /api/search carry no deadline: the floor is capped on its own,
// so a slow floor degrades there too instead of holding the reader.
func TestAskLanesCapsTheFloorWithoutADeadline(t *testing.T) {
	testee := slowFloorServer(t)
	testee.floorBudget = 200 * time.Millisecond

	// Ends an uncapped floor as a failure. Not a deadline: the floor would take
	// half of that as its budget and time out as if it had been capped.
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	defer time.AfterFunc(waittest.HangGuard, cancel).Stop()

	lanes, diag := testee.askLanes(ctx, "electrolytes replace", "", rag.Filter{}, nil)

	if !diag.ftsTimedOut || diag.ftsFailed {
		t.Errorf("timedOut=%v failed=%v, want a ladder timeout", diag.ftsTimedOut, diag.ftsFailed)
	}
	if last := diag.rungs[len(diag.rungs)-1]; !strings.HasPrefix(last, "w0.4=timeout/") {
		t.Errorf("last rung %q, want the floor marked timeout", last)
	}
	if !diag.semRaw.ran || diag.rawLane < 0 || len(lanes) < 2 {
		t.Errorf("semantic ran=%v rawLane=%d lanes=%d, want keyword + semantic", diag.semRaw.ran, diag.rawLane, len(lanes))
	}
}

// With almost nothing left of the deadline the floor is skipped, not started
// and cut at once. The minimum is raised rather than the deadline cut short, so
// the AND rungs cannot run into it first.
func TestAskLanesSkipsTheFloorWithNoTimeLeft(t *testing.T) {
	testee := slowFloorServer(t)
	testee.embedder = nil
	testee.floorMinimum = time.Hour

	_, diag := testee.askLanes(waittest.Context(t), "electrolytes replace", "", rag.Filter{}, nil)
	last := diag.rungs[len(diag.rungs)-1]
	if !diag.ftsTimedOut || last != "w0.4=skipped/0ms" {
		t.Errorf("timedOut=%v rungs=%v, want the floor skipped", diag.ftsTimedOut, diag.rungs)
	}
}

// The production minimum: half of the deadline at 250ms is used, under it the
// floor is skipped. On synctest's clock, so the boundary is exact.
func TestFloorBudgetForAtTheMinimum(t *testing.T) {
	const minimum = 250 * time.Millisecond
	for _, tc := range []struct {
		name string
		half time.Duration
		ok   bool
	}{
		{"just under", minimum - time.Nanosecond, false},
		{"at", minimum, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				ctx, cancel := context.WithTimeout(t.Context(), 2*tc.half)
				defer cancel()
				budget, ok := (&server{}).floorBudgetFor(ctx)
				if ok != tc.ok || budget != tc.half {
					t.Errorf("budget = %s, ok = %v, want %s, %v", budget, ok, tc.half, tc.ok)
				}
			})
		})
	}
}

// The relaxation pass reuses the vectors and still runs its KNN beside the
// ladder; neither pass bills a negative span.
func TestAskLanesReusesVectorsAcrossPasses(t *testing.T) {
	testee := slowFloorServer(t)
	testee.floorBudget = 200 * time.Millisecond
	emb := &countingEmbedder{fakeEmbedder: fakeEmbedder{vec: dim1536(1.0)}}
	testee.embedder = emb

	var qv queryVectors
	_, first := testee.askLanes(t.Context(), "electrolytes replace", "", rag.Filter{}, &qv)
	_, second := testee.askLanes(t.Context(), "electrolytes replace", "", rag.Filter{}, &qv)

	if emb.calls != 1 {
		t.Errorf("embedder called %d times, want 1: the second pass reuses the vectors", emb.calls)
	}
	for _, d := range []askDiag{first, second} {
		if d.vectorMs < 0 || !d.semRaw.ran {
			t.Errorf("vectorMs=%d ran=%v", d.vectorMs, d.semRaw.ran)
		}
	}
	if second.embedMs != 0 {
		t.Errorf("second pass embedMs = %d, want 0: nothing was embedded", second.embedMs)
	}
}

type countingEmbedder struct {
	fakeEmbedder
	calls int
}

func (c *countingEmbedder) Embed(ctx context.Context, inputs []string) ([][]float32, error) {
	c.calls++
	return c.fakeEmbedder.Embed(ctx, inputs)
}
