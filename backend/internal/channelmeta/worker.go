package channelmeta

import (
	"context"
	"log/slog"
	"time"

	"github.com/trick77/peeq/internal/activity"
	"github.com/trick77/peeq/internal/channels"
	"github.com/trick77/peeq/internal/sched"
	"github.com/trick77/peeq/internal/store"
	"github.com/trick77/peeq/internal/ytdlp"
	"github.com/trick77/peeq/internal/ytgate"
	"github.com/trick77/ship/kit/logging"
	"github.com/trick77/ship/kit/run"
)

const (
	// refreshInterval is how long a subscribed channel's metadata is allowed
	// to stand before it is re-read. A week: names, artwork and subscriber
	// counts move slowly, and every refresh is a yt-dlp call against YouTube.
	refreshInterval = 7 * 24 * time.Hour
	// scanDay is the scan scheduler's own cycle (scan.scanInterval), named
	// here because NextRefreshAt has to interleave with a grid that package
	// owns. Duplicated rather than imported for the reason given there — but
	// duplicated visibly: if the scan cycle ever stops being a day, this
	// constant is the thing that has to move with it.
	scanDay = 24 * time.Hour
	// pollInterval is how often the worker looks for something to do. One
	// channel is claimed per pass, so this doubles as the spacing between
	// refreshes — including when draining a large never-resolved backlog
	// after an import, which trickles at 12 channels/hour rather than
	// arriving as a burst.
	pollInterval = 5 * time.Minute
	// resolveTimeout bounds a single refresh, measured from the moment yt-dlp
	// actually starts rather than from when Resolve is entered — see the
	// DeferredTimer in refresh. It does not have to absorb the queue wait, nor
	// the two image fetches after the call (they run uncapped, see
	// ytdlp.Uncapped): only one yt-dlp call. It is left where it was:
	// shortening it is a separate decision from fixing what it measures.
	resolveTimeout = 5 * time.Minute
)

// Deps are the worker's collaborators. Refresher and Channels are required.
type Deps struct {
	Refresher *Refresher
	// CookieStatus reports the current cookie status (settings.CookieStatus).
	// REQUIRED, and called unconditionally — leaving it nil panics on the first
	// pass rather than silently skipping the cookie gate.
	CookieStatus func(ctx context.Context) string
	// AllowAnonymous is the dev-only escape hatch (config.AllowAnonymousYoutube)
	// mirrored from the scan scheduler: when true, a non-"valid" CookieStatus
	// no longer skips the pass.
	AllowAnonymous bool
	// YoutubePaused, when set and returning true, skips passes (the global
	// kill-switch).
	YoutubePaused func(ctx context.Context) bool
	// Activity, when set, records a FAILED metadata refresh for the Activity feed.
	Activity     activity.Recorder
	Now          func() time.Time // injectable clock (defaults to time.Now)
	PollInterval time.Duration    // defaults to pollInterval
	// ResolveTimeout bounds one refresh, measured from the moment yt-dlp starts
	// rather than from when Resolve is entered. Defaults to resolveTimeout.
	// Injectable for the same reason download.Deps.Watchdog is: the production
	// value is minutes long, and the tests that matter are about what the cap
	// does and does not count.
	ResolveTimeout time.Duration
	Logger         *slog.Logger
}

// Worker keeps stored channel metadata from going stale. Construct with
// NewWorker and drive with Run.
//
// It is the fourth kind of thing that talks to YouTube (after downloads,
// channel scans and on-demand HTTP resolves) and deliberately the least
// urgent: it claims at most one channel per poll, it never runs without a
// valid cookie, it stops entirely while the kill-switch is on, and its claim
// queries keep it away from the same channel's video scan.
//
// It holds no random source: the rotation is a fixed slot per channel, not a
// jittered interval, so there is nothing here to scatter.
type Worker struct {
	d Deps
	// gate is the per-pass cookie and kill-switch check, built from Deps.
	gate ytgate.Gate
}

