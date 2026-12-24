package captionrefetch

import (
	"context"
	"path/filepath"
	"testing"

	"github.com/trick77/peeq/internal/activity"
	"github.com/trick77/peeq/internal/faulttest"
	"github.com/trick77/peeq/internal/videos"
	"github.com/trick77/peeq/internal/ytdlp"
	"github.com/trick77/ship/kit/waittest"
)

// brokenVideos is the real store, except that it cannot save a caption.
type brokenVideos struct{ *videos.Store }

func (brokenVideos) StoreFetchedCaptions(string, string, string) (int64, error) {
	return 0, faulttest.Err
}

// Every way a fetch can end without captions leaves the video as it was, and
// tells the user which one it was, except for a shutdown: that is no outcome.
func TestFetch_endsWithoutCaptions(t *testing.T) {
	rel := filepath.Join(ytdlp.SummaryDirName, "v1", "v1.en.vtt")
	for name, tc := range map[string]struct {
		fetcher  *fetcher
		file     bool
		broken   bool
		shutdown bool
		msg      string
		outcome  string // "" = no Activity row
	}{
		"rate limited": {fetcher: &fetcher{err: &ytdlp.RetryableError{Reason: "429"}}, msg: "rate limited", outcome: activity.OutcomeWarn},
		"file missing": {fetcher: &fetcher{rel: rel}, msg: "read caption failed", outcome: activity.OutcomeFail},
		"not saved":    {fetcher: &fetcher{rel: rel}, file: true, broken: true, msg: "save captions failed", outcome: activity.OutcomeFail},
		"panic":        {fetcher: &fetcher{onCall: func(context.Context) { panic("bad reply") }}, msg: "recovered from panic"},
		"shutdown":     {fetcher: &fetcher{err: context.Canceled}, shutdown: true, msg: "stopped by shutdown"},
	} {
		t.Run(name, func(t *testing.T) {
			h := newHarness(t)
			if tc.file {
				writeCaption(t, h, rel)
			}
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			if tc.shutdown {
				cancel()
			}
			log, logs := faulttest.Capture()
			done := make(chan string, 1)
			d := Deps{
				Fetcher: tc.fetcher, Videos: h.videos, MediaDir: h.mediaDir, Activity: h.events,
				Background: ctx, OnDone: func(id string) { done <- id }, Logger: log,
			}
			if tc.broken {
				d.Videos = brokenVideos{h.videos}
			}
			s := New(d)
			if !s.Start("v1", "https://youtu.be/v1") {
				t.Fatal("Start refused an idle video")
			}
			waittest.Recv(t, "fetch settled", done)

			logs.Want(t, tc.msg, "area", "captionrefetch", "video_id", "v1")
			h.assertUnchanged(t)
			if tc.outcome == "" {
				if got := h.events.all(); len(got) != 0 {
					t.Errorf("events = %+v, want none", got)
				}
			} else if e := h.onlyEvent(t); e.Outcome != tc.outcome {
				t.Errorf("outcome = %q, want %q", e.Outcome, tc.outcome)
			}
			// Whatever happened, the video can be fetched again.
			tc.fetcher.onCall = nil
			if !s.Start("v1", "https://youtu.be/v1") {
				t.Error("video still marked in flight")
			}
			waittest.Recv(t, "second fetch settled", done)
			s.Wait()
		})
	}
}
