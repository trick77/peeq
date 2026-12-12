package mcpserver

import (
	"context"
	"fmt"
	"strings"
	"testing"

	"github.com/trick77/peeq/internal/videos"
)

func TestBuildTopicHint(t *testing.T) {
	labelled := func(keys ...string) Channel { return Channel{Videos: 1, Subcategories: keys} }
	unlabelled := func(cats ...string) Channel {
		c := Channel{Videos: 1}
		for i, id := range cats {
			c.TopCategories = append(c.TopCategories, CategoryCount{Category: id, Count: 90 - i})
		}
		return c
	}
	for name, tc := range map[string]struct {
		chans []Channel
		want  string
	}{
		// The keys search's filters take, not a form of their own.
		"keys in vocabulary order, each topic once": {
			[]Channel{labelled("sports/cycling"), labelled("science/uap"), labelled("ai/models"), labelled("science/physics"),
				labelled("ai/building"), labelled("sports/cycling")},
			"ai/building, ai/models, science/physics, science/uap, sports/cycling",
		},
		// A side label would make peeq search on every gaming question for
		// the sake of one space channel.
		"the primary label only": {
			[]Channel{labelled("space/spaceflight", "science/physics", "gaming/playthroughs")}, "space/spaceflight",
		},
		// A specific channel must not narrow a general one.
		"a general channel beside a specific one": {
			[]Channel{labelled("sports/cycling"), unlabelled("sports")}, "sports, sports/cycling",
		},
	} {
		t.Run(name, func(t *testing.T) {
			got := buildTopicHint(tc.chans)
			if !strings.Contains(got, "\n"+tc.want+"\n") {
				t.Errorf("want the topic line %q in:\n%s", tc.want, got)
			}
			if !strings.Contains(got, "Search peeq automatically (without being asked)") || !strings.Contains(got, "list_youtube_channels") {
				t.Errorf("no auto-search line, or no word where the channels are:\n%s", got)
			}
		})
	}
}

// The channel list once rode in every turn of every client. It belongs to
// list_youtube_channels.
func TestInstructions_nameNoChannel(t *testing.T) {
	lib := &fakeLibrary{channels: []Channel{{ID: "UC1", Name: "Veritasium", Handle: "@veri", Description: "lots of curiosity",
		Subscribed: true, KeepReads: true, Videos: 90, Subcategories: []string{"science/physics"},
		TopYouTubeCategories: []CategoryCount{{"Education", 80}}}}}
	got := (&handler{lib: lib}).instructions(context.Background())
	if !strings.Contains(got, "science/physics") {
		t.Errorf("instructions lack the topic:\n%s", got)
	}
	for _, leak := range []string{"Veritasium", "@veri", "curiosity", "Education"} {
		if strings.Contains(got, leak) {
			t.Errorf("instructions carry %q:\n%s", leak, got)
		}
	}
}

// Bounded by the vocabulary, never by the number of channels: even a library
// with a channel on every topic fits loom's 3072 bytes.
func TestInstructions_staySmallWithEveryTopic(t *testing.T) {
	var chans []Channel
	for i, k := range videos.SubcategoryKeys() {
		chans = append(chans, Channel{ID: fmt.Sprintf("UC%d", i), Name: "Channel", Videos: 1, Subscribed: true, Subcategories: []string{k}})
	}
	got := (&handler{lib: &fakeLibrary{channels: chans}}).instructions(context.Background())
	if len(got) > 2800 {
		t.Errorf("instructions are %d bytes, want at most 2800", len(got))
	}
}

// A burst of discovery reads the channel list once per TTL, and listing the
// tools or calling one does not read it at all.
func TestTopicHintIsCached(t *testing.T) {
	lib := &fakeLibrary{channels: []Channel{{ID: "UC2", Name: "Big", Subscribed: true, Videos: 9}}}
	h := newTestHandler(lib)
	modernCall(t, h, "tools/list", nil)
	callTool(t, lib, "search", map[string]any{"query": "x"})
	if lib.channelsN != 0 {
		t.Errorf("tools/list or a tool call read the channels %d times, want none", lib.channelsN)
	}
	modernCall(t, h, "server/discover", nil)
	legacyCall(t, h, "initialize", map[string]any{"protocolVersion": "2025-06-18"})
	if lib.channelsN != 1 {
		t.Errorf("Channels read %d times, want 1 within the TTL", lib.channelsN)
	}
}
