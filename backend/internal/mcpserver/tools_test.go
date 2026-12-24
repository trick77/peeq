package mcpserver

import (
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"testing"

	"github.com/trick77/peeq/internal/rag"
	"github.com/trick77/peeq/internal/subtitles"
	mcp "github.com/trick77/toolkit/mcpserver"
)

func callTool(t *testing.T, lib Library, name string, args map[string]any) rpcReply {
	t.Helper()
	return modernCall(t, newTestHandler(lib), "tools/call", map[string]any{"name": name, "arguments": args})
}

type sourcesBody struct {
	Sources []mcp.Source `json:"sources"`
}

func sourcesOf(t *testing.T, r rpcReply) []mcp.Source {
	t.Helper()
	raw, err := json.Marshal(r.body.Result["structuredContent"])
	if err != nil {
		t.Fatal(err)
	}
	var sc sourcesBody
	if err := json.Unmarshal(raw, &sc); err != nil {
		t.Fatalf("structuredContent %s: %v", raw, err)
	}
	return sc.Sources
}

func isError(r rpcReply) bool { v, _ := r.body.Result["isError"].(bool); return v }

func searchFixture() *fakeLibrary {
	return &fakeLibrary{
		scopes: map[string]ChannelScope{"veritasium": {IDs: []string{"UCV"}, Matched: []string{"Veritasium"}}},
		result: SearchResult{Videos: []VideoHits{
			{
				Video: Video{ID: "abc123", Title: "Why bikes stay upright", Channel: "Veritasium",
					PublishedAt: "2026-05-02", Category: "science",
					YouTubeCategories: []string{"Science & Technology", "Education"},
					Summary:           strings.Repeat("Gyroscopes are not the reason. ", 20)},
				Matches: []Match{
					{StartSeconds: 754, Kind: rag.KindTranscript, Snippet: "the " + rag.HighlightStart + "trail" + rag.HighlightEnd + " steers it"},
					{StartSeconds: 190, Kind: rag.KindChapter, Snippet: "Self-stability"},
					{StartSeconds: 0, Kind: rag.KindSummary, Snippet: "A bike steers into its fall."},
				},
			},
			{
				Video:   Video{ID: "def456", Title: "Summary only", Channel: "Vsauce", Category: "education"},
				Matches: []Match{{Kind: rag.KindSummary, Snippet: "only the summary matched"}},
			},
		}},
	}
}

func TestSearch_textAndSourcesFollowTheContract(t *testing.T) {
	lib := searchFixture()
	r := callTool(t, lib, "search", map[string]any{"query": "bike trail"})
	text := toolText(t, r)

	for _, want := range []string{
		// The id line follows the header: the bare id get_video and
		// get_transcript take.
		"- Why bikes stay upright — Veritasium, 2026-05-02, category science · youtube: Science & Technology, Education\n   id: abc123\n",
		"   summary: Gyroscopes are not the reason.",
		"   [12:34] transcript: the **trail** steers it\n",
		"   [03:10] chapter: Self-stability\n",
		"   summary match: A bike steers into its fall.\n",
		"   peeq: https://peeq.example.com/video/abc123?t=754  youtube: https://youtu.be/abc123?t=754\n",
		"- Summary only — Vsauce, category education\n   id: def456\n",
		"   peeq: https://peeq.example.com/video/def456  youtube: https://youtu.be/def456",
	} {
		if !strings.Contains(text, want) {
			t.Errorf("text lacks %q\n---\n%s", want, text)
		}
	}
	if strings.ContainsAny(text, rag.HighlightStart+rag.HighlightEnd) {
		t.Error("highlight markers leaked into the text")
	}

	src := sourcesOf(t, r)
	if len(src) != 2 {
		t.Fatalf("sources = %+v, want one per video", src)
	}
	if src[0].URL != "https://peeq.example.com/video/abc123?t=754" || src[0].Title != "Why bikes stay upright" ||
		src[0].Label != "peeq · Veritasium" || src[0].Snippet != "the trail steers it" {
		t.Errorf("source[0] = %+v", src[0])
	}
	if src[1].URL != "https://peeq.example.com/video/def456" {
		t.Errorf("source[1].URL = %q", src[1].URL)
	}
	if lib.lastQuery.Videos != defaultSearchVideos || lib.lastQuery.Keyword {
		t.Errorf("query = %+v, want default k and hybrid", lib.lastQuery)
	}
}

