package mcpserver

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"strings"

	"github.com/trick77/ship/kit/logging"
	mcp "github.com/trick77/toolkit/mcpserver"
)

// maxVideoTags trims yt-dlp's tag list, which can run to dozens of SEO terms.
const maxVideoTags = 15

type videoArgs struct {
	ID string `json:"id"`
}

func runGetVideo(ctx context.Context, h *handler, raw json.RawMessage) mcp.Result {
	var a videoArgs
	if err := mcp.DecodeArgs(raw, &a); err != nil {
		return mcp.ErrorResult("invalid arguments: " + err.Error())
	}
	arg := h.parseVideoArg(a.ID)
	if arg.raw == "" {
		return mcp.ErrorResult("id is required")
	}
	// No id, no read: the store names the id it is asked in its errors, and
	// a non-id can be a URL that must not reach a log.
	if arg.id == "" {
		slog.Info("video miss", "area", "mcp", "video_id", logVideoID(arg.id))
		return mcp.ErrorResult(unknownVideoText(arg.raw))
	}
	v, err := h.lib.Video(ctx, arg.id)
	if err != nil {
		slog.Warn("get video failed", "area", "mcp", "video_id", arg.id, logging.Err(err))
		return mcp.ErrorResult("reading the video failed; try again")
	}
	if v == nil {
		slog.Info("video miss", "area", "mcp", "video_id", arg.id)
		return mcp.ErrorResult(unknownVideoText(arg.id))
	}

	var b strings.Builder
	title := v.Title
	if title == "" {
		title = v.ID
	}
	b.WriteString(title + "\n")
	var meta []string
	add := func(k, val string) {
		if val != "" {
			meta = append(meta, k+": "+val)
		}
	}
	add("channel", v.Channel)
	add("published", v.PublishedAt)
	if v.DurationSeconds > 0 {
		add("duration", clock(int(v.DurationSeconds)))
	}
	add("category", v.Category)
	add("subcategories", strings.Join(v.Subcategories, ", "))
	add("youtube categories", strings.Join(v.YouTubeCategories, ", "))
	if v.Watched {
		meta = append(meta, "watched")
	}
	if v.Favorite {
		meta = append(meta, "favorite")
	}
	if len(meta) > 0 {
		b.WriteString(strings.Join(meta, " · ") + "\n")
	}
	if len(v.Tags) > 0 {
		b.WriteString("tags: " + strings.Join(v.Tags[:min(len(v.Tags), maxVideoTags)], ", ") + "\n")
	}
	fmt.Fprintf(&b, "peeq: %s  youtube: %s\n", h.videoURL(v.ID, 0), youtubeURL(v.ID, 0))

	if v.Summary != "" {
		b.WriteString("\nSummary:\n" + strings.TrimSpace(v.Summary) + "\n")
	}
	writeMoments(&b, "Key points", v.KeyPoints)
	writeMoments(&b, "Chapters", v.Chapters)
	// Last, being the longest: if anything is cut by the size cap, it is this.
	if v.InDepth != "" {
		b.WriteString("\nIn-depth summary:\n" + strings.TrimSpace(v.InDepth) + "\n")
	}
	return mcp.Result{
		Text: strings.TrimRight(b.String(), "\n"),
		Sources: []mcp.Source{{
			URL:     h.videoURL(v.ID, 0),
			Title:   title,
			Label:   sourceLabel(v.Channel),
			Snippet: mcp.OneLine(v.Summary, snippetRunes),
			Image:   thumbnailURL(v.ID),
		}},
	}
}

func writeMoments(b *strings.Builder, heading string, ms []Moment) {
	if len(ms) == 0 {
		return
	}
	b.WriteString("\n" + heading + ":\n")
	for _, m := range ms {
		fmt.Fprintf(b, "- [%s] %s\n", clock(m.Seconds), strings.TrimSpace(m.Text))
	}
}
