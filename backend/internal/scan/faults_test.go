package scan

import (
	"context"
	"fmt"
	"testing"

	"github.com/trick77/peeq/internal/activity"
	"github.com/trick77/peeq/internal/channels"
	"github.com/trick77/peeq/internal/channelvideos"
	"github.com/trick77/peeq/internal/faulttest"
	"github.com/trick77/peeq/internal/ytdlp"
	"github.com/trick77/ship/kit/waittest"
)

const deadScanWrite = "UPDATE OF dead_scan_count ON subscriptions"

// logged rebuilds the harness's scheduler over lister with a captured logger.
func (h *scanHarness) logged(lister ChannelLister) *faulttest.Logs {
	log, logs := faulttest.Capture()
	d := h.sched.d
	d.Lister, d.Logger, d.Images = lister, log, h.images
	h.sched = New(d)
	return logs
}

type panicLister struct{}

func (panicLister) ChannelVideos(context.Context, string, int) ([]ytdlp.ChannelEntry, error) {
	panic("bad listing")
}

func (panicLister) ChannelStreams(context.Context, string, int) ([]ytdlp.ChannelEntry, error) {
	panic("bad listing")
}

// A pass that listed the channel is complete, whatever bookkeeping beside it
// could not be written.
func TestScan_failedBookkeepingDoesNotFailThePass(t *testing.T) {
	for msg, block := range map[string]string{
		"could not record the streams tab state": "UPDATE OF streams_missing_at ON subscriptions",
		"reset dead scan failed":                 deadScanWrite,
	} {
		t.Run(msg, func(t *testing.T) {
			h := newScanHarness(t)
			h.addAndSubscribe("UC1", false, "")
			h.markBaselined("UC1", nil)
			h.lister.set("UC1", []ytdlp.ChannelEntry{undatedEntry("v1")})
			logs := h.logged(h.lister)
			faulttest.Block(t, h.db, block)

			if err := h.sched.scanOnce(t.Context(), h.forceDue()); err != nil {
				t.Fatalf("scan failed over its bookkeeping: %v", err)
			}

			logs.Want(t, msg, "channel_id", "UC1", "err", "forced failure")
			if s := h.ledgerState("v1"); s != channelvideos.StatePending {
				t.Errorf("v1 = %q, want pending", s)
			}
			if !h.nextScanAtOf("UC1").After(fixedNow) {
				t.Error("channel still due after its scan")
			}
		})
	}
}

// An autodownload whose job cannot be written leaves no video behind: a row
// marked queued without a job is skipped by every later scan and never
// downloaded.
func TestScan_autodownloadWithoutAJobLeavesNoQueuedVideo(t *testing.T) {
	h := newScanHarness(t)
	h.addAndSubscribe("UC1", true, "")
	h.markBaselined("UC1", nil)
	h.lister.set("UC1", []ytdlp.ChannelEntry{undatedEntry("v1")})
	faulttest.Block(t, h.db, "INSERT ON download_jobs")

	_ = h.sched.scanOnce(t.Context(), h.forceDue())

	var queued int
	if err := h.db.QueryRow(`SELECT COUNT(*) FROM videos WHERE id = 'v1' AND status = 'queued'`).Scan(&queued); err != nil {
		t.Fatal(err)
	}
	if queued != 0 {
		t.Error("v1 is queued with no job to download it")
	}
}

// How a failed scan settles when one of the writes that settle it fails too:
// the user still gets the answer, and only the broken write is missing.
func TestScanChannel_failedScanWithAFailingWrite(t *testing.T) {
	deleted := &ytdlp.TerminalError{Reason: channels.ReasonDeleted}
	for name, tc := range map[string]struct {
		lister ChannelLister
		block  string
		msg    string
		detail string // of the Activity row
		marker bool   // "Scan now" still set
		due    bool   // not backed off
	}{
		"panic": {lister: panicLister{}, msg: "recovered from panic", detail: "internal error"},
		"marker": {lister: errLister{faulttest.Err}, block: "UPDATE OF scan_requested_at ON subscriptions",
			msg: "clear scan request failed", detail: "scan failed", marker: true},
		"blocked": {lister: errLister{ytdlp.ErrBlocked}, block: "UPDATE ON settings",
			msg: "set cookie status failed", detail: "YouTube blocked the request"},
		"expired": {lister: errLister{ytdlp.ErrCookieExpired}, block: "UPDATE ON settings",
			msg: "set cookie status failed", detail: "cookie expired"},
		"private": {lister: errLister{&ytdlp.TerminalError{Reason: "private"}}, block: deadScanWrite,
			msg: "reset dead scan failed", detail: "private"},
		"deleted": {lister: errLister{deleted}, block: deadScanWrite,
			msg: "record dead scan failed", detail: channels.ReasonDeleted},
		"unsubscribe": {lister: errLister{deleted}, block: "DELETE ON subscriptions",
			msg: "auto unsubscribe failed", detail: channels.ReasonDeleted},
		"backoff": {lister: errLister{faulttest.Err}, block: "UPDATE OF next_scan_at ON subscriptions",
			msg: "backoff failed", detail: "scan failed", due: true},
	} {
		t.Run(name, func(t *testing.T) {
			h := newScanHarness(t)
			h.addAndSubscribe("UC1", false, "")
			// The dead-channel rule only trusts a verdict read with a valid cookie.
			if _, err := h.db.Exec(`UPDATE settings SET cookie_status = 'valid'`); err != nil {
				t.Fatal(err)
			}
			// One dead scan short of the threshold: this one reaches it.
			if _, err := h.db.Exec(`UPDATE subscriptions SET dead_scan_count = ?`, channels.DeadScanThreshold-1); err != nil {
				t.Fatal(err)
			}
			h.requestScan("UC1")
			sub, err := h.channels.ClaimDue(h.nowStr())
			if err != nil || sub == nil {
				t.Fatalf("claim: %v, %v", sub, err)
			}
			logs := h.logged(tc.lister)
			if tc.block != "" {
				faulttest.Block(t, h.db, tc.block)
			}

			h.sched.scanChannel(t.Context(), sub)

			logs.Want(t, tc.msg, "level", "ERROR")
			ev := h.activity.scanEvents()
			if len(ev) != 1 || ev[0].Outcome != activity.OutcomeFail || ev[0].Summary != "check failed" || ev[0].Detail != tc.detail {
				t.Errorf("activity = %+v, want one failed check: %q", ev, tc.detail)
			}
			if !h.isSubscribed("UC1") {
				t.Error("unsubscribed")
			}
			if got := h.scanRequestedAt("UC1") != ""; got != tc.marker {
				t.Errorf("scan request still set = %v, want %v", got, tc.marker)
			}
			if got := !h.nextScanAtOf("UC1").After(fixedNow); got != tc.due {
				t.Errorf("still due = %v, want %v", got, tc.due)
			}
		})
	}
}