// NewWorker builds a Worker, filling in defaults for the optional Deps.
func NewWorker(d Deps) *Worker {
	if d.Now == nil {
		d.Now = time.Now
	}
	if d.PollInterval <= 0 {
		d.PollInterval = pollInterval
	}
	if d.ResolveTimeout == 0 {
		d.ResolveTimeout = resolveTimeout
	}
	if d.Logger == nil {
		d.Logger = slog.Default()
	}
	d.Logger = d.Logger.With("area", "channelmeta")
	return &Worker{d: d, gate: ytgate.Gate{CookieStatus: d.CookieStatus, AllowAnonymous: d.AllowAnonymous, Paused: d.YoutubePaused}}
}

// Run is the refresh loop; it blocks until ctx is cancelled. Each pass is
// cookie-gated and kill-switch-gated exactly like the scan scheduler's, then
// claims at most one channel and refreshes it.
func (w *Worker) Run(ctx context.Context) {
	for {
		if ctx.Err() != nil {
			return
		}
		// Cookie and kill-switch gates: no valid cookie (unless the dev-only
		// anonymous escape hatch is on) or youtube_paused → skip this pass.
		// Without the cookie half a cookieless install would burn a failed
		// refresh on every channel and, worse, stamp each one as attempted.
		// Re-read each poll, so a pasted cookie or a cleared switch resumes
		// refreshing by itself. See ytgate.Gate.
		if !w.gate.Open(ctx) {
			if !w.sleep(ctx, w.d.PollInterval) {
				return
			}
			continue
		}
		claimed := w.claim()
		if claimed == nil {
			if !w.sleep(ctx, w.d.PollInterval) {
				return
			}
			continue
		}
		w.refresh(ctx, claimed)
		if !w.sleep(ctx, w.d.PollInterval) {
			return
		}
	}
}

// claim picks the next channel to refresh: the weekly rotation first, and only
// when nothing there is due, the never-resolved backlog. Due work always wins;
// the backlog drains in the gaps, which is the right priority — a channel
// already showing a name and an avatar can wait, one showing nothing cannot
// wait *instead* of it.
func (w *Worker) claim() *channels.Channel {
	now := w.d.Now().UTC().Format(store.TimeLayout)
	ch := w.d.Refresher.Channels

	due, err := ch.ClaimDueMetadata(now)
	if err != nil {
		w.d.Logger.Error("claim due failed", logging.Err(err))
		return nil
	}
	if due != nil {
		return due
	}
	unresolved, err := ch.ClaimUnresolved(now)
	if err != nil {
		w.d.Logger.Error("claim unresolved failed", logging.Err(err))
		return nil
	}
	return unresolved
}

