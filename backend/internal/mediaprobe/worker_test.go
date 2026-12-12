package mediaprobe

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"sync"
	"testing"

	"github.com/trick77/peeq/internal/videos"
)

// fakeStore records what the worker wrote and hands out candidates once, so a
// pass that re-lists (as Run does) does not loop on the same rows forever.
type fakeStore struct {
	mu        sync.Mutex
	batches   [][]videos.ProbeCandidate
	written   map[string]videos.ProbeResult
	lastLimit int
}

func newFakeStore(batches ...[]videos.ProbeCandidate) *fakeStore {
	return &fakeStore{batches: batches, written: map[string]videos.ProbeResult{}}
}

func (f *fakeStore) UnprobedDownloaded(limit int) ([]videos.ProbeCandidate, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.lastLimit = limit
	if len(f.batches) == 0 {
		return nil, nil
	}
	batch := f.batches[0]
	f.batches = f.batches[1:]
	return batch, nil
}

func (f *fakeStore) SetProbed(id string, res videos.ProbeResult) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.written[id] = res
	return nil
}

func (f *fakeStore) wrote(id string) (videos.ProbeResult, bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	res, ok := f.written[id]
	return res, ok
}

// fakeProber answers per path, defaulting to an error for anything unlisted.
type fakeProber struct {
	byPath map[string]Info
	errs   map[string]error
}

func (f *fakeProber) Probe(_ context.Context, path string) (Info, error) {
	if err, ok := f.errs[path]; ok {
		return Info{}, err
	}
	if info, ok := f.byPath[path]; ok {
		return info, nil
	}
	return Info{}, errors.New("no such file")
}

func quietWorker(d Deps) *Worker {
	d.Logger = slog.New(slog.NewTextHandler(io.Discard, nil))
	return NewWorker(d)
}

func TestPass_storesWhatTheProbeFound(t *testing.T) {
	store := newFakeStore([]videos.ProbeCandidate{{ID: "v1", MediaPath: "/m/v1.mp4"}})
	prober := &fakeProber{byPath: map[string]Info{
		"/m/v1.mp4": {Container: "mp4", VideoCodec: "h264", VideoHeight: 1080, AudioCodec: "aac"},
	}}
	testee := quietWorker(Deps{Prober: prober, Videos: store})

	if !testee.pass(context.Background()) {
		t.Fatal("pass reported cancellation")
	}

	got, ok := store.wrote("v1")
	if !ok {
		t.Fatal("nothing written for v1")
	}
	want := videos.ProbeResult{Container: "mp4", VideoCodec: "h264", VideoHeight: 1080, AudioCodec: "aac"}
	if got != want {
		t.Errorf("wrote %+v, want %+v", got, want)
	}
}

// The failure path MUST still write. probed_at is stamped by SetProbed, and
// that stamp is the only thing stopping the sweep from re-probing a deleted
// or corrupt file on every single pass, forever.
func TestPass_recordsTheAttemptEvenWhenTheProbeFails(t *testing.T) {
	store := newFakeStore([]videos.ProbeCandidate{{ID: "gone", MediaPath: "/m/gone.mp4"}})
	prober := &fakeProber{errs: map[string]error{"/m/gone.mp4": errors.New("no such file")}}
	testee := quietWorker(Deps{Prober: prober, Videos: store})

	testee.pass(context.Background())

	got, ok := store.wrote("gone")
	if !ok {
		t.Fatal("failed probe wrote nothing; the sweep would retry this file forever")
	}
	if got != (videos.ProbeResult{}) {
		t.Errorf("wrote %+v, want a zero result", got)
	}
}

func TestPass_continuesPastOneBadFile(t *testing.T) {
	store := newFakeStore([]videos.ProbeCandidate{
		{ID: "bad", MediaPath: "/m/bad.mp4"},
		{ID: "good", MediaPath: "/m/good.mp4"},
	})
	prober := &fakeProber{
		errs:   map[string]error{"/m/bad.mp4": errors.New("boom")},
		byPath: map[string]Info{"/m/good.mp4": {Container: "mp4", VideoCodec: "vp9"}},
	}
	testee := quietWorker(Deps{Prober: prober, Videos: store})

	testee.pass(context.Background())

	if _, ok := store.wrote("good"); !ok {
		t.Error("a failing file stopped the batch")
	}
}

func TestPass_boundsTheBatch(t *testing.T) {
	store := newFakeStore(nil)
	testee := quietWorker(Deps{Prober: &fakeProber{}, Videos: store, BatchSize: 7})

	testee.pass(context.Background())

	if store.lastLimit != 7 {
		t.Errorf("claimed with limit %d, want 7", store.lastLimit)
	}
}
