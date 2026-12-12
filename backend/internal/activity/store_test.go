package activity

import (
	"database/sql"
	"path/filepath"
	"testing"

	"github.com/trick77/peeq/internal/store"
)

func openDB(t *testing.T) *sql.DB {
	t.Helper()
	db, err := store.Open(filepath.Join(t.TempDir(), "t.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	if err := store.Migrate(t.Context(), db); err != nil {
		t.Fatal(err)
	}
	return db
}

func TestRecordAndRecent(t *testing.T) {
	db := openDB(t)
	s := New(db)
	var fired Event
	var calls int
	s.OnRecord = func(e Event) { fired = e; calls++ }

	s.Record(Event{Kind: KindScan, Outcome: OutcomeOK, Subject: "Veritasium", Summary: "3 new"})
	s.Record(Event{Kind: KindDownload, Outcome: OutcomeOK, Subject: "A clip"})

	page, err := s.Recent(0, 40, "")
	if err != nil {
		t.Fatal(err)
	}
	if len(page.Events) != 2 || page.HasMore {
		t.Fatalf("got %d events hasMore=%v, want 2 and false", len(page.Events), page.HasMore)
	}
	// Newest first; at is stamped by the column default.
	if page.Events[0].Kind != KindDownload || page.Events[1].Kind != KindScan || page.Events[0].At == "" {
		t.Fatalf("wrong order or no timestamp: %+v", page.Events)
	}
	// OnRecord gets the populated row.
	if calls != 2 || fired.ID == 0 || fired.At == "" || fired.Subject != "A clip" {
		t.Fatalf("OnRecord calls=%d event=%+v", calls, fired)
	}
}

func TestRecentKeysetPagination(t *testing.T) {
	db := openDB(t)
	s := New(db)
	for i := 0; i < 5; i++ {
		s.Record(Event{Kind: KindScan, Outcome: OutcomeOK})
	}
	first, err := s.Recent(0, 2, "")
	if err != nil {
		t.Fatal(err)
	}
	if len(first.Events) != 2 || !first.HasMore {
		t.Fatalf("first page: %d events, hasMore=%v", len(first.Events), first.HasMore)
	}
	second, err := s.Recent(first.Events[1].ID, 2, "")
	if err != nil {
		t.Fatal(err)
	}
	if len(second.Events) != 2 || second.Events[0].ID >= first.Events[1].ID {
		t.Fatalf("second page = %+v, want 2 events older than %d", second.Events, first.Events[1].ID)
	}
}

func TestTrimKeepsExactlyMaxRows(t *testing.T) {
	db := openDB(t)
	s := New(db)
	// Insert directly (bypassing Record's per-insert trim), then one Record
	// to trigger the trim.
	for i := 0; i < maxRows+49; i++ {
		if _, err := db.Exec(`INSERT INTO activity_events (kind, outcome) VALUES ('scan','ok')`); err != nil {
			t.Fatal(err)
		}
	}
	s.Record(Event{Kind: KindScan, Outcome: OutcomeOK})

	var count int
	var min int64
	if err := db.QueryRow(`SELECT COUNT(*), MIN(id) FROM activity_events`).Scan(&count, &min); err != nil {
		t.Fatal(err)
	}
	if count != maxRows || min <= 1 {
		t.Fatalf("count = %d min id = %d, want %d with the oldest trimmed", count, min, maxRows)
	}
}

func TestRecentSearch(t *testing.T) {
	db := openDB(t)
	s := New(db)

	s.Record(Event{Kind: KindScan, Outcome: OutcomeOK, Subject: "Veritasium", Summary: "3 new"})
	s.Record(Event{Kind: KindDownload, Outcome: OutcomeOK, Subject: "A clip", Detail: "412 MiB"})
	s.Record(Event{Kind: KindSummary, Outcome: OutcomeFail, Subject: "Another clip", Summary: "summary failed"})

	for q, want := range map[string]int{"veritasium": 1, "failed": 1, "MiB": 1, "clip": 2} {
		page, err := s.Recent(0, 40, q)
		if err != nil {
			t.Fatal(err)
		}
		if len(page.Events) != want {
			t.Fatalf("search %q = %d events, want %d", q, len(page.Events), want)
		}
	}

	// A LIKE wildcard typed into the box is a literal character, or "%" would
	// match the whole log and read as a broken filter.
	if page, err := s.Recent(0, 40, "%"); err != nil || len(page.Events) != 0 {
		t.Fatalf("percent matched %d rows (err %v), want 0", len(page.Events), err)
	}

	// Search and keyset paging compose, or paging back through a filtered log
	// would drag the unfiltered rows in behind it.
	first, err := s.Recent(0, 1, "clip")
	if err != nil || len(first.Events) != 1 || !first.HasMore {
		t.Fatalf("got %+v (err %v), want one row and more to come", first, err)
	}
	second, err := s.Recent(first.Events[0].ID, 1, "clip")
	if err != nil || len(second.Events) != 1 || second.Events[0].Subject != "A clip" || second.HasMore {
		t.Fatalf("got %+v (err %v), want the older clip and no more", second, err)
	}
}
