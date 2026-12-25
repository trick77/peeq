package channelmeta

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/trick77/peeq/internal/channels"
	"github.com/trick77/peeq/internal/faulttest"
	"github.com/trick77/peeq/internal/store"
	"github.com/trick77/peeq/internal/ytdlp"
)

const seededRefresh = "2026-07-15 12:00:00" // seedDue's

// faultWorker is a worker over s whose lines, the refresher's included, land in
// the returned Logs.
func faultWorker(t *testing.T, s *channels.Store, r Resolver, images func(context.Context, string) (string, []byte, error)) (*Worker, *faulttest.Logs) {
	t.Helper()
	log, logs := faulttest.Capture()
	w := newTestWorker(t, s, r, Deps{Refresher: &Refresher{Channels: s, Resolver: r, Images: images, Logger: log}})
	w.d.Logger = log.With("area", "channelmeta")
	return w, logs
}

// A claim query that fails hands out nothing: neither query's failure may be
// read as the other's "nothing due" and still pick a channel.
func TestClaim_aFailedQueryClaimsNothing(t *testing.T) {
	for msg, hide := range map[string][2]string{
		"claim due failed":        {"subscriptions", "next_meta_refresh_at"},
		"claim unresolved failed": {"videos", "channel_id"},
	} {
		t.Run(msg, func(t *testing.T) {
			s := newTestStore(t)
			// The unresolved query only runs when no refresh is due.
			if err := s.Upsert(channels.Channel{ID: "UCnew"}); err != nil {
				t.Fatal(err)
			}
			if err := s.MarkAdded("UCnew", "2026-07-22 11:00:00"); err != nil {
				t.Fatal(err)
			}
			w, logs := faultWorker(t, s, &fakeResolver{}, nil)
			faulttest.Hide(t, s.DB(), hide[0], hide[1])

			if c := w.claim(); c != nil {
				t.Errorf("claimed %s", c.ID)
			}
			logs.Want(t, msg, "area", "channelmeta", "err", hide[1])
		})
	}
}

type panicResolver struct{}

func (panicResolver) ResolveChannel(context.Context, string) (ytdlp.ChannelInfo, error) {
	panic("bad reply")
}

// A panic is contained and the channel still leaves the due set, or the worker
// would claim it again on every poll.
func TestRefresh_panicStillReschedules(t *testing.T) {
	s := newTestStore(t)
	seedDue(t, s, "UCa")
	w, logs := faultWorker(t, s, panicResolver{}, nil)

	w.refresh(t.Context(), &channels.Channel{ID: "UCa"})

	logs.Want(t, "recovered from panic", "channel_id", "UCa", "panic", "bad reply")
	assertRescheduled(t, s, "UCa", "a panic")
}

// The Runner refuses a call it never sent: the cookie went stale or the kill
// switch was thrown while the refresh waited its turn. That is no answer about
// the channel. It stays due and unstamped, so the pass after the gate reopens
// reads it, and nothing claims it "needs attention".
func TestRefresh_aRefusedCallIsNotAnAttempt(t *testing.T) {
	refused := &ytdlp.RefusedError{Err: ytdlp.ErrPaused}
	t.Run("due", func(t *testing.T) {
		s := newTestStore(t)
		seedDue(t, s, "UCa")
		if _, err := s.DB().Exec(`UPDATE channels SET resolve_ok = 1 WHERE id = 'UCa'`); err != nil {
			t.Fatal(err)
		}
		w, _ := faultWorker(t, s, &fakeResolver{err: refused}, nil)
		cached, err := s.Get("UCa")
		if err != nil || cached == nil {
			t.Fatalf("get: %v, %v", cached, err)
		}

		w.refresh(t.Context(), cached)

		if next := nextMetaRefreshAt(t, s, "UCa"); next != "2026-07-15 12:00:00" {
			t.Errorf("next_meta_refresh_at = %q, want the channel still due", next)
		}
		c, err := s.Get("UCa")
		if err != nil || c == nil {
			t.Fatalf("get: %v, %v", c, err)
		}
		if !c.ResolveOk || c.ResolvedAt != "2026-07-01 00:00:00" {
			t.Errorf("resolve_ok = %v, resolved_at = %q, want the last real outcome kept", c.ResolveOk, c.ResolvedAt)
		}
	})
	t.Run("backlog", func(t *testing.T) {
		s := newTestStore(t)
		if err := s.Upsert(channels.Channel{ID: "UCnew"}); err != nil {
			t.Fatal(err)
		}
		w, _ := faultWorker(t, s, &fakeResolver{err: refused}, nil)

		w.refresh(t.Context(), &channels.Channel{ID: "UCnew"})

		c, err := s.Get("UCnew")
		if err != nil || c == nil {
			t.Fatalf("get: %v, %v", c, err)
		}
		if c.ResolvedAt != "" {
			t.Errorf("resolved_at = %q, want unset: a stamped backlog channel is never claimed again", c.ResolvedAt)
		}
	})
}

