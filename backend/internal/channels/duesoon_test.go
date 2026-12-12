package channels

import "testing"

func TestScanDueSoon_ordersSoonestFirstWithName(t *testing.T) {
	s := newTestStore(t)
	seedSubscribed(t, s, "UCa", "2026-07-29 12:00:00")
	seedSubscribed(t, s, "UCb", "2026-07-29 12:00:00")
	setScan(t, s, "UCa", "", "2026-07-24 09:00:00")
	setScan(t, s, "UCb", "", "2026-07-23 09:00:00") // sooner

	got, err := s.ScanDueSoon(10)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 {
		t.Fatalf("got %d, want 2", len(got))
	}
	if got[0].ChannelID != "UCb" || got[1].ChannelID != "UCa" {
		t.Fatalf("order = %v, want UCb then UCa", []string{got[0].ChannelID, got[1].ChannelID})
	}
	if got[0].Name != "UCb" || got[0].At != "2026-07-23 09:00:00" {
		t.Fatalf("first item = %+v", got[0])
	}
	if got, err := s.ScanDueSoon(1); err != nil || len(got) != 1 {
		t.Fatalf("limit not respected: got %d err=%v", len(got), err)
	}
}

func TestMetaDueSoon_excludesNullAndOrders(t *testing.T) {
	s := newTestStore(t)
	seedSubscribed(t, s, "UCsoon", "2026-07-23 12:00:00")
	seedSubscribed(t, s, "UClate", "2026-07-25 12:00:00")
	seedSubscribed(t, s, "UCnull", "2026-07-24 12:00:00")
	// A subscription with no scheduled meta refresh must be excluded entirely,
	// not sorted as the earliest.
	mustExec(t, s.DB(), `UPDATE subscriptions SET next_meta_refresh_at = NULL WHERE channel_id = 'UCnull'`)

	got, err := s.MetaDueSoon(10)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 || got[0].ChannelID != "UCsoon" || got[1].ChannelID != "UClate" {
		t.Fatalf("got %+v, want UCsoon then UClate (UCnull excluded)", got)
	}
}
