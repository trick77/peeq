package sponsorblock

import (
	"context"
	"math"
	"testing"
	"time"

	"github.com/trick77/peeq/internal/faulttest"
	"github.com/trick77/peeq/internal/videos"
)

// brokenStore fails the claim, or the write of v1 only.
type brokenStore struct {
	*fakeStore
	claim, write bool
}

func (s brokenStore) ClaimSponsorblockStale(limit int) ([]videos.SponsorblockCandidate, error) {
	if s.claim {
		return nil, faulttest.Err
	}
	return s.fakeStore.ClaimSponsorblockStale(limit)
}

func (s brokenStore) SetSponsorblockSegments(id, segments string) error {
	if s.write && id == "v1" {
		return faulttest.Err
	}
	return s.fakeStore.SetSponsorblockSegments(id, segments)
}

// segmentsFunc answers per video.
type segmentsFunc func(videoID string) []Segment

func (f segmentsFunc) Segments(_ context.Context, id string, _ float64) ([]Segment, error) {
	return f(id), nil
}

// A video that breaks the refresh is left unstamped, so a later pass retries
// it, and the rest of the batch is still refreshed.
func TestPass_oneBrokenVideoDoesNotStopTheBatch(t *testing.T) {
	plain := func(string) []Segment { return nil }
	for msg, tc := range map[string]struct {
		fetch segmentsFunc
		write bool
	}{
		"recovered from panic": {fetch: func(id string) []Segment {
			if id == "v1" {
				panic("bad reply")
			}
			return nil
		}},
		"encode segments failed": {fetch: func(id string) []Segment {
			if id == "v1" {
				return []Segment{{StartTime: math.NaN()}}
			}
			return nil
		}},
		"store segments failed": {fetch: plain, write: true},
	} {
		t.Run(msg, func(t *testing.T) {
			log, logs := faulttest.Capture()
			store := &fakeStore{pending: []videos.SponsorblockCandidate{{ID: "v1"}, {ID: "v2"}}}
			w := NewWorker(Deps{Fetcher: tc.fetch, Videos: brokenStore{store, false, tc.write}, BetweenLookups: -1, Logger: log})

			if !w.pass(t.Context()) {
				t.Error("pass reported cancellation")
			}

			logs.Want(t, msg, "area", "sponsorblock", "video_id", "v1", "level", "ERROR")
			got := store.written()
			if _, ok := got["v1"]; ok || got["v2"] != "[]" {
				t.Errorf("stored %v, want v2 only", got)
			}
		})
	}
}

// A failed claim is not a cancelled pass: the loop goes on.
func TestPass_failedClaimKeepsTheLoopRunning(t *testing.T) {
	log, logs := faulttest.Capture()
	fetcher := &fakeFetcher{}
	w := NewWorker(Deps{Fetcher: fetcher, Videos: brokenStore{&fakeStore{}, true, false}, PollInterval: time.Hour, Logger: log})

	if !w.pass(t.Context()) {
		t.Error("a failed claim stops the loop")
	}
	logs.Want(t, "claim failed", "area", "sponsorblock", "err", "forced failure")
	if got := fetcher.calls(); len(got) != 0 {
		t.Errorf("looked up %v with nothing claimed", got)
	}
}
