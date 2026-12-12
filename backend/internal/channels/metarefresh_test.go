package channels

import (
	"fmt"
	"testing"
)

// seedSubscribed adds and subscribes channelID, then sets its metadata
// schedule explicitly. Subscribe seeds next_meta_refresh_at a week out on its
// own, which is right for production and useless for a test that wants to say
// "this one is due".
func seedSubscribed(t *testing.T, s *Store, channelID, nextMetaRefreshAt string) {
	t.Helper()
	if err := s.Upsert(Channel{ID: channelID, Name: channelID}); err != nil {
		t.Fatalf("upsert %s: %v", channelID, err)
	}
	if err := s.MarkAdded(channelID, "2026-01-01 00:00:00"); err != nil {
		t.Fatalf("add %s: %v", channelID, err)
	}
	if err := s.Subscribe(channelID, "2026-01-01 00:00:00"); err != nil {
		t.Fatalf("subscribe %s: %v", channelID, err)
	}
	if err := s.MarkMetaRefreshed(channelID, nextMetaRefreshAt); err != nil {
		t.Fatalf("schedule %s: %v", channelID, err)
	}
}

// setScan writes a subscription's scan columns directly. The scan scheduler
// owns MarkScanned in production; here the point is only to place a scan at a
// chosen distance from now.
func setScan(t *testing.T, s *Store, channelID, lastScannedAt, nextScanAt string) {
	t.Helper()
	_, err := s.DB().Exec(
		`UPDATE subscriptions SET last_scanned_at = ?, next_scan_at = ? WHERE channel_id = ?`,
		lastScannedAt, nextScanAt, channelID)
	if err != nil {
		t.Fatalf("set scan %s: %v", channelID, err)
	}
}

const metaNow = "2026-07-22 12:00:00"

func TestClaimDueMetadata_picksTheMostOverdue(t *testing.T) {
	s := newTestStore(t)
	seedSubscribed(t, s, "UCfresh", "2026-07-29 12:00:00") // not due
	seedSubscribed(t, s, "UCdue", "2026-07-22 11:00:00")   // due, 1h late
	seedSubscribed(t, s, "UCstale", "2026-07-20 12:00:00") // due, 2d late
	setScan(t, s, "UCdue", "", "2026-07-23 12:00:00")
	setScan(t, s, "UCstale", "", "2026-07-23 12:00:00")

	got, err := s.ClaimDueMetadata(metaNow)
	if err != nil {
		t.Fatalf("claim: %v", err)
	}
	if got == nil || got.ID != "UCstale" {
		t.Fatalf("claimed = %+v; want UCstale", got)
	}

	// Rescheduling takes it out of the due set.
	if err := s.MarkMetaRefreshed("UCstale", "2026-07-29 12:00:00"); err != nil {
		t.Fatalf("mark: %v", err)
	}
	if got, err := s.ClaimDueMetadata(metaNow); err != nil || got == nil || got.ID != "UCdue" {
		t.Fatalf("claimed = %+v err=%v; want UCdue after rescheduling UCstale", got, err)
	}
}

// TestClaimDueMetadata_keepsAwayFromScans is the anti-hammering rule: a
// metadata refresh and a video scan are two yt-dlp calls against the same
// channel, and firing them minutes apart is exactly the traffic shape that
// gets an account throttled.
func TestClaimDueMetadata_keepsAwayFromScans(t *testing.T) {
	for _, tc := range []struct {
		name                      string
		lastScannedAt, nextScanAt string
		wantClaimed               bool
	}{
		{"scan minutes ago", "2026-07-22 11:50:00", "2026-07-23 11:50:00", false},
		{"scan due in minutes", "2026-07-21 11:50:00", "2026-07-22 12:10:00", false},
		// A backed-off subscription carries a next_scan_at in the PAST. Reading
		// that as "a scan is imminent" would park the metadata refresh forever
		// for exactly the channels most likely to need re-reading.
		{"overdue scan does not count as imminent", "2026-07-22 09:00:00", "2026-07-22 08:00:00", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := newTestStore(t)
			seedSubscribed(t, s, "UCa", "2026-07-20 12:00:00")
			setScan(t, s, "UCa", tc.lastScannedAt, tc.nextScanAt)

			got, err := s.ClaimDueMetadata(metaNow)
			if err != nil {
				t.Fatalf("claim: %v", err)
			}
			if (got != nil) != tc.wantClaimed {
				t.Fatalf("claimed = %+v; want claimed=%v", got, tc.wantClaimed)
			}
		})
	}
}

