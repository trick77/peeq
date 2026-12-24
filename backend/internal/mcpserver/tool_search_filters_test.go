package mcpserver

import (
	"errors"
	"slices"
	"strings"
	"testing"
)

func TestSearch_scopeArgumentErrorsAreToolErrors(t *testing.T) {
	cases := map[string]map[string]any{
		"playlist video_id":  {"query": "x", "video_id": "https://www.youtube.com/playlist?list=PL1"},
		"five channels":      {"query": "x", "channels": []string{"a", "b", "c", "d", "e"}},
		"channels as string": {"query": "x", "channels": "veritasium"},
		"watched as string":  {"query": "x", "watched": "yes"},
	}
	for name, args := range cases {
		lib := searchFixture()
		r := callTool(t, lib, "search", args)
		if r.body.Error != nil || !isError(r) {
			t.Errorf("%s: want a tool error result, got %s", name, r.raw)
		}
		if lib.lastQuery != nil || len(lib.readIDs) > 0 || len(lib.gateIDs) > 0 || lib.resolveN > 0 {
			t.Errorf("%s: the library was read despite invalid arguments", name)
		}
	}
}

// An empty list and blank entries are what clients send for an optional
// argument: absent, like a blank channel or video_id.
func TestSearch_emptyChannelsAreAbsent(t *testing.T) {
	for _, chans := range [][]string{{}, {" ", ""}} {
		lib := searchFixture()
		r := callTool(t, lib, "search", map[string]any{"query": "x", "channels": chans, "channel": " ", "video_id": ""})
		if isError(r) || lib.lastQuery == nil || lib.lastQuery.Channel.Resolved() || lib.resolveN != 0 || len(lib.gateIDs) != 0 {
			t.Errorf("%q: %v %q", chans, isError(r), toolText(t, r))
		}
	}
}

// A video_id that reduces to no id names the argument, and neither reaches the
// library nor a log: it may be a URL with a query.
func TestSearch_badVideoIDNamesTheArgument(t *testing.T) {
	logs := captureLog(t)
	r := callTool(t, searchFixture(), "search", map[string]any{"query": "x", "video_id": "https://www.youtube.com/playlist?list=PLsecret"})
	text := toolText(t, r)
	if !isError(r) || !strings.HasPrefix(text, `video_id "https://www.youtube.com/playlist?list=PLsecret" is not a video id or video link.`) {
		t.Errorf("text = %q", text)
	}
	if strings.Contains(logs.String(), "PLsecret") || !strings.Contains(logs.String(), "video_id=invalid") {
		t.Errorf("log:\n%s", logs.String())
	}
}

func TestSearch_videoIDTakesTheGetVideoForms(t *testing.T) {
	for _, arg := range []string{"dQw4w9WgXcQ", " https://youtu.be/dQw4w9WgXcQ?t=12 "} {
		lib := searchFixture()
		r := callTool(t, lib, "search", map[string]any{"query": "x", "video_id": arg})
		if isError(r) {
			t.Fatalf("%q: %s", arg, toolText(t, r))
		}
		if lib.lastQuery.VideoID != "dQw4w9WgXcQ" || !slices.Equal(lib.gateIDs, []string{"dQw4w9WgXcQ"}) {
			t.Errorf("%q: VideoID = %q, gate asked %q", arg, lib.lastQuery.VideoID, lib.gateIDs)
		}
	}
}

// Unknown and not searchable are two different answers, both naming the id,
// and neither runs a search.
func TestSearch_videoMissTexts(t *testing.T) {
	logs := captureLog(t)
	lib := searchFixture()
	lib.gateErr = ErrVideoNotFound
	r := callTool(t, lib, "search", map[string]any{"query": "x", "video_id": "nope123"})
	if want := `No video with id "nope123" in peeq. Use the id from a search result.`; !isError(r) || toolText(t, r) != want {
		t.Errorf("unknown = %v %q", isError(r), toolText(t, r))
	}
	lib.gateErr = ErrVideoNotSearchable
	r = callTool(t, lib, "search", map[string]any{"query": "x", "video_id": "inbox12"})
	if want := `Video "inbox12" is in peeq but not searchable: nothing of it is indexed yet. ` +
		`Call get_video for its details or get_transcript for its transcript.`; !isError(r) || toolText(t, r) != want {
		t.Errorf("not searchable = %v %q", isError(r), toolText(t, r))
	}
	if lib.lastQuery != nil {
		t.Error("searched a video the gate refused")
	}
	if !strings.Contains(logs.String(), `msg="search video miss" area=mcp video_id=inbox12 reason=not_indexed`) {
		t.Errorf("log:\n%s", logs.String())
	}
	lib.gateErr = errors.New("disk on fire")
	r = callTool(t, lib, "search", map[string]any{"query": "x", "video_id": "inbox12"})
	if text := toolText(t, r); !isError(r) || !strings.HasPrefix(text, "search failed (") || strings.Contains(text, "disk") {
		t.Errorf("gate failure = %v %q", isError(r), text)
	}
}

