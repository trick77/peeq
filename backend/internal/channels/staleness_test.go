package channels

import "testing"

// fixedNow is the single reference instant every dormancy test seeds against,
// so the offset between "now" and each seeded discovered_at stays visible.
const fixedNow = "2026-07-20 12:00:00"

// subscribedChannel adds and subscribes a channel; a channels row alone is
// only a metadata cache.
func subscribedChannel(t *testing.T, st *Store, id string, subscribe bool) {
	t.Helper()
	if err := st.Upsert(Channel{ID: id, Name: id}); err != nil {
		t.Fatal(err)
	}
	if err := st.MarkAdded(id, "2000-01-01 00:00:00"); err != nil {
		t.Fatal(err)
	}
	if subscribe {
		if err := st.Subscribe(id, "2000-01-01 00:00:00"); err != nil {
			t.Fatal(err)
		}
	}
}

// TestDormantChannels_flagsOnlyQuietSubscribedChannels pairs a discovery just
// outside DormantAfter with one just inside (a flipped comparison fails one
// of them), and pins that absent data is not evidence (no videos) and that
// unsubscribed channels are ignored.
func TestDormantChannels_flagsOnlyQuietSubscribedChannels(t *testing.T) {
	st := newTestStore(t)
	db := st.DB()
	subscribedChannel(t, st, "UCold", true)
	subscribedChannel(t, st, "UCrecent", true)
	subscribedChannel(t, st, "UCnovideos", true)
	subscribedChannel(t, st, "UCunsub", false)
	// 7 months before fixedNow: outside the (5-7 month) window; 5 months: inside.
	mustExec(t, db, `INSERT INTO channel_videos (video_id, channel_id, state, discovered_at) VALUES
		('v1', 'UCold', 'seen', '2025-12-20 12:00:00'),
		('v2', 'UCrecent', 'seen', '2026-02-20 12:00:00'),
		('v3', 'UCunsub', 'seen', '2025-12-20 12:00:00')`)

	got, err := st.DormantChannels(fixedNow)
	if err != nil {
		t.Fatalf("dormant channels: %v", err)
	}
	if len(got) != 1 || got[0].ChannelID != "UCold" || got[0].Name != "UCold" || got[0].LastVideoAt == "" {
		t.Fatalf("dormant channels = %+v, want only UCold flagged", got)
	}
}

// TestDismissDormant_suppressesThenReArms: a dismissal hides the flag, but
// is not permanent — a channel that posts again and then goes quiet a second
// time must be flagged again.
func TestDismissDormant_suppressesThenReArms(t *testing.T) {
	st := newTestStore(t)
	db := st.DB()
	subscribedChannel(t, st, "UC1", true)
	mustExec(t, db, `INSERT INTO channel_videos (video_id, channel_id, state, discovered_at)
VALUES ('v1', 'UC1', 'seen', '2025-12-20 12:00:00')`)

	if got, err := st.DormantChannels(fixedNow); err != nil || len(got) != 1 {
		t.Fatalf("precondition: dormant channels = %+v err=%v, want UC1 flagged", got, err)
	}
	if ok, err := st.DismissDormant("UC1", fixedNow); err != nil || !ok {
		t.Fatalf("dismiss dormant: ok=%v err=%v", ok, err)
	}
	if got, err := st.DormantChannels(fixedNow); err != nil || len(got) != 0 {
		t.Fatalf("dormant channels after dismiss = %+v err=%v, want none", got, err)
	}

	mustExec(t, db, `INSERT INTO channel_videos (video_id, channel_id, state, discovered_at)
VALUES ('v2', 'UC1', 'seen', datetime(?, '+1 second'))`, fixedNow)
	got, err := st.DormantChannels("2027-02-20 12:00:00")
	if err != nil {
		t.Fatalf("dormant channels: %v", err)
	}
	if len(got) != 1 || got[0].ChannelID != "UC1" {
		t.Fatalf("dormant channels = %+v, want UC1 re-flagged after newer discovery", got)
	}
}