func TestSearchSchemaListsEveryArgument(t *testing.T) {
	props, _ := searchSchema()["properties"].(map[string]any)
	for _, k := range []string{"query", "channel", "category", "youtube_category", "subcategory", "channel_subcategory", "after", "before", "mode", "k",
		"video_id", "watched", "favorite", "channels"} {
		if _, ok := props[k]; !ok {
			t.Errorf("schema lacks %s", k)
		}
	}
	// No enum: the vocabulary twice was 41 % of every tool listing. An unknown
	// key's error lists it instead.
	for _, k := range []string{"subcategory", "channel_subcategory"} {
		p, _ := props[k].(map[string]any)
		if d, _ := p["description"].(string); p["enum"] != nil || !strings.Contains(d, "sports/cycling") {
			t.Errorf("%s = %v, want no enum and an example key", k, p)
		}
		lib := searchFixture()
		r := callTool(t, lib, "search", map[string]any{"query": "x", k: "sports/nope"})
		if text := toolText(t, r); !isError(r) || lib.lastQuery != nil || !strings.Contains(text, "sports/cycling") || !strings.Contains(text, "ai/building") {
			t.Errorf("an unknown %s does not list the keys: %s", k, text)
		}
	}
}

func TestSearch_passesFiltersThrough(t *testing.T) {
	lib := searchFixture()
	r := callTool(t, lib, "search", map[string]any{
		"query": "bikes", "channel": "Veritasium", "category": "science", "youtube_category": "Education",
		"after": "2025-01-01", "before": "2026-12-31", "mode": "keyword", "k": 3,
		"subcategory": "AI/Building", "channel_subcategory": " sports/cycling",
	})
	if isError(r) {
		t.Fatalf("unexpected error: %s", toolText(t, r))
	}
	q := lib.lastQuery
	if q.Text != "bikes" || q.Channel.IDs[0] != "UCV" || q.Category != "science" || q.YouTubeCategory != "Education" ||
		q.After != "2025-01-01" || q.Before != "2026-12-31" || !q.Keyword || q.Videos != 3 ||
		q.Subcategory != "ai/building" || q.ChannelSubcategory != "sports/cycling" {
		t.Errorf("query = %+v", q)
	}
}

func TestSearch_argumentErrorsAreToolErrors(t *testing.T) {
	cases := map[string]map[string]any{
		"no query":       {},
		"blank query":    {"query": "  "},
		"bad category":   {"query": "x", "category": "cooking"},
		"bad date":       {"query": "x", "after": "May 2026"},
		"bad mode":       {"query": "x", "mode": "fuzzy"},
		"unknown field":  {"query": "x", "chanel": "Veritasium"},
		"unknown chanel": {"query": "x", "channel": "Verytasium"},
	}
	for name, args := range cases {
		lib := searchFixture()
		r := callTool(t, lib, "search", args)
		if r.body.Error != nil || !isError(r) {
			t.Errorf("%s: want a tool error result, got %s", name, r.raw)
		}
		if lib.lastQuery != nil {
			t.Errorf("%s: search ran despite invalid arguments", name)
		}
	}
}

func TestSearch_noResults(t *testing.T) {
	r := callTool(t, &fakeLibrary{}, "search", map[string]any{"query": "nothing here"})
	if isError(r) {
		t.Fatal("no results is not an error")
	}
	if text := toolText(t, r); !strings.Contains(text, "No videos") {
		t.Errorf("text = %q", text)
	}
	if src := sourcesOf(t, r); src == nil || len(src) != 0 {
		t.Errorf("sources = %v, want an empty list", src)
	}
}

func TestSearch_failureIsAToolError(t *testing.T) {
	lib := searchFixture()
	lib.searchErr = fmt.Errorf("disk on fire")
	r := callTool(t, lib, "search", map[string]any{"query": "x"})
	if !isError(r) || strings.Contains(toolText(t, r), "disk on fire") {
		t.Errorf("want a generic tool error, got %q", toolText(t, r))
	}
}