// refresh re-reads one channel under a panic guard, then settles it. It takes
// the row the claim already matched rather than an id: re-reading it here would
// be a second query for a row we are holding, and its error path was one of the
// ways an attempt could end without recording itself.
//
// Settling happens on EVERY outcome — success, failure, or a recovered panic.
// An outcome that skipped it would leave the channel claimable forever and the
// worker would retry it every poll, which is exactly the hammering the whole
// design avoids. Nothing else is recorded: a failed refresh must not feed the
// dead-scan counter that auto-unsubscribes channels, because that decision
// belongs to the scan scheduler, which guards it against peeq's own cookie
// being the real problem.
func (w *Worker) refresh(ctx context.Context, cached *channels.Channel) {
	channelID := cached.ID
	var err error
	defer func() {
		// This parses yt-dlp output and remote HTTP responses, both external
		// input. An unrecovered panic here would take down the whole process,
		// so it is contained the way every other peeq worker contains one.
		if r := recover(); r != nil {
			w.d.Logger.Error("recovered from panic", "channel_id", channelID, "panic", r)
		}
		if err != nil && ctx.Err() != nil {
			// Process shutdown mid-resolve: the channel is not rescheduled a
			// week out and no attempt is recorded against it — it is still due,
			// and the next boot claims it again. A resolve that COMPLETED before
			// the shutdown landed settles normally: its row is written and a
			// second full resolve at boot would be wasted work.
			return
		}
		if ytdlp.IsRefused(err) {
			// The gate closed while the call waited its turn. Unsettled, the
			// channel is claimed again once Run's own gate lets a pass
			// through; until then that gate is what keeps this from looping.
			return
		}
		w.settle(channelID)
	}()

	// The cap runs from when yt-dlp starts, not from when Resolve is entered.
	// This worker is on the BACKGROUND lane, so it queues behind every other
	// Runner call in flight; timing from entry counted that wait against the
	// process and killed a refresh that had not yet been allowed to begin.
	// The failure path here stamps resolve_ok = 0 — the one state peeq uses to
	// mean "this needs your attention" — so the channel got flagged for having
	// been patient.
	//
	// Resolve makes exactly one yt-dlp call (Resolver.ResolveChannel), so the
	// hook fires once and the cap covers that call. The two image fetches
	// after it are turns of their own in the YouTube queue and run on the
	// uncapped ctx (ytdlp.Uncapped), so waiting for them cannot fire it.
	//
	// A cap that fired means yt-dlp really did stall — the hook only arms the
	// timer once the process is running — so it is reported as such rather
	// than as the bare "context canceled" it surfaces as. See ytdlp.CallWithCap
	// for how a stall is told apart from a gate refusal and from a shutdown.
	var stalled bool
	stalled, err = ytdlp.CallWithCap(ctx, w.d.ResolveTimeout, func(c context.Context) error {
		return w.d.Refresher.Resolve(withParent(c, ctx), channelID, cached)
	})
	if err != nil && ctx.Err() != nil {
		// Shutdown mid-refresh: not a failure, not a stall. See the deferred
		// settle above for why nothing is written.
		return
	}
	if ytdlp.IsRefused(err) {
		// Not a failed refresh: nothing was asked of YouTube. No Activity
		// row, the cookie or the kill switch already says why.
		w.d.Logger.Info("channel metadata refresh refused", "channel_id", channelID, logging.Err(err))
		return
	}
	if err != nil {
		summary := "metadata refresh failed"
		if stalled {
			summary = "metadata refresh stalled"
			w.d.Logger.Warn("channel metadata refresh stalled",
				"channel_id", channelID, "after", w.d.ResolveTimeout)
		}
		w.d.Logger.Warn("channel metadata refresh failed", "channel_id", channelID, logging.Err(err))
		name := cached.Name
		if name == "" {
			name = channelID
		}
		activity.Record(w.d.Activity, activity.Event{
			Kind: activity.KindChannelMeta, Outcome: activity.OutcomeWarn,
			SubjectID: channelID, Subject: name, Summary: summary,
		})
		return
	}
	w.d.Logger.Info("channel metadata refreshed", "channel_id", channelID)
}

// settle takes the channel back out of the claim set, whatever happened to it.
// This is the loop-breaker, and it has to cover BOTH claim queries, because
// each is held off by a different column:
//
//   - the weekly rotation is held off by next_meta_refresh_at, pushed out to
//     the channel's own slot in the 7-day cycle;
//   - the never-read backlog is held off by channels.resolved_at, stamped only
//     if nothing else stamped it already.
//
// Rescheduling alone is not enough. An unsubscribed backlog channel has no
// subscriptions row, so MarkMetaRefreshed matches zero rows and reports no
// error — and if the attempt also died before Resolve could record itself (a
// panic mid-parse), resolved_at stays
// NULL and ClaimUnresolved returns that same channel on the next poll, forever.
// The conditional stamp closes that path without ever overwriting a real
// outcome.
func (w *Worker) settle(channelID string) {
	next := w.nextRefreshAt(channelID)
	if err := w.d.Refresher.Channels.MarkMetaRefreshed(channelID, next); err != nil {
		w.d.Logger.Error("reschedule failed", "channel_id", channelID, logging.Err(err))
	}
	now := w.d.Now().UTC().Format(store.TimeLayout)
	if err := w.d.Refresher.Channels.MarkResolveAttemptedIfUnset(channelID, now); err != nil {
		w.d.Logger.Error("record attempt failed", "channel_id", channelID, logging.Err(err))
	}
}

