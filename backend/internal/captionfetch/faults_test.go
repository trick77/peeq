package captionfetch

import (
	"context"
	"path/filepath"
	"strings"
	"testing"

	"github.com/trick77/peeq/internal/channelvideos"
	"github.com/trick77/peeq/internal/faulttest"
	"github.com/trick77/peeq/internal/videos"
	"github.com/trick77/peeq/internal/ytdlp"
)

// brokenLedger, brokenVideos and brokenSummaries are the real stores with one
// method failing.
type brokenLedger struct {
	Ledger
	method string
}

func (b brokenLedger) fails(m string) error {
	if b.method == m {
		return faulttest.Err
	}
	return nil
}

func (b brokenLedger) NextCaptionCandidate() (*channelvideos.CaptionCandidate, error) {
	if err := b.fails("next"); err != nil {
		return nil, err
	}
	return b.Ledger.NextCaptionCandidate()
}

func (b brokenLedger) RecordCaptionAttempt(id string, delay int) error {
	if err := b.fails("record"); err != nil {
		return err
	}
	return b.Ledger.RecordCaptionAttempt(id, delay)
}

func (b brokenLedger) ReturnCaptionAttempt(id string) error {
	if err := b.fails("return"); err != nil {
		return err
	}
	return b.Ledger.ReturnCaptionAttempt(id)
}

func (b brokenLedger) DeferCaptionAttempt(id string, delay int) error {
	if err := b.fails("defer"); err != nil {
		return err
	}
	return b.Ledger.DeferCaptionAttempt(id, delay)
}

func (b brokenLedger) SetCaptionLastError(id, msg string) error {
	if err := b.fails("lasterror"); err != nil {
		return err
	}
	return b.Ledger.SetCaptionLastError(id, msg)
}

func (b brokenLedger) MarkCaptionSettled(id string) error {
	if err := b.fails("settle"); err != nil {
		return err
	}
	return b.Ledger.MarkCaptionSettled(id)
}

type brokenVideos struct {
	VideoStore
	method string
}

func (b brokenVideos) Upsert(v videos.Video) error {
	if b.method == "upsert" {
		return faulttest.Err
	}
	return b.VideoStore.Upsert(v)
}

func (b brokenVideos) Get(id string) (*videos.Video, error) {
	if b.method == "get" {
		return nil, faulttest.Err
	}
	return b.VideoStore.Get(id)
}

func (b brokenVideos) SetAudioLanguage(id, lang string) error {
	if b.method == "language" {
		return faulttest.Err
	}
	return b.VideoStore.SetAudioLanguage(id, lang)
}

func (b brokenVideos) SetSummaryStatus(id, status, msg string) error {
	if b.method == "status" {
		return faulttest.Err
	}
	return b.VideoStore.SetSummaryStatus(id, status, msg)
}

type brokenSummaries struct{}

func (brokenSummaries) Enqueue(string) (int64, error) { return 0, faulttest.Err }

// queueing runs meanwhile during the fetch.
type queueing struct {
	SubtitleFetcher
	meanwhile func()
}

func (q queueing) Subtitles(ctx context.Context, id, url, prefer string, anyManual bool) (string, string, error) {
	q.meanwhile()
	return q.SubtitleFetcher.Subtitles(ctx, id, url, prefer, anyManual)
}

// state is what an attempt left behind. attempts is 0 for a settled video.
type state struct {
	attempts   int
	settled    bool
	lastError  string
	transcript bool
	summaries  int
}

func (h *harness) state(t *testing.T) state {
	t.Helper()
	s := state{lastError: lastError(t, h)}
	if err := h.db.QueryRow(`SELECT caption_attempts FROM channel_videos WHERE video_id = 'v1'`).Scan(&s.attempts); err != nil {
		t.Fatalf("read attempts: %v", err)
	}
	// The ledger settles a row by pushing its count past the ladder.
	if s.settled = s.attempts > channelvideos.CaptionMaxAttempts; s.settled {
		s.attempts = 0
	}
	tr, err := h.videos.GetTranscript("v1")
	if err != nil {
		t.Fatalf("get transcript: %v", err)
	}
	s.transcript = tr != nil
	active, err := h.summary.ListActive()
	if err != nil {
		t.Fatalf("list active: %v", err)
	}
	s.summaries = len(active)
	return s
}

