package ytdlp

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// captureArgs runs one Metadata call through a stub binary that writes its
// argv to a file, and returns that argv line.
func captureArgs(t *testing.T, cfg RunnerConfig) string {
	t.Helper()
	captureOut := filepath.Join(t.TempDir(), "capture.out")
	content := "#!/bin/sh\necho \"$@\" > '" + captureOut + "'\necho '{}'\nexit 0\n"
	script := filepath.Join(t.TempDir(), "capture.sh")
	if err := os.WriteFile(script, []byte(content), 0o755); err != nil {
		t.Fatal(err)
	}
	cfg.Bin = script
	cfg.Sleep = func(context.Context, time.Duration) error { return nil }
	if _, err := New(cfg).Metadata(context.Background(), "https://youtu.be/dQw4w9WgXcQ"); err != nil {
		t.Fatalf("Metadata: %v", err)
	}
	out, err := os.ReadFile(captureOut)
	if err != nil {
		t.Fatalf("read capture: %v", err)
	}
	return string(out)
}

// TestExec_ipFamily_pinsTheAddressFamily locks the setting to the ONE argv
// choke point, read per call: YouTube can block a server's IPv4 address while
// its IPv6 one still answers (and the reverse), and yt-dlp alone keeps trying
// the blocked one.
func TestExec_ipFamily_pinsTheAddressFamily(t *testing.T) {
	cases := []struct {
		family string
		want   string
		absent []string
	}{
		{"4", "--force-ipv4", []string{"--force-ipv6"}},
		{"6", "--force-ipv6", []string{"--force-ipv4"}},
		{"", "", []string{"--force-ipv4", "--force-ipv6"}},
	}
	for _, c := range cases {
		t.Run("family="+c.family, func(t *testing.T) {
			args := captureArgs(t, RunnerConfig{
				CookieProvider:   func() (string, string) { return "cookie-text", "valid" },
				IPFamilyProvider: func() string { return c.family },
			})
			if c.want != "" && !strings.Contains(args, c.want) {
				t.Fatalf("args %q must contain %q", args, c.want)
			}
			for _, a := range c.absent {
				if strings.Contains(args, a) {
					t.Fatalf("args %q must not contain %q", args, a)
				}
			}
		})
	}
}

// Posters and channel art come off YouTube's CDN through Go's own client, not
// yt-dlp, and a blocked address blocks them too: the pin dials only that
// family. The test server listens on 127.0.0.1, so "6" cannot reach it.
func TestFetchImage_ipFamily_pinsTheDial(t *testing.T) {
	var hits atomic.Int32
	url := imageServer(t, &hits)
	for _, c := range []struct {
		family string
		ok     bool
	}{{"4", true}, {"", true}, {"6", false}} {
		t.Run("family="+c.family, func(t *testing.T) {
			r := New(RunnerConfig{
				CookieProvider:   func() (string, string) { return "cookie-text", "valid" },
				Sleep:            func(context.Context, time.Duration) error { return nil },
				IPFamilyProvider: func() string { return c.family },
			})
			_, _, err := r.FetchImage(context.Background(), url)
			if c.ok && err != nil {
				t.Fatalf("FetchImage over family %q: %v", c.family, err)
			}
			if !c.ok && err == nil {
				t.Fatalf("FetchImage over family %q reached an IPv4-only server", c.family)
			}
		})
	}
}