// An unreadable subscription list is polled again, not given up on.
func TestRun_unreadableDueListIsRetried(t *testing.T) {
	h := newScanHarness(t)
	h.addAndSubscribe("UC1", false, "")
	logs := h.logged(h.lister)
	faulttest.Hide(t, h.db, "subscriptions", "next_scan_at")

	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan struct{})
	go func() { defer close(done); h.sched.Run(ctx) }()
	t.Cleanup(func() { cancel(); waittest.Done(t, "scheduler stopped", done) })

	waittest.For(t, "a failed claim", func() bool { return logs.Has("claim due failed", "err", "next_scan_at") })
	if _, err := h.db.Exec(`ALTER TABLE subscriptions RENAME COLUMN next_scan_at_hidden TO next_scan_at`); err != nil {
		t.Fatal(err)
	}
	waittest.For(t, "the scan", func() bool { return h.baselined() })
}

func (h *scanHarness) baselined() bool {
	var n int
	err := h.db.QueryRow(`SELECT COUNT(*) FROM subscriptions WHERE baselined_at IS NOT NULL`).Scan(&n)
	return err == nil && n == 1
}

// A full queue drops its oldest poster for the newest upload's, and the
// dropped one may be asked for again.
func TestQueueThumbnail_fullQueueDropsTheOldest(t *testing.T) {
	h := newScanHarness(t)
	logs := h.logged(h.lister)
	for i := range prefetchQueueSize + 1 {
		h.sched.queueThumbnail(fmt.Sprintf("v%d", i), "u")
	}

	logs.Want(t, "thumbnail prefetch queue full; dropping the oldest", "video_id", "v0")
	if claimed, _ := h.sched.markWaiting("v0"); !claimed {
		t.Error("the dropped poster still counts as waiting")
	}
	var last string
	for len(h.sched.thumbs) > 0 {
		last = (<-h.sched.thumbs).videoID
	}
	if want := fmt.Sprintf("v%d", prefetchQueueSize); last != want {
		t.Errorf("newest queued = %s, want %s", last, want)
	}
}

// A poster that did not make it to the row: only a failure of the poster
// itself keeps it from being asked for again at once.
func TestPrefetch_failures(t *testing.T) {
	for msg, tc := range map[string]struct {
		err      error
		block    bool
		backsOff bool
	}{
		"prefetch pending thumbnail refused": {err: &ytdlp.RefusedError{Err: ytdlp.ErrNoCookie}},
		"prefetch pending thumbnail failed":  {err: faulttest.Err, backsOff: true},
		"store pending thumbnail failed":     {block: true},
	} {
		t.Run(msg, func(t *testing.T) {
			h := newScanHarness(t)
			h.addAndSubscribe("UC1", false, "")
			if err := h.ledger.Insert(channelvideos.Entry{VideoID: "v1", ChannelID: "UC1", State: channelvideos.StatePending}); err != nil {
				t.Fatal(err)
			}
			h.images = func(context.Context, string) (string, []byte, error) { return "image/jpeg", []byte("x"), tc.err }
			logs := h.logged(h.lister)
			if tc.block {
				faulttest.Block(t, h.db, "INSERT ON pending_thumbnails")
			}

			h.sched.prefetchPendingThumbnail(t.Context(), thumbJob{videoID: "v1", url: "u"})

			logs.Want(t, msg, "video_id", "v1")
			if have, err := h.ledger.HasThumbnail("v1"); err != nil || have {
				t.Errorf("thumbnail stored = %v (err %v), want none", have, err)
			}
			if claimed, _ := h.sched.markWaiting("v1"); claimed == tc.backsOff {
				t.Errorf("may be asked for again at once = %v, want %v", claimed, !tc.backsOff)
			}
		})
	}
}
