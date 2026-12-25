package mediaprobe

import (
	"context"
	"testing"

	"github.com/trick77/peeq/internal/faulttest"
	"github.com/trick77/peeq/internal/videos"
)

// brokenStore fails the listing, or the write of v1 only.
type brokenStore struct {
	*fakeStore
	list, write bool
}

func (s brokenStore) UnprobedDownloaded(limit int) ([]videos.ProbeCandidate, error) {
	if s.list {
		return nil, faulttest.Err
	}
	return s.fakeStore.UnprobedDownloaded(limit)
}

func (s brokenStore) SetProbed(id string, res videos.ProbeResult) error {
	if s.write && id == "v1" {
		return faulttest.Err
	}
	return s.fakeStore.SetProbed(id, res)
}

// panicProber panics on v1's file and reads every other.
type panicProber struct{}

func (panicProber) Probe(_ context.Context, path string) (Info, error) {
	if path == "/m/v1.mp4" {
		panic("bad output")
	}
	return Info{Container: "mp4"}, nil
}

// One video that cannot be probed or saved does not cost the others theirs.
func TestPass_oneBrokenVideoDoesNotStopTheBatch(t *testing.T) {
	ok := &fakeProber{byPath: map[string]Info{"/m/v1.mp4": {Container: "mp4"}, "/m/v2.mp4": {Container: "mp4"}}}
	for msg, tc := range map[string]struct {
		prober FileProber
		write  bool
	}{
		"recovered from panic": {prober: panicProber{}},
		"store failed":         {prober: ok, write: true},
	} {
		t.Run(msg, func(t *testing.T) {
			log, logs := faulttest.Capture()
			store := newFakeStore([]videos.ProbeCandidate{{ID: "v1", MediaPath: "/m/v1.mp4"}, {ID: "v2", MediaPath: "/m/v2.mp4"}})
			w := NewWorker(Deps{Prober: tc.prober, Videos: brokenStore{store, false, tc.write}, Logger: log})

			if !w.pass(t.Context()) {
				t.Error("pass reported cancellation")
			}

			logs.Want(t, msg, "area", "mediaprobe", "video_id", "v1", "level", "ERROR")
			if _, wrote := store.wrote("v1"); wrote {
				t.Error("v1 was recorded as probed")
			}
			if got, _ := store.wrote("v2"); got.Container != "mp4" {
				t.Errorf("v2 = %+v, want its probe stored", got)
			}
		})
	}
}

// cancellingProber stands for ffprobe killed by a shutdown: it cancels the
// pass and fails with the context's own error.
type cancellingProber struct{ cancel context.CancelFunc }

func (p cancellingProber) Probe(ctx context.Context, _ string) (Info, error) {
	p.cancel()
	return Info{}, ctx.Err()
}

// A probe cut short by a shutdown says nothing about the file: stamping it as
// probed would store an empty result nothing ever retries.
func TestPass_probeCutByShutdownIsNotRecorded(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	store := newFakeStore([]videos.ProbeCandidate{{ID: "v1", MediaPath: "/m/v1.mp4"}})
	w := NewWorker(Deps{Prober: cancellingProber{cancel}, Videos: store})

	w.pass(ctx)

	if _, wrote := store.wrote("v1"); wrote {
		t.Error("v1 was recorded as probed")
	}
}

// A failed listing is not a cancelled pass: the loop goes on.
func TestPass_failedListingKeepsTheLoopRunning(t *testing.T) {
	log, logs := faulttest.Capture()
	w := NewWorker(Deps{Prober: &fakeProber{}, Videos: brokenStore{newFakeStore(), true, false}, Logger: log})

	if !w.pass(t.Context()) {
		t.Error("a failed listing stops the loop")
	}
	logs.Want(t, "list unprobed failed", "area", "mediaprobe", "err", "forced failure")
}
