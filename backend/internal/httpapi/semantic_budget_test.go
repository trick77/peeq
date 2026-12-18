package httpapi

import (
	"context"
	"errors"
	"testing"
	"testing/synctest"
	"time"

	"github.com/trick77/peeq/internal/mcpserver"
	"github.com/trick77/peeq/internal/rag"
	"github.com/trick77/ship/kit/waittest"
)

// stuckKNNRag is sqlite-vec on a cold disk: a KNN that does not react to its
// ctx ending. It returns only once release is closed. The keyword rungs wait
// for it to start, so the budget never ends before the embedding on a busy
// machine.
type stuckKNNRag struct {
	RagStore
	started chan struct{}
	release chan struct{}
}

func (f stuckKNNRag) RetrieveWithinFiltered(context.Context, []float32, int, float64, rag.Filter) ([]rag.Hit, error) {
	close(f.started)
	<-f.release
	return nil, errors.New("sqlite3: SQL logic error: chunks iter error")
}

func (f stuckKNNRag) SearchFTSFiltered(ctx context.Context, match string, n int, flt rag.Filter) ([]rag.Hit, error) {
	<-f.started
	return f.RagStore.SearchFTSFiltered(ctx, match, n, flt)
}

func stuckKNNServer(t *testing.T) (*server, stuckKNNRag) {
	t.Helper()
	testee := slowFloorServer(t)
	stuck := stuckKNNRag{
		RagStore: testee.rag.(slowFloorRag).RagStore,
		started:  make(chan struct{}),
		release:  make(chan struct{}),
	}
	t.Cleanup(func() { close(stuck.release) })
	testee.rag = stuck
	testee.semanticBudget = 200 * time.Millisecond
	return testee, stuck
}

// The production failure: the KNN outlived the tool deadline and the keyword
// hits, long there, were lost with it.
func TestMCPSearchSurvivesAStuckKNN(t *testing.T) {
	testee, _ := stuckKNNServer(t)
	ctx := waittest.Context(t)

	res, err := mcpLibrary{s: testee}.Search(ctx, mcpserver.SearchQuery{Text: "electrolytes replace", Videos: 10})

	if err != nil {
		t.Fatalf("search failed: %v", err)
	}
	if ids := resultIDs(res); len(ids) != 1 || ids[0] != "v1" {
		t.Errorf("videos = %v, want v1 from the keyword rungs", ids)
	}
	if !res.SemanticDegraded || !res.SemanticTimedOut || res.KeywordFailed || res.KeywordPartial {
		t.Errorf("notes: semanticDegraded=%v semanticTimedOut=%v failed=%v partial=%v, want a semantic timeout only",
			res.SemanticDegraded, res.SemanticTimedOut, res.KeywordFailed, res.KeywordPartial)
	}
}

// stuckEmbedder is an embedding endpoint that takes the call and never answers.
type stuckEmbedder struct {
	fakeEmbedder
}

func (*stuckEmbedder) Embed(ctx context.Context, _ []string) ([][]float32, error) {
	<-ctx.Done()
	return nil, ctx.Err()
}

// A hung embedding never reached the disk, so a second try is no faster: it is
// reported as unavailable, not as worth repeating.
func TestMCPSearchStuckEmbeddingIsNotWorthARetry(t *testing.T) {
	testee, stuck := stuckKNNServer(t)
	testee.rag = stuck.RagStore // its keyword rungs wait for a KNN that never starts here
	testee.embedder = &stuckEmbedder{}

	res, err := mcpLibrary{s: testee}.Search(waittest.Context(t), mcpserver.SearchQuery{Text: "electrolytes replace", Videos: 10})

	if err != nil {
		t.Fatalf("search failed: %v", err)
	}
	if len(res.Videos) != 1 || !res.SemanticDegraded || res.SemanticTimedOut {
		t.Errorf("videos=%d degraded=%v timedOut=%v, want the keyword hit, degraded, not timed out",
			len(res.Videos), res.SemanticDegraded, res.SemanticTimedOut)
	}
}