// One failing write or read at each step of an attempt: what the video is left
// with, and the line that says why.
func TestPass_aFailingStep(t *testing.T) {
	const last = channelvideos.CaptionMaxAttempts
	rel := filepath.Join(ytdlp.SummaryDirName, "v1", "v1.en.vtt")
	rateLimit := &ytdlp.RetryableError{Reason: "429"}
	for name, tc := range map[string]struct {
		ledger, videos string
		summaries      bool
		noFile         bool
		attempts       int // already spent
		fetchErr       error
		noCaption      bool

		msg       string
		wantCalls int
		want      state
	}{
		"claim":  {ledger: "next", msg: "claim failed"},
		"record": {ledger: "record", msg: "record attempt failed"},
		"row":    {videos: "upsert", msg: "create video row failed", want: state{attempts: 1}},
		// The rung stays spent: it could not be given back.
		"return": {ledger: "return", fetchErr: ytdlp.ErrPaused, msg: "return attempt failed", wantCalls: 1, want: state{attempts: 1}},
		"defer": {ledger: "defer", attempts: last - 1, fetchErr: rateLimit, msg: "defer attempt failed", wantCalls: 1,
			want: state{attempts: last, lastError: rateLimit.Error()}},
		"re-check": {videos: "get", msg: "re-check video failed", wantCalls: 1, want: state{attempts: 1}},
		// The caption was found and lost: the row says so, or it would read
		// "no track found".
		"transcript": {noFile: true, msg: "save transcript failed", wantCalls: 1, want: state{attempts: 1, lastError: "no such file"}},
		"language": {videos: "language", msg: "save audio language failed", wantCalls: 1,
			want: state{attempts: 1, transcript: true, lastError: "forced failure"}},
		// Neither bookkeeping write may cost the video its summary.
		"settle":     {ledger: "settle", msg: "settle failed", wantCalls: 1, want: state{attempts: 1, transcript: true, summaries: 1}},
		"last error": {ledger: "lasterror", msg: "record outcome failed", wantCalls: 1, want: state{settled: true, transcript: true, summaries: 1}},
		"summary job": {summaries: true, msg: "enqueue summary failed", wantCalls: 1,
			want: state{settled: true, transcript: true}},
		"no_transcript": {videos: "status", attempts: last - 1, noCaption: true, msg: "set no_transcript failed", wantCalls: 1,
			want: state{settled: true}},
		"last settle": {ledger: "settle", attempts: last - 1, noCaption: true, msg: "settle failed", wantCalls: 1,
			want: state{attempts: last}},
	} {
		t.Run(name, func(t *testing.T) {
			h := newHarness(t)
			if _, err := h.db.Exec(`UPDATE channel_videos SET caption_attempts = ? WHERE video_id = 'v1'`, tc.attempts); err != nil {
				t.Fatal(err)
			}
			f := &fetcher{results: []string{rel}, errs: []error{tc.fetchErr}}
			if tc.noCaption || tc.fetchErr != nil {
				f.results = nil
			}
			if !tc.noFile {
				writeCaption(t, h, rel)
			}
			log, logs := faulttest.Capture()
			d := Deps{
				Fetcher: f, Ledger: brokenLedger{h.ledger, tc.ledger}, Videos: brokenVideos{h.videos, tc.videos},
				Summaries: h.summary, MediaDir: h.mediaDir, Logger: log,
			}
			if tc.summaries {
				d.Summaries = brokenSummaries{}
			}

			NewWorker(d).pass(t.Context())

			logs.Want(t, tc.msg, "area", "captionfetch", "level", "ERROR")
			if name != "claim" {
				logs.Want(t, tc.msg, "video_id", "v1")
			}
			if f.calls != tc.wantCalls {
				t.Errorf("asked YouTube %d times, want %d", f.calls, tc.wantCalls)
			}
			got := h.state(t)
			if !strings.Contains(got.lastError, tc.want.lastError) || (tc.want.lastError == "") != (got.lastError == "") {
				t.Errorf("caption_last_error = %q, want %q in it", got.lastError, tc.want.lastError)
			}
			got.lastError, tc.want.lastError = "", ""
			if got != tc.want {
				t.Errorf("left %+v, want %+v", got, tc.want)
			}
		})
	}
}

// The user queued the video by URL while its captions were being fetched: the
// download owns the row, so the caption text is dropped.
func TestPass_videoQueuedDuringTheFetchKeepsItsRow(t *testing.T) {
	h := newHarness(t)
	rel := filepath.Join(ytdlp.SummaryDirName, "v1", "v1.en.vtt")
	writeCaption(t, h, rel)
	if err := h.videos.Upsert(videos.Video{ID: "v1", URL: "https://youtu.be/v1"}); err != nil {
		t.Fatal(err)
	}
	log, logs := faulttest.Capture()
	w := h.worker(&fetcher{results: []string{rel}})
	w.d.Logger = log
	w.d.Fetcher = queueing{w.d.Fetcher, func() {
		if err := h.videos.SetStatus("v1", videos.StatusQueued, ""); err != nil {
			t.Error(err)
		}
	}}

	w.pass(t.Context())

	logs.Want(t, "video entered the pipeline during the fetch; keeping the download's data", "video_id", "v1")
	if tr, err := h.videos.GetTranscript("v1"); err != nil || tr != nil {
		t.Errorf("transcript = %v (err %v), want none stored over the download's", tr, err)
	}
	if active, err := h.summary.ListActive(); err != nil || len(active) != 0 {
		t.Errorf("summary jobs = %v (err %v), want none", active, err)
	}
}
