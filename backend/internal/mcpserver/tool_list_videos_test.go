package mcpserver

import (
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/trick77/peeq/internal/videos"
)

func listFixture() *fakeLibrary {
	return &fakeLibrary{
		scopes: map[string]ChannelScope{
			"veritasium": {IDs: []string{"UCV"}, Names: []string{"Veritasium"}, Matched: []string{"Veritasium"}},
		},
		list: VideoList{Total: 3, Videos: []ListedVideo{
			{ID: "abc123", Title: "Why bikes stay upright", Channel: "Veritasium", PublishedAt: "2026-05-02",
				DurationSeconds: 754, Status: videos.StatusDownloaded, SummaryStatus: videos.SummaryDone,
				HasTranscript: true, Searchable: true},
			{ID: "inbox01", Title: "Inbox read", Channel: "Veritasium", PublishedAt: "2026-04-01",
				DurationSeconds: 3725, Status: videos.StatusNew, SummaryStatus: videos.SummaryPending},
			{ID: "nodate1", Title: "", Channel: "", Status: videos.StatusQueued, SummaryStatus: videos.SummaryPending,
				HasTranscript: true},
		}},
	}
}

func TestListVideos_rendersEveryVideoWithItsState(t *testing.T) {
	lib := listFixture()
	r := callTool(t, lib, "list_videos", map[string]any{})
	if isError(r) {
		t.Fatalf("error: %s", toolText(t, r))
	}
	text := toolText(t, r)
	for _, want := range []string{
		"Videos 1–3 of 3 · sorted by release date, newest first\n",
		"- Why bikes stay upright — Veritasium, 2026-05-02, 12:34\n   id: abc123\n   peeq: https://peeq.example.com/video/abc123\n   searchable\n",
		"- Inbox read — Veritasium, 2026-04-01, 1:02:05\n   id: inbox01\n   peeq: https://peeq.example.com/video/inbox01\n   not searchable: no transcript stored\n",
		"- nodate1\n   id: nodate1\n   peeq: https://peeq.example.com/video/nodate1\n   not searchable: not analysed yet",
	} {
		if !strings.Contains(text, want) {
			t.Errorf("text lacks %q\n---\n%s", want, text)
		}
	}
	if strings.Contains(text, "offset=") {
		t.Errorf("a final page offers a continuation:\n%s", text)
	}
	// Text only: the sources contract (sources[i] = i-th item) is search's.
	if sc := r.body.Result["structuredContent"]; sc != nil {
		t.Errorf("structuredContent = %v, want none", sc)
	}
	if q := lib.lastList; q == nil || q.Sort != "newest" || q.Limit != defaultListVideos || q.Offset != 0 || q.Channel.Resolved() {
		t.Errorf("query = %+v", lib.lastList)
	}
}

func TestListVideos_passesFiltersAndEchoesThem(t *testing.T) {
	lib := listFixture()
	r := callTool(t, lib, "list_videos", map[string]any{"channel": "Veritasium", "title": "  bikes ",
		"after": "2025-01-01", "before": "2026-12-31", "sort": "added_newest", "limit": 3, "offset": 0})
	text := toolText(t, r)
	if !strings.HasPrefix(text, `Videos 1–3 of 3 · channel: Veritasium · title contains "bikes" · released 2025-01-01 to 2026-12-31 · sorted by date added, newest first`+"\n") {
		t.Errorf("header:\n%s", text)
	}
	q := lib.lastList
	if q == nil || q.Title != "bikes" || q.After != "2025-01-01" || q.Before != "2026-12-31" || q.Sort != "added_newest" ||
		q.Limit != 3 || !slices.Equal(q.Channel.IDs, []string{"UCV"}) || !slices.Equal(q.Channel.Names, []string{"Veritasium"}) {
		t.Errorf("query = %+v", q)
	}
}

func TestListVideos_validatesArguments(t *testing.T) {
	for name, tc := range map[string]struct {
		args map[string]any
		want string
	}{
		"sort":         {map[string]any{"sort": "best"}, `sort must be one of newest, oldest, added_newest, title, got "best"`},
		"after":        {map[string]any{"after": "May 2026"}, `after must be a date as YYYY-MM-DD, got "May 2026"`},
		"unknown":      {map[string]any{"query": "x"}, "invalid arguments"},
		"channel miss": {map[string]any{"channel": "nobody"}, `No channel in peeq matches "nobody".`},
	} {
		lib := listFixture()
		r := callTool(t, lib, "list_videos", tc.args)
		if !isError(r) || !strings.HasPrefix(toolText(t, r), tc.want) {
			t.Errorf("%s: isError=%v %q, want %q", name, isError(r), toolText(t, r), tc.want)
		}
		if lib.lastList != nil {
			t.Errorf("%s: listed despite a refused argument", name)
		}
	}
}

func TestListVideos_failureIsGeneric(t *testing.T) {
	lib := listFixture()
	lib.listErr = errors.New("db down")
	r := callTool(t, lib, "list_videos", map[string]any{})
	if !isError(r) || toolText(t, r) != "listing videos failed; try again" {
		t.Errorf("list failure: %v %q", isError(r), toolText(t, r))
	}
}

// A page the limit cut ends with where to continue; the last page does not.
func TestListVideos_limitBoundPageContinues(t *testing.T) {
	lib := &fakeLibrary{list: VideoList{Total: 30}}
	for i := range 25 {
		lib.list.Videos = append(lib.list.Videos, ListedVideo{ID: fmt.Sprintf("vid%02d", i), Title: "t", Searchable: true})
	}
	text := toolText(t, callTool(t, lib, "list_videos", map[string]any{}))
	if !strings.HasPrefix(text, "Videos 1–25 of 30 ") ||
		!strings.HasSuffix(text, "\n[5 more videos; keep the other arguments and call list_videos again with offset=25 to continue]") {
		t.Errorf("text:\n%s", text)
	}
	lib.list.Videos = lib.list.Videos[:5]
	text = toolText(t, callTool(t, lib, "list_videos", map[string]any{"offset": 25}))
	if !strings.HasPrefix(text, "Videos 26–30 of 30 ") || strings.Contains(text, "offset=") {
		t.Errorf("last page:\n%s", text)
	}
}

// The reason a video is out of search's reach is said in plain words, never
// as a raw status: "queued", "new" or "tombstoned" mean nothing to a client.
func TestListVideos_notSearchableReasonsNeverCarryARawStatus(t *testing.T) {
	raw := append(slices.Clone(videos.Statuses), videos.SummaryStatuses...)
	for _, st := range videos.Statuses {
		for _, ss := range videos.SummaryStatuses {
			for _, tr := range []bool{false, true} {
				got := notSearchableReason(ListedVideo{Status: st, SummaryStatus: ss, HasTranscript: tr})
				for _, w := range strings.FieldsFunc(got, func(r rune) bool { return r == ' ' || r == ',' }) {
					if slices.Contains(raw, w) || strings.Contains(w, "_") {
						t.Errorf("%s/%s/%v: reason %q carries the raw value %q", st, ss, tr, got, w)
					}
				}
			}
		}
	}
}