// TestClaimUnresolved_coversExactlyTheListedNeverRead covers the never-read
// backlog: added and download-only channels are in it (they show in the
// list), a cache-only one is not (every glance would cost a YouTube request),
// and a FAILED attempt's resolved_at stamp is enough to take a channel out,
// or failures would be re-read forever.
func TestClaimUnresolved_coversExactlyTheListedNeverRead(t *testing.T) {
	s := newTestStore(t)
	if err := s.Upsert(Channel{ID: "UCcache", Name: "Cache"}); err != nil {
		t.Fatalf("upsert: %v", err)
	}
	if err := s.Upsert(Channel{ID: "UCread", Name: "Read", ResolvedAt: "2026-07-01 00:00:00"}); err != nil {
		t.Fatalf("upsert: %v", err)
	}
	if err := s.MarkAdded("UCread", "2026-01-01 00:00:00"); err != nil {
		t.Fatalf("mark added: %v", err)
	}
	if err := s.Upsert(Channel{ID: "UCnew", Name: "New"}); err != nil {
		t.Fatalf("upsert: %v", err)
	}
	if err := s.MarkAdded("UCnew", "2026-02-01 00:00:00"); err != nil {
		t.Fatalf("mark added: %v", err)
	}
	if err := s.Upsert(Channel{ID: "UCdl", Name: "From A Download"}); err != nil {
		t.Fatalf("upsert: %v", err)
	}
	mustExec(t, s.DB(), `INSERT INTO videos (id,url,channel_id,status) VALUES ('v1','u','UCdl','downloaded')`)

	claimed := map[string]bool{}
	for range 3 {
		got, err := s.ClaimUnresolved(metaNow)
		if err != nil {
			t.Fatalf("claim: %v", err)
		}
		if got == nil {
			break
		}
		claimed[got.ID] = true
		if err := s.MarkResolveAttempted(got.ID, "2026-07-22 12:00:00"); err != nil {
			t.Fatalf("mark attempted: %v", err)
		}
	}
	if len(claimed) != 2 || !claimed["UCnew"] || !claimed["UCdl"] {
		t.Fatalf("claimed = %v; want exactly UCnew and UCdl", claimed)
	}
}

// TestClaimUnresolved_keepsAwayFromScans asserts the backlog honours the same
// quiet window. Most backlog channels are unsubscribed and have no scan at
// all — the LEFT JOIN is what keeps those claimable.
func TestClaimUnresolved_keepsAwayFromScans(t *testing.T) {
	s := newTestStore(t)
	if err := s.Upsert(Channel{ID: "UCsub"}); err != nil {
		t.Fatalf("upsert: %v", err)
	}
	if err := s.MarkAdded("UCsub", "2026-01-01 00:00:00"); err != nil {
		t.Fatalf("mark added: %v", err)
	}
	if err := s.Subscribe("UCsub", "2026-01-01 00:00:00"); err != nil {
		t.Fatalf("subscribe: %v", err)
	}
	setScan(t, s, "UCsub", "2026-07-22 11:50:00", "2026-07-23 11:50:00")

	if got, err := s.ClaimUnresolved(metaNow); err != nil || got != nil {
		t.Fatalf("claimed a channel scanned ten minutes ago (got=%+v, err=%v)", got, err)
	}

	// An unsubscribed added channel has no subscriptions row and so nothing
	// to collide with.
	if err := s.Upsert(Channel{ID: "UCloose"}); err != nil {
		t.Fatalf("upsert: %v", err)
	}
	if err := s.MarkAdded("UCloose", "2026-01-02 00:00:00"); err != nil {
		t.Fatalf("mark added: %v", err)
	}
	got, err := s.ClaimUnresolved(metaNow)
	if err != nil {
		t.Fatalf("claim: %v", err)
	}
	if got == nil || got.ID != "UCloose" {
		t.Fatalf("claimed = %+v; want UCloose", got)
	}
}

