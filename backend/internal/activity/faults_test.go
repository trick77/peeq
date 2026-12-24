package activity

import (
	"testing"

	"github.com/trick77/peeq/internal/faulttest"
)

// Record never fails its caller. An event that was not stored is not announced
// either; one that was stored is, even when the trim behind it fails.
func TestRecord_failedWrites(t *testing.T) {
	for msg, tc := range map[string]struct {
		block string
		fired int
	}{
		"activity record failed": {"INSERT ON activity_events", 0},
		"activity trim failed":   {"DELETE ON activity_events", 1},
	} {
		t.Run(msg, func(t *testing.T) {
			db := openDB(t)
			s := New(db)
			// Enough rows for the trim to have one to delete.
			if _, err := db.Exec(`WITH RECURSIVE n(i) AS (SELECT 1 UNION ALL SELECT i+1 FROM n WHERE i < ?)
				INSERT INTO activity_events (kind, outcome, subject_id, subject, summary, detail)
				SELECT 'scan', 'ok', '', '', '', '' FROM n`, maxRows); err != nil {
				t.Fatal(err)
			}
			fired := 0
			s.OnRecord = func(Event) { fired++ }
			logs := faulttest.CaptureDefault(t)
			faulttest.Block(t, db, tc.block)

			s.Record(Event{Kind: KindScan, Outcome: OutcomeOK, Subject: "Veritasium"})

			logs.Want(t, msg, "level", "ERROR", "err", "forced failure")
			if fired != tc.fired {
				t.Errorf("announced %d events, want %d", fired, tc.fired)
			}
		})
	}
}
