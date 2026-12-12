package channels

import (
	"context"
	"database/sql"
	"path/filepath"
	"testing"

	"github.com/trick77/peeq/internal/rag"
	"github.com/trick77/peeq/internal/store"
)

// newTestStore opens a migrated temp DB and returns a channels Store backed
// by it, mirroring internal/jobs/store_test.go's openTestDB helper.
func newTestStore(t *testing.T) *Store {
	t.Helper()
	db, err := store.Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatalf("open test db: %v", err)
	}
	if err := store.Migrate(t.Context(), db); err != nil {
		t.Fatalf("migrate test db: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })
	return New(db)
}

func TestSearchable_isSubscribedOrKeepReads(t *testing.T) {
	s := newTestStore(t)
	for _, c := range []Channel{
		{ID: "UCsub", Name: "Sub", Handle: "@sub", Description: "subscribed"},
		{ID: "UCkeep", Name: "Keep"},
		{ID: "UCadded", Name: "Added only"},
		{ID: "UCcache", Name: "Cache only"},
		{ID: "UCgone", Name: "Removed but keep_reads"},
	} {
		if err := s.Upsert(c); err != nil {
			t.Fatal(err)
		}
	}
	for _, id := range []string{"UCadded", "UCsub", "UCkeep"} {
		if err := s.MarkAdded(id, "2026-07-20 10:00:00"); err != nil {
			t.Fatal(err)
		}
	}
	// A cache-only row (never added, nothing downloaded) never shows, even
	// with keep_reads left set on it.
	if _, _, err := s.SetKeepReads("UCgone", true); err != nil {
		t.Fatal(err)
	}
	if err := s.Subscribe("UCsub", "2099-01-01 00:00:00"); err != nil {
		t.Fatal(err)
	}
	// keep_reads is on by default (0042); the two that are not "reads kept"
	// get there each their own way: Sub has it off, Added only has nothing
	// read in the first place (auto_summary off).
	if _, _, err := s.SetKeepReads("UCsub", false); err != nil {
		t.Fatal(err)
	}
	if _, _, err := s.SetAutoSummary("UCadded", false); err != nil {
		t.Fatal(err)
	}
	got, err := s.Searchable(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	// Added only is listed (keep_reads on: its deleted videos stay searchable)
	// but not labelled as keeping reads, since it reads nothing.
	if len(got) != 3 || got[0].ID != "UCadded" || got[1].ID != "UCkeep" || got[2].ID != "UCsub" {
		t.Fatalf("searchable = %+v, want Added only, Keep, Sub", got)
	}
	if got[0].Subscribed || got[0].KeepReads {
		t.Errorf("Added only = %+v", got[0])
	}
	if got[1].Subscribed || !got[1].KeepReads {
		t.Errorf("Keep = %+v", got[1])
	}
	if !got[2].Subscribed || got[2].KeepReads || got[2].Handle != "@sub" || got[2].Description != "subscribed" {
		t.Errorf("Sub = %+v", got[2])
	}
}

func TestKeepReadsOff_listsOnlyChannelsSwitchedOff(t *testing.T) {
	s := newTestStore(t)
	for _, id := range []string{"UCon", "UCoff"} {
		if err := s.Upsert(Channel{ID: id, Name: id}); err != nil {
			t.Fatal(err)
		}
	}
	if _, _, err := s.SetKeepReads("UCoff", false); err != nil {
		t.Fatal(err)
	}
	got, err := s.KeepReadsOff()
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || got[0] != "UCoff" {
		t.Fatalf("KeepReadsOff = %v, want [UCoff]", got)
	}
}

// TestUpsert_preservesAddedAt asserts re-caching a channel's metadata (which
// happens on every visit-triggered resolve) never silently un-adds it.
func TestUpsert_preservesAddedAt(t *testing.T) {
	s := newTestStore(t)
	if err := s.Upsert(Channel{ID: "UCx", Name: "Before"}); err != nil {
		t.Fatalf("upsert: %v", err)
	}
	if err := s.MarkAdded("UCx", "2026-07-20 10:00:00"); err != nil {
		t.Fatalf("mark added: %v", err)
	}
	if err := s.Upsert(Channel{ID: "UCx", Name: "After"}); err != nil {
		t.Fatalf("re-upsert: %v", err)
	}
	c, err := s.Get("UCx")
	if err != nil {
		t.Fatalf("get: %v", err)
	}
	if c.AddedAt == "" {
		t.Fatal("re-upsert cleared added_at")
	}
	if c.Name != "After" {
		t.Fatalf("Name = %q, want refreshed to %q", c.Name, "After")
	}
}

func TestChannels_addSubscribeClaim(t *testing.T) {
	st := newTestStore(t)

	if err := st.Upsert(Channel{ID: "UC1", Handle: "@one", Name: "One"}); err != nil {
		t.Fatal(err)
	}
	if err := st.Upsert(Channel{ID: "UC2", Name: "Two"}); err != nil {
		t.Fatal(err)
	}
	if err := st.MarkAdded("UC1", "2000-01-01 00:00:00"); err != nil {
		t.Fatal(err)
	}
	if err := st.MarkAdded("UC2", "2000-01-01 00:00:00"); err != nil {
		t.Fatal(err)
	}
	// Added only → ClaimDue returns nothing.
	if sub, err := st.ClaimDue("2999-01-01 00:00:00"); err != nil || sub != nil {
		t.Fatalf("no subscriptions yet: sub=%v err=%v", sub, err)
	}
	// Subscribe both, UC1 due earlier.
	if err := st.Subscribe("UC1", "2000-01-01 00:00:00"); err != nil {
		t.Fatal(err)
	}
	if err := st.Subscribe("UC2", "2000-06-01 00:00:00"); err != nil {
		t.Fatal(err)
	}
	sub, err := st.ClaimDue("2999-01-01 00:00:00")
	if err != nil || sub == nil || sub.ChannelID != "UC1" {
		t.Fatalf("want UC1 first, got %v err=%v", sub, err)
	}
	if sub.BaselinedAt != "" {
		t.Fatalf("new subscription must have NULL baselined_at, got %q", sub.BaselinedAt)
	}
	items, err := st.List("subscribed")
	if err != nil {
		t.Fatal(err)
	}
	if len(items) != 2 {
		t.Fatalf("subscribed count = %d, want 2", len(items))
	}
	// Unsubscribe keeps the channel added.
	if ok, err := st.Unsubscribe("UC2"); err != nil || !ok {
		t.Fatalf("unsubscribe: ok=%v err=%v", ok, err)
	}
	if items, _ := st.List("notsubscribed"); len(items) != 1 || items[0].ID != "UC2" {
		t.Fatalf("notsubscribed = %+v, want UC2", items)
	}
}

// TestChannels_updateConfigPartial_leavesOtherFieldUnchanged asserts a
// partial UpdateConfig call (nil pointer for one field) leaves that column
// exactly as it was, in both directions.
func TestChannels_updateConfigPartial_leavesOtherFieldUnchanged(t *testing.T) {
	st := newTestStore(t)
	if err := st.Upsert(Channel{ID: "UC1", Name: "One"}); err != nil {
		t.Fatal(err)
	}
	if err := st.Subscribe("UC1", "2000-01-01 00:00:00"); err != nil {
		t.Fatal(err)
	}
	adOn, format := true, "bestvideo+bestaudio"
	if _, _, ok, err := st.UpdateConfig("UC1", &adOn, &format); err != nil || !ok {
		t.Fatalf("seed config: ok=%v err=%v", ok, err)
	}

	// Partial: only autodownload. format_override must survive.
	adOff := false
	gotAD, gotFormat, ok, err := st.UpdateConfig("UC1", &adOff, nil)
	if err != nil || !ok {
		t.Fatalf("update autodownload only: ok=%v err=%v", ok, err)
	}
	if gotAD != false || gotFormat != "bestvideo+bestaudio" {
		t.Fatalf("got autodownload=%v format=%q, want false/bestvideo+bestaudio", gotAD, gotFormat)
	}

	// Partial: only format_override. autodownload must survive.
	newFormat := "worst"
	gotAD, gotFormat, ok, err = st.UpdateConfig("UC1", nil, &newFormat)
	if err != nil || !ok {
		t.Fatalf("update format only: ok=%v err=%v", ok, err)
	}
	if gotAD != false || gotFormat != "worst" {
		t.Fatalf("got autodownload=%v format=%q, want false/worst", gotAD, gotFormat)
	}
}

// TestList_downloadOnlyChannel covers the second way a channel earns a place
// in the list: it was never added, but the library holds a downloaded video
// from it (a video added by URL).
//
// The filter matrix is the assertion: the download-only row must NOT leak
// into "notsubscribed" (which means added but not followed), and the
// cache-only rows beside it must stay out of every filter.
func TestList_downloadOnlyChannel(t *testing.T) {
	st := newTestStore(t)
	db := st.DB()

	// Never added, one downloaded video — the "From downloads" case.
	st.Upsert(Channel{ID: "UCdl", Name: "From A Download"})
	mustExec(t, db, `INSERT INTO videos (id,url,channel_id,status) VALUES ('v1','u','UCdl','downloaded')`)
	// Never added, one QUEUED video — nothing downloaded yet, still invisible.
	st.Upsert(Channel{ID: "UCqueued", Name: "Queued Only"})
	mustExec(t, db, `INSERT INTO videos (id,url,channel_id,status) VALUES ('v2','u','UCqueued','queued')`)
	// Never added, nothing at all — a plain cache row from a page visit.
	st.Upsert(Channel{ID: "UCcache", Name: "Cache Only"})
	// Added but unsubscribed — the "Not subscribed" case, for contrast.
	st.Upsert(Channel{ID: "UCadded", Name: "Added"})
	if err := st.MarkAdded("UCadded", "2026-07-25 10:00:00"); err != nil {
		t.Fatalf("mark added: %v", err)
	}

	// Ordered by name, case-insensitive: "Added" before "From A Download".
	want := map[string][]string{
		"all":           {"UCadded", "UCdl"},
		"downloaded":    {"UCdl"},
		"notsubscribed": {"UCadded"},
		"subscribed":    nil,
		"autodownload":  nil,
	}
	for filter, ids := range want {
		items, err := st.List(filter)
		if err != nil {
			t.Fatalf("list %s: %v", filter, err)
		}
		var got []string
		for _, it := range items {
			got = append(got, it.ID)
		}
		if len(got) != len(ids) {
			t.Fatalf("filter %q = %v, want %v", filter, got, ids)
		}
		for i := range ids {
			if got[i] != ids[i] {
				t.Fatalf("filter %q = %v, want %v", filter, got, ids)
			}
		}
	}
}

// TestHasDownloads pins the predicate the delete and subscribe guards share
// with List. The queued video is the case that matters: VideoRefs would count
// it, and a guard written that way would unlock destructive actions on a
// channel nothing has ever been downloaded from.
func TestHasDownloads(t *testing.T) {
	st := newTestStore(t)
	db := st.DB()
	st.Upsert(Channel{ID: "UCdl", Name: "Downloaded"})
	mustExec(t, db, `INSERT INTO videos (id,url,channel_id,status) VALUES ('v1','u','UCdl','downloaded')`)
	st.Upsert(Channel{ID: "UCqueued", Name: "Queued"})
	mustExec(t, db, `INSERT INTO videos (id,url,channel_id,status) VALUES ('v2','u','UCqueued','queued')`)
	st.Upsert(Channel{ID: "UCempty", Name: "Empty"})

	for id, want := range map[string]bool{"UCdl": true, "UCqueued": false, "UCempty": false, "UCunknown": false} {
		got, err := st.HasDownloads(id)
		if err != nil {
			t.Fatalf("has downloads %s: %v", id, err)
		}
		if got != want {
			t.Fatalf("has downloads %s = %v, want %v", id, got, want)
		}
	}
}

// mustExec runs a statement against the raw db handle, failing the test on
// error. Used to seed rows the channels Store has no writer for.
func mustExec(t *testing.T, db *sql.DB, query string, args ...any) {
	t.Helper()
	if _, err := db.Exec(query, args...); err != nil {
		t.Fatalf("exec %q: %v", query, err)
	}
}

// TestDeleteCascade_removesEverything asserts DeleteCascade removes the
// channel and every row that belongs to it — subscription, ledger rows,
// videos, their jobs, and the vec_chunks/fts_chunks rows (virtual tables no
// FK cascade reaches) — while another channel's rows survive.
func TestDeleteCascade_removesEverything(t *testing.T) {
	st := newTestStore(t)
	db := st.DB()
	vec := make([]float32, 1536)
	for _, ch := range []string{"1", "2"} {
		id, v := "UC"+ch, "v"+ch
		st.Upsert(Channel{ID: id, Name: id})
		st.Subscribe(id, "2000-01-01 00:00:00")
		mustExec(t, db, `INSERT INTO videos (id,url,channel_id,status,media_path) VALUES (?,'u',?,'downloaded',?)`, v, id, "/m/"+v+".mp4")
		mustExec(t, db, `INSERT INTO download_jobs (video_id, state) VALUES (?,'done')`, v)
		mustExec(t, db, `INSERT INTO channel_videos (video_id, channel_id, state) VALUES (?,?,'queued')`, v, id)
		if err := rag.NewStore(db).ReplaceVideoChunks(context.Background(), v,
			rag.IndexMeta{Model: "e5", Dim: 1536, Rev: rag.ChunkRecipeRev},
			[]rag.ChunkRow{{Ordinal: 0, Text: "x", TokenCount: 1}}, [][]float32{vec}); err != nil {
			t.Fatalf("seed chunks for %s: %v", v, err)
		}
	}

	refs, err := st.VideoRefs("UC1")
	if err != nil || len(refs) != 1 || refs[0].MediaPath != "/m/v1.mp4" {
		t.Fatalf("refs = %+v err=%v", refs, err)
	}
	if err := st.DeleteCascade("UC1"); err != nil {
		t.Fatal(err)
	}
	counts := func(ch string) []string {
		return []string{
			`SELECT count(*) FROM channels WHERE id='UC` + ch + `'`,
			`SELECT count(*) FROM subscriptions WHERE channel_id='UC` + ch + `'`,
			`SELECT count(*) FROM channel_videos WHERE channel_id='UC` + ch + `'`,
			`SELECT count(*) FROM videos WHERE channel_id='UC` + ch + `'`,
			`SELECT count(*) FROM download_jobs WHERE video_id='v` + ch + `'`,
			`SELECT count(*) FROM transcript_chunks WHERE video_id='v` + ch + `'`,
		}
	}
	for want, ch := range []string{"1", "2"} {
		for _, q := range counts(ch) {
			var n int
			if err := db.QueryRow(q).Scan(&n); err != nil || n != want {
				t.Fatalf("%q → n=%d err=%v, want %d", q, n, err, want)
			}
		}
	}
	for _, q := range []string{`SELECT count(*) FROM vec_chunks`, `SELECT count(*) FROM fts_chunks`} {
		var n int
		if err := db.QueryRow(q).Scan(&n); err != nil || n != 1 {
			t.Fatalf("%q → n=%d err=%v, want 1 (UC1 purged, UC2 kept)", q, n, err)
		}
	}
}

// TestStats_indexedCountsEverySearchableVideo asserts IndexedCount is the
// channel's footprint in the search index, whatever the status: a tombstoned
// row and a kept inbox read are still searchable, a downloaded video not yet
// embedded is not, and another channel's chunks do not leak in.
func TestStats_indexedCountsEverySearchableVideo(t *testing.T) {
	s := newTestStore(t)
	db := s.DB()
	mustExec(t, db, `INSERT INTO videos (id,url,channel_id,status) VALUES
		('dl','u','UCa','downloaded'),
		('tomb','u','UCa','tombstoned'),
		('read','u','UCa','new'),
		('bare','u','UCa','downloaded'),
		('other','u','UCb','downloaded')`)
	mustExec(t, db, `INSERT INTO transcript_chunks (video_id,ordinal,text) VALUES
		('dl',0,'a'),('dl',1,'b'),('tomb',0,'c'),('read',0,'d'),('other',0,'e')`)

	st, err := s.Stats("UCa", "")
	if err != nil {
		t.Fatalf("stats: %v", err)
	}
	if st.IndexedCount != 3 {
		t.Fatalf("IndexedCount = %d, want 3 (dl, tomb, read)", st.IndexedCount)
	}
	if st.ArchivedCount != 2 {
		t.Fatalf("ArchivedCount = %d, want 2", st.ArchivedCount)
	}
}

// TestSaveResolved_storesPublishedFacts covers the success path: the numbers
// YouTube publishes land on the row, and resolve_ok records that the fetch
// actually worked.
func TestSaveResolved_storesPublishedFacts(t *testing.T) {
	s := newTestStore(t)
	if err := s.SaveResolved(Channel{
		ID: "UCa", Name: "Uncanny", Handle: "@uncanny",
		Description: "Field docs.", Subscribers: 7240000, Verified: true,
		ResolvedAt: "2026-07-21 06:00:00",
	}); err != nil {
		t.Fatalf("save: %v", err)
	}
	got, err := s.Get("UCa")
	if err != nil || got == nil {
		t.Fatalf("get: %v %v", got, err)
	}
	if got.Subscribers != 7240000 || !got.Verified || !got.ResolveOk || got.Handle != "@uncanny" {
		t.Fatalf("got %+v", got)
	}
}

// TestMarkResolveAttempted_clearsOkButKeepsMetadata asserts a failed refresh
// only downgrades the freshness claim. A channel that resolved last week and
// failed today keeps last week's name and artwork — losing them would make a
// transient network error look like a channel with no details.
func TestMarkResolveAttempted_clearsOkButKeepsMetadata(t *testing.T) {
	s := newTestStore(t)
	if err := s.SaveResolved(Channel{
		ID: "UCa", Name: "Uncanny", Description: "Field docs.",
		Subscribers: 412000, ResolvedAt: "2026-07-01 00:00:00",
	}); err != nil {
		t.Fatalf("save: %v", err)
	}
	if err := s.MarkResolveAttempted("UCa", "2026-07-21 00:00:00"); err != nil {
		t.Fatalf("mark: %v", err)
	}
	got, err := s.Get("UCa")
	if err != nil {
		t.Fatalf("get: %v", err)
	}
	if got.ResolveOk {
		t.Fatal("ResolveOk stayed true after a failed attempt")
	}
	if got.ResolvedAt != "2026-07-21 00:00:00" {
		t.Fatalf("ResolvedAt = %q, want the failed attempt's time", got.ResolvedAt)
	}
	if got.Name != "Uncanny" || got.Description != "Field docs." || got.Subscribers != 412000 {
		t.Fatalf("a failed refresh erased stored metadata: %+v", got)
	}
}

// TestUpsert_leavesResolveStateAlone is the regression guard for the
// TubeArchivist import and the add path: an identity-only Upsert must not
// flip resolve_ok, wipe the subscriber count, or blank cached metadata and
// artwork.
func TestUpsert_leavesResolveStateAlone(t *testing.T) {
	s := newTestStore(t)
	if err := s.SaveResolved(Channel{
		ID: "UCa", Name: "Uncanny", Description: "a description", Subscribers: 412000, Verified: true,
		ResolvedAt: "2026-07-01 00:00:00",
	}); err != nil {
		t.Fatalf("save: %v", err)
	}
	if err := s.SetImage("UCa", ImageAvatar, "image/jpeg", []byte("a")); err != nil {
		t.Fatalf("seed avatar: %v", err)
	}
	if err := s.Upsert(Channel{ID: "UCa", Name: "Uncanny Expeditions"}); err != nil {
		t.Fatalf("upsert: %v", err)
	}
	got, err := s.Get("UCa")
	if err != nil {
		t.Fatalf("get: %v", err)
	}
	if !got.ResolveOk || !got.Verified || got.Subscribers != 412000 {
		t.Fatalf("an identity-only upsert clobbered resolve state: %+v", got)
	}
	if got.Description != "a description" || !got.HasAvatar || got.ResolvedAt != "2026-07-01 00:00:00" {
		t.Fatalf("an identity-only upsert blanked cached metadata: %+v", got)
	}
	if got.Name != "Uncanny Expeditions" {
		t.Fatalf("Name = %q, want the upserted one", got.Name)
	}
}

// newSubTestStore returns a store with UC1 added and subscribed, the common
// starting point for the scan-scheduling tests below.
func newSubTestStore(t *testing.T) (*Store, string) {
	t.Helper()
	st := newTestStore(t)
	if err := st.Upsert(Channel{ID: "UC1", Name: "One"}); err != nil {
		t.Fatal(err)
	}
	if err := st.MarkAdded("UC1", "2000-01-01 00:00:00"); err != nil {
		t.Fatal(err)
	}
	if err := st.Subscribe("UC1", "2000-01-01 00:00:00"); err != nil {
		t.Fatal(err)
	}
	return st, "UC1"
}

func TestRequestScan_pullsScheduleForwardAndMarksTheWait(t *testing.T) {
	s, _ := newSubTestStore(t)
	if err := s.Backoff("UC1", "2099-01-01 00:00:00"); err != nil {
		t.Fatal(err)
	}
	if err := s.RequestScan("UC1", "2026-07-25 06:11:14"); err != nil {
		t.Fatal(err)
	}
	sub, err := s.GetSubscription("UC1")
	if err != nil {
		t.Fatal(err)
	}
	if sub.NextScanAt != "2026-07-25 06:11:14" {
		t.Fatalf("next_scan_at = %q, want pulled into the past", sub.NextScanAt)
	}
	if sub.ScanRequestedAt != "2026-07-25 06:11:14" {
		t.Fatalf("scan_requested_at = %q, want the request instant", sub.ScanRequestedAt)
	}

	// Pressing again before the loop arrives is ONE wait, not two: the earlier
	// instant is the one the user has actually been waiting since.
	if err := s.RequestScan("UC1", "2026-07-25 06:12:00"); err != nil {
		t.Fatal(err)
	}
	sub, _ = s.GetSubscription("UC1")
	if sub.ScanRequestedAt != "2026-07-25 06:11:14" {
		t.Fatalf("scan_requested_at = %q, want the FIRST request kept", sub.ScanRequestedAt)
	}
	if sub.NextScanAt != "2026-07-25 06:12:00" {
		t.Fatalf("next_scan_at = %q, want re-pulled forward", sub.NextScanAt)
	}
}

func TestMarkScanned_keepsARequestThatArrivedMidScan(t *testing.T) {
	// The race: a user presses "Scan now" while a scan of the same channel is
	// already running. That pass never saw the request, so consuming it would
	// swallow the click AND push next_scan_at a day out — the exact "the button
	// does nothing" bug the receipt mechanism exists to fix.
	s, _ := newSubTestStore(t)
	// The in-flight pass claimed the subscription with no request pending.
	observed := ""
	// Mid-scan, the user clicks.
	if err := s.RequestScan("UC1", "2026-07-25 06:11:14"); err != nil {
		t.Fatal(err)
	}
	// The pass finishes and stamps its result.
	if err := s.MarkScanned("UC1", false, "2026-07-25 06:11:20", "2026-07-26 06:11:20", observed); err != nil {
		t.Fatal(err)
	}

	sub, _ := s.GetSubscription("UC1")
	if sub.ScanRequestedAt != "2026-07-25 06:11:14" {
		t.Fatalf("scan_requested_at = %q, want the mid-scan request preserved", sub.ScanRequestedAt)
	}
	if sub.NextScanAt != "2026-07-25 06:11:14" {
		t.Fatalf("next_scan_at = %q, want left due so the loop re-claims it", sub.NextScanAt)
	}
	// last_scanned_at still advances: that pass really did happen.
	if sub.LastScannedAt != "2026-07-25 06:11:20" {
		t.Fatalf("last_scanned_at = %q, want stamped", sub.LastScannedAt)
	}

	// The next pass saw the request: it consumes it.
	if err := s.MarkScanned("UC1", false, "2026-07-25 06:12:00", "2026-07-26 06:12:00", "2026-07-25 06:11:14"); err != nil {
		t.Fatal(err)
	}
	sub, _ = s.GetSubscription("UC1")
	if sub.ScanRequestedAt != "" {
		t.Fatalf("scan_requested_at = %q, want cleared by a scan that saw it", sub.ScanRequestedAt)
	}
}
