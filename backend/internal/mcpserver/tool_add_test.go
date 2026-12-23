package mcpserver

import (
	"fmt"
	"reflect"
	"strings"
	"testing"
)

func videoArgsOf(urls ...string) map[string]any {
	vs := make([]any, len(urls))
	for i, u := range urls {
		vs[i] = map[string]any{"url": u}
	}
	return map[string]any{"videos": vs}
}

func structuredOf(t *testing.T, r rpcReply) map[string]any {
	t.Helper()
	sc, ok := r.body.Result["structuredContent"].(map[string]any)
	if !ok {
		t.Fatalf("no structuredContent: %v", r.body.Result)
	}
	return sc
}

// items[i] is the i-th video: loom's confirm card.
func TestAddVideos_reportsEachVideoInOrder(t *testing.T) {
	lib := &fakeLibrary{added: map[string]AddedVideo{
		"https://youtu.be/bbbbbbbbbbb": {VideoID: "bbbbbbbbbbb", Outcome: AddAlready},
		"https://www.youtube.com/playlist?list=PL1": {Outcome: AddRejected,
			Message: "Paste a single video link, not a playlist"},
	}}
	r := callTool(t, lib, "add_videos", map[string]any{"videos": []any{
		map[string]any{"url": "https://youtu.be/aaaaaaaaaaa", "title": "First"},
		map[string]any{"url": "https://youtu.be/bbbbbbbbbbb"},
		map[string]any{"url": "https://www.youtube.com/playlist?list=PL1", "title": "A playlist"},
	}})
	if isError(r) {
		t.Fatalf("isError: %s", toolText(t, r))
	}
	want := "queued: https://youtu.be/aaaaaaaaaaa\n" +
		"already queued or downloaded: https://youtu.be/bbbbbbbbbbb\n" +
		"rejected: https://www.youtube.com/playlist?list=PL1: Paste a single video link, not a playlist"
	if got := toolText(t, r); got != want {
		t.Errorf("text:\n%s\nwant:\n%s", got, want)
	}

	sc := structuredOf(t, r)
	wantItems := []any{
		map[string]any{"status": "done", "message": "queued"},
		map[string]any{"status": "skipped", "message": "already queued or downloaded"},
		map[string]any{"status": "failed", "message": "Paste a single video link, not a playlist"},
	}
	if !reflect.DeepEqual(sc["items"], wantItems) {
		t.Errorf("items = %v", sc["items"])
	}
	wantLink := map[string]any{"url": "https://peeq.example.com/activity", "label": "peeq"}
	if !reflect.DeepEqual(sc["link"], wantLink) {
		t.Errorf("link = %v", sc["link"])
	}
	if _, ok := sc["sources"]; ok {
		t.Errorf("add_videos cites nothing, sources = %v", sc["sources"])
	}
}

func TestAddVideos_refusesBadArguments(t *testing.T) {
	tooMany := make([]string, maxAddVideos+1)
	for i := range tooMany {
		tooMany[i] = fmt.Sprintf("https://youtu.be/vid%08d", i)
	}
	for name, tc := range map[string]struct {
		args map[string]any
		want string
	}{
		"no videos": {map[string]any{"videos": []any{}}, "at least one video"},
		"too many":  {videoArgsOf(tooMany...), "at most 10 videos"},
		"dup by link form": {videoArgsOf("https://youtu.be/aaaaaaaaaaa", "https://example.com/x",
			"https://www.youtube.com/watch?v=aaaaaaaaaaa&t=5"), "videos[2] repeats videos[0]"},
		"newline in url": {videoArgsOf("https://youtu.be/aaaaaaaaaaa\nqueued: x"), "videos[0].url contains control characters"},
	} {
		t.Run(name, func(t *testing.T) {
			lib := &fakeLibrary{}
			r := callTool(t, lib, "add_videos", tc.args)
			if !isError(r) || !strings.Contains(toolText(t, r), tc.want) {
				t.Errorf("isError %v, text %q, want %q", isError(r), toolText(t, r), tc.want)
			}
			if lib.addedN != 0 {
				t.Errorf("library called on a refused call")
			}
		})
	}
}

// items[i] is the i-th video: a library answering fewer outcomes than urls
// would shift every status onto the wrong card row.
func TestAddVideos_libraryOutcomeCountMismatchIsAnError(t *testing.T) {
	lib := &fakeLibrary{addShort: true}
	r := callTool(t, lib, "add_videos", videoArgsOf("https://youtu.be/aaaaaaaaaaa", "https://youtu.be/bbbbbbbbbbb"))
	if !isError(r) {
		t.Errorf("want isError, text %q", toolText(t, r))
	}
}
