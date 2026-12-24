package mcpserver

import (
	"context"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"time"

	"github.com/trick77/ship/kit/logging"
	mcp "github.com/trick77/toolkit/mcpserver"
)

// resolveChannelArg resolves the channel argument search and list_videos
// share. A non-nil stop is the call's answer instead: the channel list failed
// (tool names the call in the error), no channel matched (without says what
// to try instead), or the channel holds no videos yet (not an error; the
// caller adds what its contract needs, such as search's empty sources).
func (h *handler) resolveChannelArg(ctx context.Context, name, tool, without string) (ChannelScope, *mcp.Result) {
	return h.resolveChannelArgs(ctx, []string{name}, tool, without)
}

// resolveChannelArgs is resolveChannelArg over several names, resolved in one
// directory read and unioned into one scope. Any name that matches nothing
// stops the call with its own miss: a search over fewer channels than asked
// would read as complete. A channel without videos among others narrows
// nothing away and lands in Empty, for the result to say; only when every
// one is empty is that the answer.
func (h *handler) resolveChannelArgs(ctx context.Context, names []string, tool, without string) (ChannelScope, *mcp.Result) {
	var unique []string
	seen := map[string]bool{}
	for _, name := range names {
		if key := strings.ToLower(name); !seen[key] {
			seen[key] = true
			unique = append(unique, name)
		}
	}
	scopes, err := h.lib.ResolveChannels(ctx, unique)
	if err == nil && len(scopes) != len(unique) {
		err = fmt.Errorf("%d scopes for %d names", len(scopes), len(unique))
	}
	if err != nil {
		slog.Warn("channel resolve failed", "area", "mcp", logging.Err(err))
		r := mcp.ErrorResult(tool + " failed: the channel list could not be read")
		return ChannelScope{}, &r
	}
	var union ChannelScope
	var empty []string
	anyVideos := false
	for i, scope := range scopes {
		name := unique[i]
		if !scope.Resolved() {
			msg := fmt.Sprintf("No channel in peeq matches %q.", name)
			if len(scope.Suggestions) > 0 {
				msg += " Closest: " + strings.Join(scope.Suggestions, ", ") + "."
			}
			r := mcp.ErrorResult(msg + " Call list_youtube_channels for every channel, or " + without + ".")
			return ChannelScope{}, &r
		}
		union.IDs = appendNew(union.IDs, scope.IDs)
		union.Names = appendNew(union.Names, scope.Names)
		union.Matched = appendNew(union.Matched, scope.Matched)
		if scope.NoVideos {
			empty = appendNew(empty, scope.Matched)
		} else {
			anyVideos = true
		}
	}
	if !anyVideos {
		follows := "the channel but holds none of its videos"
		if len(union.Matched) > 1 {
			follows = "these channels but holds none of their videos"
		}
		return ChannelScope{}, &mcp.Result{
			Text: fmt.Sprintf("No videos yet in %s: peeq follows %s so far.", strings.Join(union.Matched, ", "), follows),
		}
	}
	union.Empty = empty
	return union, nil
}

// appendNew appends the entries of add that dst does not hold yet.
func appendNew(dst, add []string) []string {
	for _, s := range add {
		if !slices.Contains(dst, s) {
			dst = append(dst, s)
		}
	}
	return dst
}

// checkDateArgs validates the after/before release-date bounds: "" when both
// are absent or YYYY-MM-DD, else the error text.
func checkDateArgs(after, before string) string {
	for _, d := range []struct{ name, val string }{{"after", after}, {"before", before}} {
		if d.val == "" {
			continue
		}
		if _, err := time.Parse("2006-01-02", d.val); err != nil {
			return fmt.Sprintf("%s must be a date as YYYY-MM-DD, got %q", d.name, d.val)
		}
	}
	return ""
}
