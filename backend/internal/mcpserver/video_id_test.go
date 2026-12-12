package mcpserver

import (
	"strings"
	"testing"
)

func TestParseVideoArg(t *testing.T) {
	h := &handler{publicURL: "https://peeq.example.com"}
	const id = "dQw4w9WgXcQ"
	for _, tc := range []struct {
		name, in, id string
		start        int
	}{
		{"bare id with spaces", "  " + id + "\n", id, -1},
		{"watch url with params", "https://www.youtube.com/watch?v=" + id + "&list=PL1&t=12m34s", id, 754},
		{"youtu.be with seconds", "https://youtu.be/" + id + "?t=754", id, 754},
		{"no scheme youtu.be", "youtu.be/" + id, id, -1},
		{"shorts", "https://youtube.com/shorts/" + id, id, -1},
		{"embed", "https://www.youtube.com/embed/" + id + "?start=30", id, 30},
		{"angle brackets", "<https://youtu.be/" + id + ">", id, -1},
		{"peeq link", "https://peeq.example.com/video/bikeVideo01?t=754", "bikeVideo01", 754},
		// Not a video reference: no id, so no lookup.
		{"other host video path", "https://other.example.com/video/abc123", "", -1},
		{"handle url", "https://www.youtube.com/@veritasium", "", -1},
		{"playlist url", "https://www.youtube.com/playlist?list=PL123", "", -1},
		{"garbage", " not a video ", "", -1},
	} {
		got := h.parseVideoArg(tc.in)
		if got.id != tc.id || got.start != tc.start {
			t.Errorf("%s: parseVideoArg(%q) = id %q start %d, want %q %d", tc.name, tc.in, got.id, got.start, tc.id, tc.start)
		}
	}
}

// Only an id-shaped value reaches a log line: an argument can be a URL with a
// query.
func TestLogVideoID(t *testing.T) {
	for _, in := range []string{"dQw4w9WgXcQ", "abc123"} {
		if got := logVideoID(in); got != in {
			t.Errorf("logVideoID(%q) = %q, want it as is", in, got)
		}
	}
	for _, in := range []string{"https://www.youtube.com/@veritasium", "two words", "", strings.Repeat("a", 40)} {
		if got := logVideoID(in); got != "invalid" {
			t.Errorf("logVideoID(%q) = %q, want invalid", in, got)
		}
	}
}
