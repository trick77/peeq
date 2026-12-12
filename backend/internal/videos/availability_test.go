package videos

import (
	"strconv"
	"testing"
)

func TestNormalizeAvailability(t *testing.T) {
	cases := map[string]string{
		"public":          "available",
		"unlisted":        "available",
		"private":         "private",
		"premium_only":    "unknown",
		"subscriber_only": "unknown",
		"needs_auth":      "unknown",
		"":                "unknown",
		"deleted":         "unknown", // not reachable from yt-dlp metadata; falls back
		"nonsense":        "unknown",
		"  PUBLIC  ":      "available",
		"Private":         "private",
		"UNLISTED":        "available",
	}
	for in, want := range cases {
		if got := NormalizeAvailability(in); got != want {
			t.Fatalf("NormalizeAvailability(%q) = %q, want %q", in, got, want)
		}
	}
}

// TestNormalizeAvailability_everyResultIsDBValid locks the Go enum to the
// SQL CHECK constraint: every value NormalizeAvailability can return must be
// insertable into videos.availability, and every value it returns must also
// be a member of the exported Availabilities enum. This is exactly the
// coupling that broke in production (yt-dlp's "public" flowed straight into
// a column value the CHECK constraint rejected).
func TestNormalizeAvailability_everyResultIsDBValid(t *testing.T) {
	s := New(openTestDB(t))
	inputs := []string{"public", "unlisted", "private", "premium_only", "subscriber_only", "needs_auth", "", "garbage"}
	for i, in := range inputs {
		got := NormalizeAvailability(in)
		if !ValidAvailability(got) {
			t.Fatalf("NormalizeAvailability(%q) = %q, not a member of Availabilities", in, got)
		}
		v := Video{ID: "norm-check-" + strconv.Itoa(i), URL: "https://youtu.be/norm-check", Availability: got}
		if err := s.Upsert(v); err != nil {
			t.Fatalf("Upsert(NormalizeAvailability(%q)=%q) rejected by DB CHECK: %v", in, got, err)
		}
	}
}