// When the results outgrow the cap, whole trailing items are dropped and
// their sources with them, so sources[i] still matches item i+1.
func TestSearch_overflowDropsWholeItemsAndTheirSources(t *testing.T) {
	lib := &fakeLibrary{}
	for i := 0; i < 10; i++ {
		var ms []Match
		for j := 0; j < 4; j++ {
			ms = append(ms, Match{StartSeconds: 100*j + 1, Kind: rag.KindTranscript, Snippet: strings.Repeat("ü", 400)})
		}
		lib.result.Videos = append(lib.result.Videos, VideoHits{
			Video:   Video{ID: fmt.Sprintf("vid%02d", i), Title: fmt.Sprintf("Video %d %s", i, strings.Repeat("é", 400)), Summary: strings.Repeat("ö", 400)},
			Matches: ms,
		})
	}
	r := callTool(t, lib, "search", map[string]any{"query": "x"})
	text := toolText(t, r)
	if len(text) > maxToolTextBytes {
		t.Fatalf("text is %d bytes", len(text))
	}
	if strings.Contains(text, "[output truncated]") {
		t.Error("the generic cap cut the text; items should have been dropped whole")
	}
	src := sourcesOf(t, r)
	if len(src) == 0 || len(src) == 10 {
		t.Fatalf("sources = %d, want some but not all", len(src))
	}
	if !strings.Contains(text, fmt.Sprintf("(%d more results omitted; narrow the query)", 10-len(src))) {
		t.Errorf("no omitted note for %d dropped results:\n%s", 10-len(src), text[len(text)-200:])
	}
	headers := itemHeaders(text)
	if len(headers) != len(src) {
		t.Fatalf("%d items in the text, %d sources", len(headers), len(src))
	}
	for i, s := range src {
		if !strings.HasPrefix(headers[i], "- "+s.Title) || !strings.Contains(text, "peeq: "+s.URL+" ") {
			t.Errorf("source %d does not match complete item %d", i, i)
		}
	}
}

// search's channel texts, word for word: list_videos shares the resolve.
func TestSearch_channelMissAndFailureTexts(t *testing.T) {
	lib := searchFixture()
	r := callTool(t, lib, "search", map[string]any{"query": "x", "channel": "nobody"})
	if want := `No channel in peeq matches "nobody". Closest: Veritasium, Vsauce. Call list_youtube_channels for every channel, or search without a channel.`; !isError(r) || toolText(t, r) != want {
		t.Errorf("miss = %v %q", isError(r), toolText(t, r))
	}
	lib.resolveErr = errors.New("db down")
	r = callTool(t, lib, "search", map[string]any{"query": "x", "channel": "nobody"})
	if want := "search failed: the channel list could not be read"; !isError(r) || toolText(t, r) != want {
		t.Errorf("resolve failure = %v %q", isError(r), toolText(t, r))
	}
}

func TestGetVideo(t *testing.T) {
	lib := &fakeLibrary{videos: map[string]*Video{"abc123": {
		ID: "abc123", Title: "Why bikes stay upright", Channel: "Veritasium", PublishedAt: "2026-05-02",
		DurationSeconds: 3725, Category: "science", YouTubeCategories: []string{"Education"},
		Subcategories: []string{"science/physics"},
		Tags:          []string{"bikes", "physics"},
		Summary:       "Bikes steer into their fall.",
		KeyPoints:     []Moment{{Seconds: 61, Text: "Trail matters"}},
		Chapters:      []Moment{{Seconds: 0, Text: "Intro"}, {Seconds: 3700, Text: "Outro"}},
		InDepth:       "## Trail\nThe contact patch sits behind the steering axis.",
	}}}
	r := callTool(t, lib, "get_video", map[string]any{"id": "abc123"})
	text := toolText(t, r)
	for _, want := range []string{
		"Why bikes stay upright", "channel: Veritasium", "published: 2026-05-02", "duration: 1:02:05",
		"category: science", "subcategories: science/physics", "youtube categories: Education", "tags: bikes, physics",
		"Bikes steer into their fall.", "[01:01] Trail matters", "[1:01:40] Outro",
		"The contact patch sits behind", "https://peeq.example.com/video/abc123", "https://youtu.be/abc123",
	} {
		if !strings.Contains(text, want) {
			t.Errorf("text lacks %q\n---\n%s", want, text)
		}
	}
	src := sourcesOf(t, r)
	if len(src) != 1 || src[0].URL != "https://peeq.example.com/video/abc123" || src[0].Label != "peeq · Veritasium" {
		t.Errorf("sources = %+v", src)
	}
}

