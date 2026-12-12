package sponsorblock

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"sync"
	"testing"
	"time"

	"github.com/trick77/peeq/internal/videos"
)

// quietLogger keeps worker logs out of the test output; behaviour is asserted
// from the fake store, not from what was printed.
func quietLogger() *slog.Logger {
	return slog.New(slog.NewTextHandler(io.Discard, nil))
}

// fakeFetcher stands in for the SponsorBlock API.
type fakeFetcher struct {
	mu    sync.Mutex
	asked []string
	segs  []Segment
	err   error
}

func (f *fakeFetcher) Segments(_ context.Context, videoID string, _ float64) ([]Segment, error) {
	f.mu.Lock()
	f.asked = append(f.asked, videoID)
	f.mu.Unlock()
	return f.segs, f.err
}

func (f *fakeFetcher) calls() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.asked...)
}

// fakeStore records what the worker claimed and stored.
type fakeStore struct {
	mu        sync.Mutex
	pending   []videos.SponsorblockCandidate
	stored    map[string]string
	claimSize int
}

func (s *fakeStore) ClaimSponsorblockStale(limit int) ([]videos.SponsorblockCandidate, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.claimSize = limit
	out := s.pending
	// A real claim stops returning a video once it is stamped; the fake models
	// that by handing each batch out exactly once.
	s.pending = nil
	if len(out) > limit {
		out = out[:limit]
	}
	return out, nil
}

func (s *fakeStore) SetSponsorblockSegments(id, segmentsJSON string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.stored == nil {
		s.stored = map[string]string{}
	}
	s.stored[id] = segmentsJSON
	return nil
}

func (s *fakeStore) written() map[string]string {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := map[string]string{}
	for k, v := range s.stored {
		out[k] = v
	}
	return out
}

func newTestWorker(t *testing.T, store *fakeStore, fetcher *fakeFetcher) *Worker {
	t.Helper()
	return NewWorker(Deps{
		Fetcher:        fetcher,
		Videos:         store,
		PollInterval:   time.Hour, // one pass per Run in tests
		BetweenLookups: -1,        // no spacing
		Logger:         quietLogger(),
	})
}

// TestWorker_storesSegmentsForEachClaimedVideo is the happy path: every video
// in the batch is looked up and written.
func TestWorker_storesSegmentsForEachClaimedVideo(t *testing.T) {
	store := &fakeStore{pending: []videos.SponsorblockCandidate{
		{ID: "v1", DurationSeconds: 600},
		{ID: "v2", DurationSeconds: 300},
	}}
	fetcher := &fakeFetcher{segs: []Segment{{Category: "sponsor", StartTime: 10, EndTime: 25}}}
	testee := newTestWorker(t, store, fetcher)

	testee.pass(context.Background())

	if got := fetcher.calls(); len(got) != 2 {
		t.Fatalf("looked up %v, want both videos", got)
	}
	written := store.written()
	if len(written) != 2 {
		t.Fatalf("stored %v, want 2 rows", written)
	}
	want := `[{"category":"sponsor","start_time":10,"end_time":25}]`
	if written["v1"] != want {
		t.Fatalf("stored v1 = %s, want %s", written["v1"], want)
	}
}

// TestWorker_storesEmptyResult: most videos have no segments at all. Storing
// "[]" is what stamps the refresh time and stops the claim query handing the
// same video back every minute forever.
func TestWorker_storesEmptyResult(t *testing.T) {
	store := &fakeStore{pending: []videos.SponsorblockCandidate{{ID: "v1", DurationSeconds: 600}}}
	fetcher := &fakeFetcher{segs: nil}
	testee := newTestWorker(t, store, fetcher)

	testee.pass(context.Background())

	if got := store.written()["v1"]; got != "[]" {
		t.Fatalf("stored v1 = %q, want %q — an empty answer must still be recorded", got, "[]")
	}
}

// TestWorker_lookupFailureLeavesVideoUnstamped: a failed lookup must not
// record "no segments", or a transient outage would silently blank the whole
// library until the 30-day refresh came round.
func TestWorker_lookupFailureLeavesVideoUnstamped(t *testing.T) {
	store := &fakeStore{pending: []videos.SponsorblockCandidate{{ID: "v1"}, {ID: "v2"}}}
	fetcher := &fakeFetcher{err: errors.New("sponsorblock is down")}
	testee := newTestWorker(t, store, fetcher)

	testee.pass(context.Background())

	if written := store.written(); len(written) != 0 {
		t.Fatalf("stored %v, want nothing written on a failed lookup", written)
	}
	// The rest of the batch is still attempted — one bad video must not stall
	// the drain.
	if got := fetcher.calls(); len(got) != 2 {
		t.Fatalf("looked up %v, want the batch to continue past the failure", got)
	}
}

// TestWorker_claimsConfiguredBatchSize keeps the claim bounded: an unbounded
// claim on a large library would hold the whole table in memory.
func TestWorker_claimsConfiguredBatchSize(t *testing.T) {
	store := &fakeStore{}
	testee := NewWorker(Deps{
		Fetcher: &fakeFetcher{}, Videos: store,
		BatchSize: 7, Logger: quietLogger(),
	})

	testee.pass(context.Background())

	store.mu.Lock()
	defer store.mu.Unlock()
	if store.claimSize != 7 {
		t.Fatalf("claim limit = %d, want 7", store.claimSize)
	}
}