// nextRefreshAt is the worker's own slot lookup: it reads the channel's rank
// among current subscriptions and returns the instant its next refresh belongs
// on. A failed rank query falls back to a plain interval — losing the even
// spacing for one cycle is cosmetic, whereas failing to reschedule would leave
// the channel claimable on every poll.
//
// A channel with no subscriptions row (the never-resolved backlog is mostly
// unsubscribed) still gets an answer — SubscriptionRank counts the ids below it
// and reports where it WOULD sit — and the answer is simply thrown away:
// MarkMetaRefreshed matches no row for it, so nothing is written. The backlog is
// held off by channels.resolved_at instead.
func (w *Worker) nextRefreshAt(channelID string) string {
	rank, count, err := w.d.Refresher.Channels.SubscriptionRank(channelID)
	if err != nil {
		w.d.Logger.Error("subscription rank failed", "channel_id", channelID, logging.Err(err))
		return w.d.Now().Add(refreshInterval).UTC().Format(store.TimeLayout)
	}
	return NextRefreshAt(w.d.Now(), rank, count)
}

// NextRefreshAt returns the instant the channel ranked rank-of-count should
// next be refreshed, in the SQLite text form next_meta_refresh_at is stored in.
//
// The weekly rotation is spread exactly like the daily scan and for exactly the
// same reason — see scan.NextScanAt for the argument in full. Each subscription
// owns a slot in the 7-day cycle (44 channels land 3.8 hours apart), and the
// search starts half a cycle out so a refresh pulled forward cannot immediately
// repeat. Migration 0005 scattered these rows once; a slot keeps them scattered
// through the restarts and cookie expiries that used to re-gather them.
//
// The half-scan-slot offset is what keeps this rotation off the scan grid, and
// without it the two collide by construction rather than by accident. A refresh
// slot is rank*7d/count; a week is an exact multiple of a day, so that instant
// taken modulo 24h is always a whole multiple of 24h/count — which is to say
// always exactly on some channel's scan minute, for every rank and every fleet
// size. Every refresh landed on a scan, not occasionally but always; the
// scarcity of refreshes (one a week each, against a scan a day) is the only
// reason it read as intermittent. Shifting the whole refresh lattice by half a
// scan slot puts each refresh midway between the two scans it used to sit on:
// 16.4 minutes clear on either side at production's 44 channels, which is the
// most the 32.7-minute scan grid has to give.
//
// The same-channel case is a separate question and the offset only half
// answers it. A refresh still comes due NEAR its own channel's scan for the
// ranks where 6*rank is congruent to 0 or -1 modulo the fleet size — those two
// residues put it half a scan slot either side — but half a scan slot is
// 12h/count, so whether ClaimDueMetadata still defers them depends on the fleet
// size: at production's 44 that is 16 minutes, inside ScanQuietWindow, and they
// are deferred exactly as before; below about 24 channels the offset clears the
// window and they simply run. Both outcomes are fine, and the deferral is the
// quiet window working. It is written down because the weekly recurrence looks
// like a stuck channel and is not.
//
// The small duplication with the scan package stays deliberate: importing it
// for twenty lines would tie two schedulers together that share only an idea.
func NextRefreshAt(now time.Time, rank, count int) string {
	slot := sched.Slot(rank, count, refreshInterval) + scanSlotOffset(count)
	return sched.NextSlotAfter(now.Add(refreshInterval/2), refreshInterval, slot).Format(store.TimeLayout)
}

// scanSlotOffset is half the width of one scan slot — the shift that lands a
// refresh between two scans instead of on one. A fleet of zero has no grid to
// dodge and no channel to schedule; it yields no offset rather than dividing by
// its size.
func scanSlotOffset(count int) time.Duration {
	if count <= 0 {
		return 0
	}
	return scanDay / time.Duration(2*count)
}

// sleep waits d, returning false if ctx was cancelled first.
func (w *Worker) sleep(ctx context.Context, d time.Duration) bool {
	return run.Sleep(ctx, d)
}