func transcriptFixture(n int) *fakeLibrary {
	cues := make([]subtitles.Cue, n)
	for i := range cues {
		cues[i] = subtitles.Cue{StartSeconds: i * 3, Text: fmt.Sprintf("line %d of the talk", i)}
	}
	return &fakeLibrary{transcripts: map[string]*Transcript{"v": {VideoID: "v", Title: "Talk", Cues: cues}}}
}

func TestGetTranscript_window(t *testing.T) {
	r := callTool(t, transcriptFixture(100), "get_transcript", map[string]any{"id": "v", "start_seconds": 60, "end_seconds": 90})
	text := toolText(t, r)
	if !strings.Contains(text, "[01:00] line 20 of the talk") {
		t.Errorf("text lacks the window start\n%s", text)
	}
	if strings.Contains(text, "line 19 ") || strings.Contains(text, "line 30 ") {
		t.Errorf("text leaks outside the window\n%s", text)
	}
}

func TestGetTranscript_truncatesAndSaysWhereToContinue(t *testing.T) {
	r := callTool(t, transcriptFixture(5000), "get_transcript", map[string]any{"id": "v"})
	text := toolText(t, r)
	if len(text) > maxToolTextBytes {
		t.Fatalf("text is %d bytes", len(text))
	}
	idx := strings.Index(text, "start_seconds=")
	if idx < 0 {
		t.Fatalf("no continuation hint in\n%s", text[len(text)-300:])
	}
	var next int
	fmt.Sscanf(text[idx+len("start_seconds="):], "%d", &next)
	if next <= 0 {
		t.Fatalf("next start = %d", next)
	}
	// The continuation starts exactly after the last line shown.
	r2 := callTool(t, transcriptFixture(5000), "get_transcript", map[string]any{"id": "v", "start_seconds": next})
	first := strings.SplitN(toolText(t, r2), "\n", 3)[1]
	if !strings.Contains(first, fmt.Sprintf("[%s]", clock(next))) {
		t.Errorf("continuation starts with %q, want [%s]", first, clock(next))
	}
	if strings.Contains(text, fmt.Sprintf("[%s]", clock(next))) {
		t.Errorf("the continuation start was already shown")
	}
}

// An unknown video and a known one without a transcript answer differently:
// the first is a wrong id, the second a video to read with get_video.
func TestGetTranscript_unknownVideoIsNotAMissingTranscript(t *testing.T) {
	lib := &fakeLibrary{transcripts: map[string]*Transcript{
		"dQw4w9WgXcQ": {VideoID: "dQw4w9WgXcQ", Title: "Talk", Status: "downloaded", HasSummary: true},
	}}

	r := callTool(t, lib, "get_transcript", map[string]any{"id": "x"})
	unknown := toolText(t, r)
	if !isError(r) || unknown != `No video with id "x" in peeq. Use the id from a search result.` {
		t.Errorf("unknown video: isError=%v %q", isError(r), unknown)
	}
	if v := toolText(t, callTool(t, lib, "get_video", map[string]any{"id": "x"})); v != unknown {
		t.Errorf("get_video says %q, get_transcript %q: want the same", v, unknown)
	}

	r = callTool(t, lib, "get_transcript", map[string]any{"id": "dQw4w9WgXcQ"})
	missing := toolText(t, r)
	if !isError(r) || missing != `peeq has no transcript for "Talk" (video dQw4w9WgXcQ). Call get_video with this id for its summary and analysis.` {
		t.Errorf("no-transcript text = %q", missing)
	}
}

