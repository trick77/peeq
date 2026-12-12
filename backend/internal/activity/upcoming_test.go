package activity

import "testing"

// Ordered (imminent) items come first in claim order (stable), then timed
// items by time.
func TestMergeOrdersOrderedBeforeTimedThenByTime(t *testing.T) {
	items := []UpcomingItem{
		{At: "2026-07-24 15:00:00", Kind: KindScan, Subject: "Later scan"},
		{At: "", Kind: KindDownload, Subject: "Queued A"},
		{At: "2026-07-24 09:00:00", Kind: KindChannelMeta, Subject: "Sooner meta"},
		{At: "", Kind: KindDownload, Subject: "Queued B"},
	}
	got, truncated := Merge(items, 20)
	if truncated != 0 {
		t.Fatalf("truncated = %d, want 0", truncated)
	}
	want := []string{"Queued A", "Queued B", "Sooner meta", "Later scan"}
	for i := range want {
		if got[i].Subject != want[i] {
			t.Fatalf("order = %+v, want %v", got, want)
		}
	}
}

func TestMergeCapsAndReportsTruncated(t *testing.T) {
	var items []UpcomingItem
	for i := 0; i < 25; i++ {
		items = append(items, UpcomingItem{At: "", Kind: KindDownload})
	}
	got, truncated := Merge(items, 20)
	if len(got) != 20 || truncated != 5 {
		t.Fatalf("len = %d truncated = %d, want 20 and 5", len(got), truncated)
	}
}
