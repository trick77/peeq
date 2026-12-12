package mcpserver

import (
	"slices"
	"strings"
	"testing"
)

// channelLine returns the list's line for one channel.
func channelLine(t *testing.T, text, name string) string {
	t.Helper()
	i := slices.IndexFunc(strings.Split(text, "\n"), func(l string) bool { return strings.HasPrefix(l, "- "+name+" ") })
	if i < 0 {
		t.Fatalf("no line for %s:\n%s", name, text)
	}
	return strings.Split(text, "\n")[i]
}

// The searchable number shows only when it is smaller: a client that read
// "videos: 9" and found 5 by search kept looking for the other 4.
func TestListYouTubeChannels_searchableCount(t *testing.T) {
	lib := &fakeLibrary{
		channels: []Channel{
			{ID: "UCs", Name: "Some", Subscribed: true, Videos: 9},
			{ID: "UCa", Name: "All", Subscribed: true, Videos: 3},
			{ID: "UCn", Name: "None", Videos: 4},
		},
		searchable: map[string]int{"UCs": 5, "UCa": 3},
	}
	text := toolText(t, callTool(t, lib, "list_youtube_channels", map[string]any{}))
	for name, want := range map[string]string{
		"Some": "- Some · id UCs · videos: 9 (5 searchable)",
		"All":  "- All · id UCa · videos: 3",
		"None": "- None · id UCn · videos: 4 (0 searchable) · not subscribed",
	} {
		if got := channelLine(t, text, name); got != want {
			t.Errorf("%s: line = %q, want %q", name, got, want)
		}
	}
}

// The count scans the whole library: only list_youtube_channels pays for it,
// never the hint or a channel-scoped search or list_videos.
func TestSearchableCounts_readOnlyByTheChannelList(t *testing.T) {
	lib := &fakeLibrary{
		channels: []Channel{{ID: "UCV", Name: "Veritasium", Subscribed: true, Videos: 1}},
		scopes:   map[string]ChannelScope{"veritasium": {IDs: []string{"UCV"}, Matched: []string{"Veritasium"}}},
	}
	h := newTestHandler(lib)
	modernCall(t, h, "server/discover", nil)
	modernCall(t, h, "tools/list", nil)
	callTool(t, lib, "search", map[string]any{"query": "x", "channel": "Veritasium"})
	callTool(t, lib, "list_videos", map[string]any{"channel": "Veritasium"})
	if lib.searchableN != 0 {
		t.Fatalf("searchable counts read %d times outside list_youtube_channels", lib.searchableN)
	}
	callTool(t, lib, "list_youtube_channels", map[string]any{})
	if lib.searchableN != 1 {
		t.Errorf("list_youtube_channels read the counts %d times, want 1", lib.searchableN)
	}
}

// The first line sizes the library: every video peeq holds, the searchable
// ones with their runtime, and the release dates.
func TestListYouTubeChannels_totalsLine(t *testing.T) {
	for name, tc := range map[string]struct {
		totals LibraryTotals
		listed int
		want   string
	}{
		"full": {LibraryTotals{Videos: 412, Searchable: 380, SearchableSeconds: 212*3600 + 1000,
			Oldest: "2019-03-02", Newest: "2026-11-20"}, 9,
			"Library: 412 videos, 380 searchable (212 h), released 2019-03-02 to 2026-11-20."},
		"empty": {LibraryTotals{}, 0, "Library: no videos yet."},
	} {
		lib := &fakeLibrary{channels: []Channel{{ID: "UCs", Name: "Some", Subscribed: true, Videos: tc.listed}},
			totals: tc.totals, searchable: map[string]int{"UCs": tc.listed}}
		text := toolText(t, callTool(t, lib, "list_youtube_channels", map[string]any{}))
		first, rest, _ := strings.Cut(text, "\n")
		if first != tc.want {
			t.Errorf("%s: first line = %q, want %q", name, first, tc.want)
		}
		if !strings.HasPrefix(rest, "1 channels.") {
			t.Errorf("%s: the channel list does not follow:\n%s", name, text)
		}
	}
}
