package mcpserver

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/trick77/peeq/internal/rag"
	"github.com/trick77/peeq/internal/videos"
	mcp "github.com/trick77/toolkit/mcpserver"
)

const (
	defaultSearchVideos = 6
	maxSearchVideos     = 10
	// summaryRunes trims each result's short summary: enough to judge
	// relevance, not so much that six results crowd out the matches.
	summaryRunes = 300
	// snippetRunes bounds a source's snippet in structuredContent.
	snippetRunes = 240
	// titleRunes trims a result title; omittedNoteRoom keeps space under the
	// size cap for the "N more results omitted" line.
	titleRunes      = 300
	omittedNoteRoom = 100
)

type searchArgs struct {
	Query           string `json:"query"`
	Channel         string `json:"channel"`
	Category        string `json:"category"`
	YouTubeCategory string `json:"youtube_category"`
	Subcategory     string `json:"subcategory"`
	ChannelSub      string `json:"channel_subcategory"`
	After           string `json:"after"`
	Before          string `json:"before"`
	Mode            string `json:"mode"`
	K               *int   `json:"k"`
	// channels is an addition beside channel, never a retyped channel: the
	// decoder is strict and clients cache tools/list.
	Channels []string `json:"channels"`
	VideoID  string   `json:"video_id"`
	Watched  *bool    `json:"watched"`
	Favorite *bool    `json:"favorite"`
}

func runSearch(ctx context.Context, h *handler, raw json.RawMessage) mcp.Result {
	var a searchArgs
	if err := mcp.DecodeArgs(raw, &a); err != nil {
		return mcp.ErrorResult("invalid arguments: " + err.Error())
	}
	q := SearchQuery{
		Text:               strings.TrimSpace(a.Query),
		Category:           strings.TrimSpace(a.Category),
		YouTubeCategory:    strings.TrimSpace(a.YouTubeCategory),
		Subcategory:        strings.ToLower(strings.TrimSpace(a.Subcategory)),
		ChannelSubcategory: strings.ToLower(strings.TrimSpace(a.ChannelSub)),
		Videos:             defaultSearchVideos,
	}
	if q.Text == "" {
		return mcp.ErrorResult("query is required")
	}
	if q.Category != "" && !videos.ValidCategory(q.Category) {
		return mcp.ErrorResult(fmt.Sprintf("unknown category %q; use one of: %s", q.Category, strings.Join(videos.CategoryIDs(), ", ")))
	}
	for _, s := range []struct{ name, val string }{{"subcategory", q.Subcategory}, {"channel_subcategory", q.ChannelSubcategory}} {
		if s.val != "" && !videos.ValidSubcategory(s.val) {
			return mcp.ErrorResult(fmt.Sprintf("unknown %s %q; use a category/subcategory key: %s", s.name, s.val,
				strings.Join(videos.SubcategoryKeys(), ", ")))

		}
	}
	if msg := checkDateArgs(a.After, a.Before); msg != "" {
		return mcp.ErrorResult(msg)
	}
	q.After, q.Before = a.After, a.Before
	switch a.Mode {
	case "", "hybrid":
	case "keyword":
		q.Keyword = true
	default:
		return mcp.ErrorResult(fmt.Sprintf("mode must be hybrid or keyword, got %q", a.Mode))
	}
	if a.K != nil {
		q.Videos = min(max(*a.K, 1), maxSearchVideos)
	}
	names, bad := h.checkScopeArgs(a, &q)
	if bad != nil {
		return *bad
	}
	if miss := h.checkVideo(ctx, q.VideoID); miss != nil {
		return *miss
	}
	if len(names) > 0 {
		scope, stop := h.resolveChannelArgs(ctx, names, "search", "search without a channel")
		if stop != nil {
			if !stop.IsError {
				// No videos yet: the contract's empty result carries "sources": [].
				stop.Sources = []mcp.Source{}
			}
			return *stop
		}
		q.Channel = scope
	}

	res, err := h.lib.Search(ctx, q)
	if err != nil {
		return searchFailed(err)
	}
	return h.renderSearch(q, res)
}

