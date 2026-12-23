package httpapi

import (
	"net/http"
	"strconv"
	"strings"

	"github.com/trick77/peeq/internal/activity"
	"github.com/trick77/ship/kit/httpx"
)

// ActivityReader is the read side of the activity log the Activity page needs.
// Declared here (not server.go) so the activity import stays confined to this
// file, matching the SummaryLister pattern. The real *activity.Store satisfies it.
type ActivityReader interface {
	Recent(beforeID int64, limit int, search string) (activity.Page, error)
	RetainedMax() int
}

// ActivityWriter is the write side, needed by exactly one handler: the yt-dlp
// Update button, which replaces the binary every download depends on. That
// install is the one user-triggered event the activity log keeps (see the
// package doc) — the log is where a later "why did downloads start behaving
// differently?" gets answered, and it used to be recorded here by a timer
// until installing became a button.
//
// Record never returns an error by design, so a handler can call it without a
// failure path. The real *activity.Store satisfies it.
type ActivityWriter interface {
	Record(activity.Event)
}

const (
	activityDefaultLimit = 40
	activityMaxLimit     = 100
	// upcomingCap bounds the future projection: how many scheduled items Activity
	// renders, and the ceiling on each per-source query so a large subscription
	// list can't turn one request into a full table scan per source.
	upcomingCap = 20
)

type activityListResponse struct {
	Events      []activity.Event `json:"events"`
	HasMore     bool             `json:"has_more"`
	RetainedMax int              `json:"retained_max"`
}

// handleActivityList serves the past half of the agenda: a keyset page of the
// log, newest first. `before` is the id to page back from (0 = newest);
// `limit` defaults to 40 and is clamped to 100; `q` narrows to rows whose
// subject, summary or detail contains it. Nil store → 503, matching every other
// optional dependency.
func (s *server) handleActivityList(w http.ResponseWriter, r *http.Request) {
	if s.activity == nil {
		httpx.WriteError(w, http.StatusServiceUnavailable, "activity is not configured")
		return
	}
	before, _ := strconv.ParseInt(r.URL.Query().Get("before"), 10, 64)
	limit := activityDefaultLimit
	if l, err := strconv.Atoi(r.URL.Query().Get("limit")); err == nil && l > 0 {
		limit = l
	}
	if limit > activityMaxLimit {
		limit = activityMaxLimit
	}

	// Trimmed here rather than in the store: a query of nothing but spaces is a
	// user typing, not a filter, and the store should not have to know that.
	search := strings.TrimSpace(r.URL.Query().Get("q"))

	page, err := s.activity.Recent(before, limit, search)
	if err != nil {
		httpx.ServerError(w, r, err, "list activity failed")
		return
	}
	events := page.Events
	if events == nil {
		events = []activity.Event{}
	}
	httpx.WriteJSON(w, http.StatusOK, activityListResponse{
		Events: events, HasMore: page.HasMore, RetainedMax: s.activity.RetainedMax(),
	})
}

type upcomingResponse struct {
	Items     []activity.UpcomingItem `json:"items"`
	Truncated int                     `json:"truncated"`
}

// handleActivityUpcoming serves peeq's own timed schedule: a live projection
// over the existing schedules (never stored). It gathers the soonest channel
// scans and metadata refreshes, merges them, caps at 20, and reports how many
// were dropped for the edge label. A store that errors fails the request: a
// projection that silently dropped one of its sources would show a schedule
// with half its rows missing and no sign that anything was wrong.
//
// Pending downloads and summaries used to be projected here too, as ordered
// (untimed) items. Activity now renders those from the jobs and summaries the
// client already holds, with live progress the projection never had, so
// emitting them here would print every waiting download twice. Dropping them
// also hands the whole cap back to the timed items: ordered ones sorted ahead
// of every timed one in Merge and shared the same budget of 20, so a backlog of
// 20+ pending downloads used to return no scheduled items at all — the schedule
// section vanished exactly when peeq was busiest.
func (s *server) handleActivityUpcoming(w http.ResponseWriter, r *http.Request) {
	var items []activity.UpcomingItem

	if s.channels != nil {
		scans, err := s.channels.ScanDueSoon(upcomingCap)
		if err != nil {
			httpx.ServerError(w, r, err, "load upcoming failed")
			return
		}
		for _, c := range scans {
			items = append(items, activity.UpcomingItem{
				At: c.At, Kind: activity.KindScan, SubjectID: c.ChannelID,
				Subject: c.Name, Summary: "channel scan",
			})
		}
		metas, err := s.channels.MetaDueSoon(upcomingCap)
		if err != nil {
			httpx.ServerError(w, r, err, "load upcoming failed")
			return
		}
		for _, c := range metas {
			items = append(items, activity.UpcomingItem{
				At: c.At, Kind: activity.KindChannelMeta, SubjectID: c.ChannelID,
				Subject: c.Name, Summary: "metadata refresh",
			})
		}
	}
	merged, truncated := activity.Merge(items, upcomingCap)
	if merged == nil {
		merged = []activity.UpcomingItem{}
	}
	httpx.WriteJSON(w, http.StatusOK, upcomingResponse{Items: merged, Truncated: truncated})
}