func TestGetVideoAndTranscript_acceptAYouTubeURL(t *testing.T) {
	cues := []subtitles.Cue{{StartSeconds: 5, Text: "hello riders"}}
	lib := &fakeLibrary{
		videos:      map[string]*Video{"dQw4w9WgXcQ": {ID: "dQw4w9WgXcQ", Title: "Why bikes stay upright"}},
		transcripts: map[string]*Transcript{"dQw4w9WgXcQ": {VideoID: "dQw4w9WgXcQ", Title: "Why bikes stay upright", Cues: cues}},
	}
	for _, u := range []string{"https://www.youtube.com/watch?v=dQw4w9WgXcQ", "youtu.be/dQw4w9WgXcQ",
		"https://peeq.example.com/video/dQw4w9WgXcQ"} {
		r := callTool(t, lib, "get_video", map[string]any{"id": u})
		if isError(r) || !strings.Contains(toolText(t, r), "Why bikes stay upright") {
			t.Errorf("get_video %s: %q", u, toolText(t, r))
		}
		r = callTool(t, lib, "get_transcript", map[string]any{"id": u})
		if isError(r) || !strings.Contains(toolText(t, r), "[00:05] hello riders") {
			t.Errorf("get_transcript %s: %q", u, toolText(t, r))
		}
	}
}

func captureLog(t *testing.T) *strings.Builder {
	t.Helper()
	var b strings.Builder
	restore := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&b, nil)))
	t.Cleanup(func() { slog.SetDefault(restore) })
	return &b
}

// A miss logs the video id and why, never the argument: it can be a URL.
func TestGetTranscript_missLogsOnlyAnID(t *testing.T) {
	lib := &fakeLibrary{transcripts: map[string]*Transcript{"dQw4w9WgXcQ": {VideoID: "dQw4w9WgXcQ", Title: "Talk", Status: "queued"}}}
	for _, tc := range []struct{ arg, want string }{
		{"https://www.youtube.com/watch?v=aaaaaaaaaaa&t=1", "video_id=aaaaaaaaaaa reason=unknown_video"},
		{"https://www.youtube.com/@veritasium?si=secret", "video_id=invalid reason=unknown_video"},
		{"https://youtu.be/dQw4w9WgXcQ?si=secret", "video_id=dQw4w9WgXcQ reason=no_transcript video_status=queued"},
	} {
		out := captureLog(t)
		callTool(t, lib, "get_transcript", map[string]any{"id": tc.arg})
		if !strings.Contains(out.String(), `msg="transcript miss" area=mcp `+tc.want) {
			t.Errorf("%s: log = %q, want %q", tc.arg, out.String(), tc.want)
		}
		if strings.Contains(out.String(), "secret") || strings.Contains(out.String(), "youtube.com") ||
			strings.Contains(out.String(), "youtu.be") {
			t.Errorf("%s: log carries the argument: %q", tc.arg, out.String())
		}
	}
}

// An argument that is no video reference never reaches the library: the
// store wraps the id it is asked into its errors, and that one can be a URL.
func TestGetVideoAndTranscript_neverReadANonID(t *testing.T) {
	for _, tool := range []string{"get_video", "get_transcript"} {
		lib := &fakeLibrary{readErr: errors.New("disk on fire")}
		out := captureLog(t)
		r := callTool(t, lib, tool, map[string]any{"id": "https://www.youtube.com/@veritasium?si=secret"})
		if !isError(r) || toolText(t, r) != `No video with id "https://www.youtube.com/@veritasium?si=secret" in peeq. Use the id from a search result.` {
			t.Errorf("%s: %q", tool, toolText(t, r))
		}
		if len(lib.readIDs) != 0 {
			t.Errorf("%s read %q", tool, lib.readIDs)
		}
		if !strings.Contains(out.String(), "video_id=invalid") || strings.Contains(out.String(), "secret") ||
			strings.Contains(out.String(), "veritasium") {
			t.Errorf("%s: log = %q", tool, out.String())
		}
	}
}