func (h *handler) renderSearch(q SearchQuery, res SearchResult) mcp.Result {
	sources := make([]mcp.Source, 0, len(res.Videos))
	var b strings.Builder
	if len(q.Channel.Empty) > 0 {
		// Searched past; without this the result reads as covering them.
		b.WriteString("No videos yet in " + strings.Join(q.Channel.Empty, ", ") + ".\n\n")
	}
	switch {
	case q.Keyword:
	case res.SemanticTimedOut:
		// The server keeps no state, so a second timeout gets this same text: it
		// has to say itself when to stop, or a slow disk makes a model loop.
		b.WriteString("Note: semantic search ran out of time, so these are keyword-only results. " +
			"If they do not answer the question and this is the first time you see this note for this query, " +
			"run the same search once more: it is usually fast the second time. Otherwise use these results.\n\n")
	case res.SemanticDegraded:
		b.WriteString("Note: semantic search was unavailable, so these are keyword-only results.\n\n")
	}
	switch {
	case res.KeywordFailed:
		b.WriteString("Note: keyword search was unavailable; these are semantic matches only.\n\n")
	case res.KeywordPartial:
		b.WriteString("Note: part of the keyword search failed; some matches may be missing.\n\n")
	}
	if len(res.Videos) == 0 {
		writeNoMatch(&b, q)
		return mcp.Result{Text: b.String(), Sources: sources}
	}
	// Items are added whole while they fit, so the size cap never cuts one in
	// half and sources[i] always belongs to the complete i-th item. Every field
	// of an item is trimmed, so the first one always fits.
	limit := maxToolTextBytes - omittedNoteRoom
	for i, vh := range res.Videos {
		v := vh.Video
		best := bestMoment(vh.Matches)
		var item strings.Builder
		fmt.Fprintf(&item, "- %s\n", resultHeader(v))
		// The bare id get_video and get_transcript take; inside item, so the
		// size cap counts it.
		item.WriteString("   id: " + v.ID + "\n")
		if s := mcp.OneLine(v.Summary, summaryRunes); s != "" {
			item.WriteString("   summary: " + s + "\n")
		}
		for _, m := range vh.Matches {
			snip := mcp.OneLine(boldHighlights(m.Snippet), snippetRunes)
			if m.Kind == rag.KindSummary {
				item.WriteString("   summary match: " + snip + "\n")
				continue
			}
			fmt.Fprintf(&item, "   [%s] %s: %s\n", clock(m.StartSeconds), kindLabel(m.Kind), snip)
		}
		fmt.Fprintf(&item, "   peeq: %s  youtube: %s\n", h.videoURL(v.ID, best), youtubeURL(v.ID, best))
		if i > 0 && b.Len()+item.Len() > limit {
			fmt.Fprintf(&b, "(%d more results omitted; narrow the query)", len(res.Videos)-i)
			break
		}
		b.WriteString(item.String())

		snippet := ""
		if len(vh.Matches) > 0 {
			snippet = mcp.OneLine(stripHighlights(vh.Matches[0].Snippet), snippetRunes)
		}
		sources = append(sources, mcp.Source{
			URL:     h.videoURL(v.ID, best),
			Title:   cmp.Or(mcp.OneLine(v.Title, titleRunes), v.ID),
			Label:   sourceLabel(v.Channel),
			Snippet: snippet,
			Image:   thumbnailURL(v.ID),
		})
	}
	return mcp.Result{Text: strings.TrimRight(b.String(), "\n"), Sources: sources}
}

// writeNoMatch is the empty result's sentence. Inside one video it is said of
// that video, and the hint never suggests dropping video_id: the video was
// checked searchable, the query found nothing in it.
func writeNoMatch(b *strings.Builder, q SearchQuery) {
	if q.VideoID == "" {
		b.WriteString("No videos in peeq match this search.")
		if q.filtered() {
			b.WriteString(" Try again without some of the filters.")
		}
		return
	}
	fmt.Fprintf(b, "Nothing in video %q matches this search. Call get_transcript to read it, or get_video for its summary.", q.VideoID)
	if q.filtered() {
		b.WriteString(" Or keep video_id and try again without the other filters.")
	}
}

// resultHeader is "<title> — <channel>, <date>, category <c> · youtube: <yt>,
// subcategories: <s> · watched · favorite", each part omitted when unknown or
// unset: a model reports the user's marks without another call. The marks
// stand apart from the comma lists, as in get_video.
func resultHeader(v Video) string {
	var meta []string
	if v.Channel != "" {
		meta = append(meta, v.Channel)
	}
	if v.PublishedAt != "" {
		meta = append(meta, v.PublishedAt)
	}
	if v.Category != "" {
		c := "category " + v.Category
		if len(v.YouTubeCategories) > 0 {
			c += " · youtube: " + strings.Join(v.YouTubeCategories, ", ")
		}
		meta = append(meta, c)
	} else if len(v.YouTubeCategories) > 0 {
		meta = append(meta, "youtube: "+strings.Join(v.YouTubeCategories, ", "))
	}
	if len(v.Subcategories) > 0 {
		meta = append(meta, "subcategories: "+strings.Join(v.Subcategories, ", "))
	}
	title := mcp.OneLine(v.Title, titleRunes)
	if title == "" {
		title = v.ID
	}
	if len(meta) > 0 {
		title += " — " + strings.Join(meta, ", ")
	}
	if v.Watched {
		title += " · watched"
	}
	if v.Favorite {
		title += " · favorite"
	}
	return title
}

// bestMoment is the timestamp a result links to: its best-ranked match that
// points at a moment. A summary describes the whole video and has none.
func bestMoment(ms []Match) int {
	for _, m := range ms {
		if m.Kind != rag.KindSummary {
			return m.StartSeconds
		}
	}
	return 0
}

func kindLabel(kind string) string {
	switch kind {
	case rag.KindInDepth:
		return "in-depth"
	case "":
		return rag.KindTranscript
	}
	return kind
}