// The writes around a refresh are independent: one that fails is logged and
// the others still happen.
func TestRefresh_oneFailedWriteDoesNotStopTheOthers(t *testing.T) {
	ok := ytdlp.ChannelInfo{UCID: "UCa", Name: "New Name"}
	gone := errors.New("channel unavailable")
	for name, tc := range map[string]struct {
		block       string
		resolveErr  error
		msg         string
		rescheduled bool
		wantName    string
	}{
		"reschedule":     {block: "UPDATE OF next_meta_refresh_at ON subscriptions", msg: "reschedule failed", wantName: "New Name"},
		"save":           {block: "UPDATE OF name ON channels", msg: "cache resolved channel", rescheduled: true, wantName: "Old Name"},
		"failed attempt": {block: "UPDATE OF resolve_ok ON channels", resolveErr: gone, msg: "mark resolve attempted", rescheduled: true, wantName: "Old Name"},
	} {
		t.Run(name, func(t *testing.T) {
			s := newTestStore(t)
			seedDue(t, s, "UCa")
			cached, err := s.Get("UCa")
			if err != nil {
				t.Fatal(err)
			}
			w, logs := faultWorker(t, s, &fakeResolver{info: ok, err: tc.resolveErr}, nil)
			faulttest.Block(t, s.DB(), tc.block)

			w.refresh(t.Context(), cached)

			logs.Want(t, tc.msg, "area", "channelmeta", "channel_id", "UCa", "err", "forced failure")
			if got := nextMetaRefreshAt(t, s, "UCa") != seededRefresh; got != tc.rescheduled {
				t.Errorf("rescheduled = %v, want %v", got, tc.rescheduled)
			}
			if c, err := s.Get("UCa"); err != nil || c.Name != tc.wantName {
				t.Errorf("channel = %+v (err %v), want name %q", c, err, tc.wantName)
			}
		})
	}
}

// A channel with no row whose failed resolve cannot be remembered either: the
// caller still gets the resolve's own error, not the store's.
func TestResolve_unrecordableFailureKeepsItsCause(t *testing.T) {
	s := newTestStore(t)
	gone := errors.New("channel unavailable")
	log, logs := faulttest.Capture()
	f := &Refresher{Channels: s, Resolver: &fakeResolver{err: gone}, Logger: log}
	faulttest.Block(t, s.DB(), "INSERT ON channels")

	if err := f.Resolve(t.Context(), "UCnew", nil); !errors.Is(err, gone) {
		t.Errorf("err = %v, want the resolve's", err)
	}
	logs.Want(t, "cache channel after failed resolve", "channel_id", "UCnew", "err", "forced failure")
}

// settle on a store that fails: the attempt cannot be recorded, and a lost
// rank falls back to a plain interval instead of leaving the slot in the past.
func TestSettle_failedWrites(t *testing.T) {
	t.Run("attempt", func(t *testing.T) {
		s := newTestStore(t)
		if err := s.Upsert(channels.Channel{ID: "UCnew"}); err != nil {
			t.Fatal(err)
		}
		w, logs := faultWorker(t, s, &fakeResolver{}, nil)
		faulttest.Block(t, s.DB(), "UPDATE OF resolved_at ON channels")
		w.settle("UCnew")
		logs.Want(t, "record attempt failed", "channel_id", "UCnew", "err", "forced failure")
	})
	t.Run("rank", func(t *testing.T) {
		s := newTestStore(t)
		w, logs := faultWorker(t, s, &fakeResolver{}, nil)
		faulttest.Hide(t, s.DB(), "subscriptions", "channel_id")
		if got, want := w.nextRefreshAt("UCa"), w.d.Now().Add(refreshInterval).Format(store.TimeLayout); got != want {
			t.Errorf("next refresh = %s, want a plain interval out (%s)", got, want)
		}
		logs.Want(t, "subscription rank failed", "channel_id", "UCa", "err", "channel_id")
	})
}

// Artwork is best-effort: neither a failed fetch nor a failed write fails the
// resolve, and the image already stored stays.
func TestResolve_artworkFailuresKeepTheStoredImage(t *testing.T) {
	for msg, tc := range map[string]struct {
		fetchErr error
		block    bool
	}{
		"channel image fetch failed": {fetchErr: faulttest.Err},
		"channel image store failed": {block: true},
	} {
		t.Run(msg, func(t *testing.T) {
			s := newTestStore(t)
			seedDue(t, s, "UCa")
			if err := s.SetImage("UCa", channels.ImageAvatar, "image/png", []byte("old")); err != nil {
				t.Fatal(err)
			}
			log, logs := faulttest.Capture()
			f := &Refresher{
				Channels: s, Logger: log,
				Resolver: &fakeResolver{info: ytdlp.ChannelInfo{UCID: "UCa", Name: "New Name", AvatarURL: "https://img/a"}},
				Images: func(context.Context, string) (string, []byte, error) {
					return "image/png", []byte("new"), tc.fetchErr
				},
			}
			if tc.block {
				faulttest.Block(t, s.DB(), "UPDATE ON channel_images")
			}

			if err := f.Resolve(t.Context(), "UCa", &channels.Channel{ID: "UCa"}); err != nil {
				t.Errorf("Resolve: %v, want the metadata kept", err)
			}

			logs.Want(t, msg, "channel_id", "UCa", "kind", channels.ImageAvatar, "err", "forced failure")
			if img, err := s.GetImage("UCa", channels.ImageAvatar); err != nil || img == nil || string(img.Bytes) != "old" {
				t.Errorf("avatar = %v (err %v), want the old one", img, err)
			}
		})
	}
}

// A yt-dlp that never answers is reported as stalled, with the cap it hit.
func TestRefresh_stallNamesItsCap(t *testing.T) {
	s := newTestStore(t)
	seedDue(t, s, "UCa")
	w, logs := faultWorker(t, s, hangingResolver{}, nil)
	w.d.ResolveTimeout = time.Millisecond

	w.refresh(t.Context(), &channels.Channel{ID: "UCa"})

	logs.Want(t, "channel metadata refresh stalled", "channel_id", "UCa", "after", "1e+06")
	assertRescheduled(t, s, "UCa", "a stall")
}

// hangingResolver starts and never answers: only the cap ends it.
type hangingResolver struct{}

func (hangingResolver) ResolveChannel(ctx context.Context, _ string) (ytdlp.ChannelInfo, error) {
	ytdlp.SignalStart(ctx)
	<-ctx.Done()
	return ytdlp.ChannelInfo{}, ctx.Err()
}