// Nothing from the keyword rungs and no answer from the vector half is not
// "no videos match".
func TestMCPSearchStuckKNNWithoutKeywordHitsIsATimeout(t *testing.T) {
	testee, _ := stuckKNNServer(t)

	_, err := mcpLibrary{s: testee}.Search(waittest.Context(t), mcpserver.SearchQuery{Text: "zirconium", Videos: 10})

	if !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("err = %v, want context.DeadlineExceeded", err)
	}
}

// lateKNNRag finishes its KNN past the semantic budget unless it is cancelled,
// and holds the keyword rungs until then.
type lateKNNRag struct {
	RagStore
	after   time.Duration
	knnDone chan struct{}
}

func (f lateKNNRag) RetrieveWithinFiltered(ctx context.Context, q []float32, k int, maxDistance float64, flt rag.Filter) ([]rag.Hit, error) {
	defer close(f.knnDone)
	select {
	case <-ctx.Done():
		return nil, errors.New("sqlite3: interrupted")
	case <-time.After(f.after):
		return f.RagStore.RetrieveWithinFiltered(ctx, q, k, maxDistance, flt)
	}
}

func (f lateKNNRag) SearchFTSFiltered(ctx context.Context, match string, n int, flt rag.Filter) ([]rag.Hit, error) {
	<-f.knnDone
	return f.RagStore.SearchFTSFiltered(ctx, match, n, flt)
}

// While the ladder still runs, a KNN past its budget costs nothing: it is not
// cancelled, and its hits are used.
func TestMCPSearchKeepsAKNNThatEndsBeforeTheLadder(t *testing.T) {
	testee, stuck := stuckKNNServer(t)
	testee.semanticBudget = time.Millisecond
	testee.rag = lateKNNRag{RagStore: stuck.RagStore, after: 100 * time.Millisecond, knnDone: make(chan struct{})}

	res, err := mcpLibrary{s: testee}.Search(waittest.Context(t), mcpserver.SearchQuery{Text: "electrolytes replace", Videos: 10})

	if err != nil {
		t.Fatalf("search failed: %v", err)
	}
	if ids := resultIDs(res); len(ids) != 2 || res.SemanticDegraded {
		t.Errorf("videos = %v, semanticDegraded = %v, want v1 and v2 from both lanes", ids, res.SemanticDegraded)
	}
}

// A caller giving up ends the wait too, and is not logged as the budget.
func TestAskLanesOuterCancelIsNotASemanticTimeout(t *testing.T) {
	testee, stuck := stuckKNNServer(t)
	testee.semanticBudget = 0
	ctx, cancel := context.WithCancel(waittest.Context(t))
	defer cancel()
	go func() {
		<-stuck.started
		cancel()
	}()

	_, diag := testee.askLanes(ctx, "electrolytes replace", "", rag.Filter{}, nil)

	if diag.semRaw.timedOut || !diag.semRaw.failed {
		t.Errorf("timedOut=%v failed=%v, want a failure: the caller cancelled", diag.semRaw.timedOut, diag.semRaw.failed)
	}
}

// A ladder slower than the budget must not discard a vector result that is
// already there.
func TestAwaitSemanticPrefersAResultOverASpentBudget(t *testing.T) {
	over := make(chan struct{})
	close(over)
	for range 100 {
		semantic := make(chan semanticResult, 1)
		semantic <- semanticResult{rawOK: true}
		if got, ok := awaitSemantic(semantic, over); !ok || !got.rawOK {
			t.Fatal("a finished result was discarded")
		}
	}
}

func TestSemanticWaitUntil(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithTimeout(t.Context(), 25*time.Second)
		defer cancel()
		start := time.Now()
		for _, tc := range []struct {
			keywordHits bool
			want        time.Duration
		}{
			{true, 15 * time.Second},
			{false, 22500 * time.Millisecond},
		} {
			until, ok := (&server{}).semanticWaitUntil(ctx, start, tc.keywordHits)
			if got := until.Sub(start); !ok || got != tc.want {
				t.Errorf("keyword hits %v: wait = %s, ok = %v, want %s", tc.keywordHits, got, ok, tc.want)
			}
		}
		if _, ok := (&server{}).semanticWaitUntil(t.Context(), start, true); ok {
			t.Error("a caller without a deadline gives up: Ask waits for the vector half")
		}
	})
}