// TestSubscribe_jittersTheMetadataSchedule is the anti-convoy guarantee: a bulk
// import subscribes many channels in one tight loop, and their first metadata
// refresh must be spread across the 7-day window rather than stamped with one
// identical due time (or left NULL, which would never refresh).
func TestSubscribe_jittersTheMetadataSchedule(t *testing.T) {
	s := newTestStore(t)
	const n = 20
	for i := 0; i < n; i++ {
		id := fmt.Sprintf("UC%02d", i)
		if err := s.Upsert(Channel{ID: id}); err != nil {
			t.Fatalf("upsert %s: %v", id, err)
		}
		if err := s.Subscribe(id, "2026-07-22 12:00:00"); err != nil {
			t.Fatalf("subscribe %s: %v", id, err)
		}
	}

	rows, err := s.DB().Query(`SELECT COALESCE(next_meta_refresh_at, '') FROM subscriptions`)
	if err != nil {
		t.Fatalf("read schedules: %v", err)
	}
	defer rows.Close()
	seen := map[string]struct{}{}
	for rows.Next() {
		var v string
		if err := rows.Scan(&v); err != nil {
			t.Fatalf("scan: %v", err)
		}
		if v == "" {
			t.Fatal("a subscribed channel has a NULL metadata schedule")
		}
		seen[v] = struct{}{}
	}
	// 10080 buckets and 20 draws: an all-identical spread is astronomically
	// unlikely, so >1 distinct value is a reliable signal the jitter is live.
	if len(seen) < 2 {
		t.Fatalf("batch subscribe produced %d distinct due time(s); expected a jittered spread", len(seen))
	}

	var outOfWindow int
	if err := s.DB().QueryRow(
		`SELECT COUNT(*) FROM subscriptions
		  WHERE next_meta_refresh_at < datetime('now', '-2 minutes')
		     OR next_meta_refresh_at > datetime('now', '+7 days', '+2 minutes')`).Scan(&outOfWindow); err != nil {
		t.Fatalf("window check: %v", err)
	}
	if outOfWindow != 0 {
		t.Fatalf("%d channel(s) scheduled outside the 7-day window", outOfWindow)
	}
}

// TestMarkResolveAttemptedIfUnset covers the worker's loop-breaker backstop:
// it must stamp a never-read channel (taking it out of the backlog) and must
// NOT touch one that already carries an outcome.
func TestMarkResolveAttemptedIfUnset(t *testing.T) {
	s := newTestStore(t)
	if err := s.Upsert(Channel{ID: "UCnever"}); err != nil {
		t.Fatalf("upsert: %v", err)
	}
	if err := s.SaveResolved(Channel{ID: "UCdone", Name: "Read", ResolvedAt: "2026-07-01 00:00:00"}); err != nil {
		t.Fatalf("save resolved: %v", err)
	}

	for _, id := range []string{"UCnever", "UCdone"} {
		if err := s.MarkResolveAttemptedIfUnset(id, "2026-07-22 12:00:00"); err != nil {
			t.Fatalf("mark %s: %v", id, err)
		}
	}

	never, err := s.Get("UCnever")
	if err != nil || never == nil || never.ResolvedAt != "2026-07-22 12:00:00" {
		t.Fatalf("never-read channel was not stamped: %+v err=%v", never, err)
	}
	done, err := s.Get("UCdone")
	if err != nil || done == nil || done.ResolvedAt != "2026-07-01 00:00:00" || !done.ResolveOk {
		t.Fatalf("an existing outcome was overwritten: %+v err=%v", done, err)
	}
}