// A failed read logs the store's error, which names only the reduced id.
func TestGetVideoAndTranscript_failureLogsOnlyAnID(t *testing.T) {
	for _, tool := range []string{"get_video", "get_transcript"} {
		lib := &fakeLibrary{readErr: errors.New("disk on fire")}
		out := captureLog(t)
		r := callTool(t, lib, tool, map[string]any{"id": "https://youtu.be/dQw4w9WgXcQ?si=secret"})
		if !isError(r) || !strings.Contains(toolText(t, r), "failed; try again") {
			t.Errorf("%s: %q", tool, toolText(t, r))
		}
		if !strings.Contains(out.String(), "video_id=dQw4w9WgXcQ") || !strings.Contains(out.String(), "dQw4w9WgXcQ: disk on fire") ||
			strings.Contains(out.String(), "secret") || strings.Contains(out.String(), "youtu.be") {
			t.Errorf("%s: log = %q", tool, out.String())
		}
	}
}

func TestListYouTubeChannels(t *testing.T) {
	lib := &fakeLibrary{channels: []Channel{
		{ID: "UCV", Name: "Veritasium", Handle: "@veritasium", Description: "An element of truth.",
			Subscribed: true, KeepReads: true, Videos: 42,
			TopCategories:        []CategoryCount{{"science", 30}, {"engineering", 8}},
			TopYouTubeCategories: []CategoryCount{{"Education", 40}},
			Subcategories:        []string{"science/physics", "engineering/making"}},
		{ID: "UCX", Name: "Other", Subscribed: true, Videos: 3, Subcategories: []string{"sports/cycling"}},
	}}
	text := toolText(t, callTool(t, lib, "list_youtube_channels", map[string]any{}))
	for _, want := range []string{
		"Veritasium (@veritasium)", "id UCV", "videos: 42", "science (30), engineering (8)",
		"youtube: Education (40)", "An element of truth.", "Other", "caption-only reads kept",
		"subcategories: science/physics, engineering/making",
		// The availability line: what a channel_subcategory filter can hit today.
		"Channel subcategories in use", "engineering/making, science/physics, sports/cycling",
		"channel_subcategory",
	} {
		if !strings.Contains(text, want) {
			t.Errorf("text lacks %q\n---\n%s", want, text)
		}
	}
}

// The MCP client (loom) renders the source card image itself; peeq's own UI
// never sees this URL. Only a YouTube-shaped id gets one.
func TestSources_carryTheYouTubeThumbnail(t *testing.T) {
	lib := searchFixture()
	lib.result.Videos[0].Video.ID = "dQw4w9WgXcQ"
	src := sourcesOf(t, callTool(t, lib, "search", map[string]any{"query": "x"}))
	if src[0].Image != "https://i.ytimg.com/vi/dQw4w9WgXcQ/mqdefault.jpg" {
		t.Errorf("image = %q", src[0].Image)
	}
	if src[1].Image != "" {
		t.Errorf("image = %q, want none", src[1].Image)
	}
}

// itemHeaders returns the search text's result headers, in order. Items are
// not numbered: the citing client numbers them, by sources order.
func itemHeaders(text string) []string {
	var out []string
	for _, line := range strings.Split(text, "\n") {
		if strings.HasPrefix(line, "- ") {
			out = append(out, line)
		}
	}
	return out
}

func TestSearch_itemsAreUnnumberedAndInSourcesOrder(t *testing.T) {
	r := callTool(t, searchFixture(), "search", map[string]any{"query": "x"})
	text := toolText(t, r)
	headers := itemHeaders(text)
	src := sourcesOf(t, r)
	if len(headers) != 2 || len(src) != 2 {
		t.Fatalf("headers %v sources %d", headers, len(src))
	}
	for i := range src {
		if !strings.HasPrefix(headers[i], "- "+src[i].Title+" — ") {
			t.Errorf("item %d %q vs source %q", i, headers[i], src[i].Title)
		}
	}
	if strings.Contains(text, "1. ") || strings.Contains(text, "2. ") {
		t.Errorf("text still numbers items:\n%s", text)
	}
}
