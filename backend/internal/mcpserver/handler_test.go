package mcpserver

import (
	"net/http"
	"strings"
	"testing"
)

// The protocol itself (methods, versions, headers, caps) is kit's
// mcpserver and tested there; these cover what peeq configures.

func TestHandler_requiresTheBearerToken(t *testing.T) {
	h := newTestHandler(&fakeLibrary{})
	r := post(t, h, []byte(`{"jsonrpc":"2.0","id":1,"method":"ping"}`), map[string]string{"Authorization": "Bearer wrong"})
	if r.status != http.StatusUnauthorized {
		t.Fatalf("status = %d, want 401", r.status)
	}
	if r.header.Get("WWW-Authenticate") != "Bearer" {
		t.Errorf("WWW-Authenticate = %q, want Bearer", r.header.Get("WWW-Authenticate"))
	}
}

// The origin check runs before auth: a browser page on another origin learns
// nothing, not even whether its token was right.
func TestHandler_originMustMatchThePublicURL(t *testing.T) {
	h := newTestHandler(&fakeLibrary{})
	body := []byte(`{"jsonrpc":"2.0","id":1,"method":"ping"}`)
	if r := post(t, h, body, map[string]string{"Origin": "https://evil.example.com", "Authorization": "Bearer nope"}); r.status != http.StatusForbidden {
		t.Errorf("foreign origin: status = %d, want 403", r.status)
	}
	if r := post(t, h, body, map[string]string{"Origin": "https://peeq.example.com"}); r.status != http.StatusOK {
		t.Errorf("own origin: status = %d, want 200", r.status)
	}
	// Server-to-server callers send no Origin at all.
	if r := post(t, h, body, nil); r.status != http.StatusOK {
		t.Errorf("no origin: status = %d, want 200", r.status)
	}
}

func TestModern_discover(t *testing.T) {
	r := modernCall(t, newTestHandler(&fakeLibrary{}), "server/discover", nil)
	if s, _ := r.body.Result["instructions"].(string); !strings.Contains(s, "peeq") {
		t.Errorf("instructions = %q", s)
	}
	meta, _ := r.body.Result["_meta"].(map[string]any)
	info, _ := meta["io.modelcontextprotocol/serverInfo"].(map[string]any)
	if info["name"] != "peeq" || info["version"] != "1.2.3" {
		t.Errorf("_meta serverInfo = %v", r.body.Result["_meta"])
	}
}

// add_videos is the one tool that writes: not read-only. Every other tool
// reads peeq only.
func TestModern_toolsList(t *testing.T) {
	r := modernCall(t, newTestHandler(&fakeLibrary{}), "tools/list", nil)
	if r.body.Result["ttlMs"] != float64(900000) {
		t.Errorf("ttlMs = %v", r.body.Result["ttlMs"])
	}
	tools, _ := r.body.Result["tools"].([]any)
	var names []string
	for _, tl := range tools {
		m, _ := tl.(map[string]any)
		name, _ := m["name"].(string)
		names = append(names, name)
		ann, _ := m["annotations"].(map[string]any)
		if ann["readOnlyHint"] != (name != "add_videos") {
			t.Errorf("%s: annotations = %v", name, ann)
		}
	}
	if got := strings.Join(names, ","); got != "search,get_video,get_transcript,list_youtube_channels,list_videos,add_videos" {
		t.Errorf("tools = %v", got)
	}
}