func TestRecordDeadScan_countsAndResets(t *testing.T) {
	st := newTestStore(t)
	subscribedChannel(t, st, "UC1", true)
	for i, want := range []int{1, 2} {
		got, err := st.RecordDeadScan("UC1")
		if err != nil || got != want {
			t.Fatalf("record dead scan #%d = %d err=%v, want %d", i+1, got, err, want)
		}
	}
	if err := st.ResetDeadScan("UC1"); err != nil {
		t.Fatalf("reset dead scan: %v", err)
	}
	if got, err := st.RecordDeadScan("UC1"); err != nil || got != 1 {
		t.Fatalf("dead scan count after reset+one scan = %d err=%v, want 1", got, err)
	}
}

// TestAutoUnsubscribe_removesOnlyTheSubscription is the "nothing is
// destroyed" promise the UI makes: only the subscriptions row goes, never the
// channel, its ledger rows or its videos; the record is what the channel
// page's "Gone from YouTube" reads.
func TestAutoUnsubscribe_removesOnlyTheSubscription(t *testing.T) {
	st := newTestStore(t)
	db := st.DB()
	subscribedChannel(t, st, "UC1", true)
	mustExec(t, db, `INSERT INTO videos (id,url,channel_id,status,media_path) VALUES ('v1','u','UC1','downloaded','/m/v1.mp4')`)
	mustExec(t, db, `INSERT INTO channel_videos (video_id, channel_id, state) VALUES ('v1','UC1','queued')`)

	const at = "2026-07-20 12:00:00"
	if err := st.AutoUnsubscribe("UC1", ReasonDeleted, at); err != nil {
		t.Fatalf("auto unsubscribe: %v", err)
	}

	for q, want := range map[string]int{
		`SELECT count(*) FROM channels WHERE id='UC1'`:               1,
		`SELECT count(*) FROM channel_videos WHERE channel_id='UC1'`: 1,
		`SELECT count(*) FROM videos WHERE channel_id='UC1'`:         1,
		`SELECT count(*) FROM subscriptions WHERE channel_id='UC1'`:  0,
	} {
		var n int
		if err := db.QueryRow(q).Scan(&n); err != nil || n != want {
			t.Fatalf("%q -> n=%d err=%v, want %d", q, n, err, want)
		}
	}
	got, err := st.AutoUnsubscribeFor("UC1")
	if err != nil || got == nil || got.Reason != ReasonDeleted || got.At != at {
		t.Fatalf("AutoUnsubscribeFor = %+v err=%v", got, err)
	}
	// A channel never auto-unsubscribed is absence, not failure.
	if none, err := st.AutoUnsubscribeFor("UCother"); err != nil || none != nil {
		t.Fatalf("AutoUnsubscribeFor(unknown) = %+v err=%v, want nil", none, err)
	}
}

// TestAutoUnsubscribe_secondDeathAfterManualResubscribe_updatesRecord pins
// the ON CONFLICT DO UPDATE branch: a plain Subscribe does NOT clear the
// prior record, and a second death must update it, not abort on the
// channel_id PRIMARY KEY and leave the channel silently subscribed. Clear
// then empties the list.
func TestAutoUnsubscribe_secondDeathAfterManualResubscribe_updatesRecord(t *testing.T) {
	st := newTestStore(t)
	subscribedChannel(t, st, "UC1", true)
	if err := st.AutoUnsubscribe("UC1", ReasonDeleted, "2026-07-20 12:00:00"); err != nil {
		t.Fatalf("first auto unsubscribe: %v", err)
	}
	if err := st.Subscribe("UC1", "2026-07-21 00:00:00"); err != nil {
		t.Fatalf("manual resubscribe: %v", err)
	}
	const secondDeath = "2026-08-20 12:00:00"
	if err := st.AutoUnsubscribe("UC1", ReasonDeleted, secondDeath); err != nil {
		t.Fatalf("second auto unsubscribe (must not abort on PK conflict): %v", err)
	}
	list, err := st.AutoUnsubscribedList()
	if err != nil {
		t.Fatalf("auto unsubscribed list: %v", err)
	}
	if len(list) != 1 || list[0].ID != "UC1" || list[0].At != secondDeath {
		t.Fatalf("auto unsubscribed list = %+v, want UC1 at the second death", list)
	}

	if err := st.ClearAutoUnsubscribe("UC1"); err != nil {
		t.Fatalf("clear auto unsubscribe: %v", err)
	}
	if list, err := st.AutoUnsubscribedList(); err != nil || len(list) != 0 {
		t.Fatalf("auto unsubscribed list = %+v err=%v, want empty after clear", list, err)
	}
}