// watched and favorite are three-valued: absent is no constraint, not false.
func TestSearch_watchedAndFavoriteAreThreeValued(t *testing.T) {
	lib := searchFixture()
	callTool(t, lib, "search", map[string]any{"query": "x"})
	if q := lib.lastQuery; q.Watched != nil || q.Favorite != nil {
		t.Errorf("absent: %+v", q)
	}
	lib = searchFixture()
	callTool(t, lib, "search", map[string]any{"query": "x", "watched": false, "favorite": true})
	if q := lib.lastQuery; q.Watched == nil || *q.Watched || q.Favorite == nil || !*q.Favorite {
		t.Errorf("watched=false favorite=true: %+v", q)
	}
}

func multiChannelFixture() *fakeLibrary {
	lib := searchFixture()
	lib.scopes["vsauce"] = ChannelScope{IDs: []string{"UCS"}, Matched: []string{"Vsauce"}}
	lib.scopes["legacy"] = ChannelScope{Names: []string{"Old Name"}, Matched: []string{"Old Name"}}
	return lib
}

// Every name resolves against one directory read.
func TestSearch_channelsAndChannelAreUnioned(t *testing.T) {
	lib := multiChannelFixture()
	r := callTool(t, lib, "search", map[string]any{"query": "x", "channel": "Veritasium",
		"channels": []string{"vsauce", "legacy", "veritasium"}})
	if isError(r) {
		t.Fatal(toolText(t, r))
	}
	q := lib.lastQuery
	if !slices.Equal(q.Channel.IDs, []string{"UCV", "UCS"}) || !slices.Equal(q.Channel.Names, []string{"Old Name"}) ||
		!slices.Equal(q.Channel.Matched, []string{"Veritasium", "Vsauce", "Old Name"}) {
		t.Errorf("scope = %+v", q.Channel)
	}
	if lib.resolveN != 1 {
		t.Errorf("%d directory reads for one call", lib.resolveN)
	}
}

// One entry that resolves to nothing fails the call with that entry's miss:
// never a silent search over fewer channels.
func TestSearch_channelsEntryMissNamesIt(t *testing.T) {
	lib := multiChannelFixture()
	r := callTool(t, lib, "search", map[string]any{"query": "x", "channels": []string{"vsauce", "nobody", "veritasium"}})
	if !isError(r) || !strings.HasPrefix(toolText(t, r), `No channel in peeq matches "nobody".`) {
		t.Errorf("miss = %v %q", isError(r), toolText(t, r))
	}
	if lib.lastQuery != nil {
		t.Error("searched fewer channels than asked")
	}
}

// Only a vector search that was too slow is worth a second try; a broken one
// fails again, and a keyword search never had one.
func TestSearch_retryIsSuggestedOnlyAfterATimeout(t *testing.T) {
	const retry = "run the same search once more"
	for name, tc := range map[string]struct {
		mode               string
		degraded, timedOut bool
		note, retry        bool
	}{
		"timed out":         {mode: "hybrid", degraded: true, timedOut: true, note: true, retry: true},
		"broken":            {mode: "hybrid", degraded: true, note: true},
		"healthy":           {mode: "hybrid"},
		"keyword timed out": {mode: "keyword", degraded: true, timedOut: true},
	} {
		lib := searchFixture()
		lib.result.SemanticDegraded, lib.result.SemanticTimedOut = tc.degraded, tc.timedOut
		text := toolText(t, callTool(t, lib, "search", map[string]any{"query": "x", "mode": tc.mode}))
		if strings.Contains(text, "keyword-only results") != tc.note || strings.Contains(text, retry) != tc.retry {
			t.Errorf("%s: want note=%v retry=%v, got %q", name, tc.note, tc.retry, text)
		}
	}
}
