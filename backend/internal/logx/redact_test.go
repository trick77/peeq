package logx

import (
	"bytes"
	"errors"
	"fmt"
	"log/slog"
	"net/url"
	"strings"
	"testing"
)

// The OIDC callback carries a live auth code in its query, so no URL query or
// userinfo may survive redaction, also through fmt.Errorf wrapping (which
// freezes the inner message at wrap time). The chain survives, which is what
// lets RedactErr sit at a wrap site rather than only at a log site.
func TestRedactErr(t *testing.T) {
	sentinel := errors.New("connection refused")
	for _, given := range []error{
		&url.Error{Op: "Post", URL: "https://auth.example.com/token?code=SECRET&state=abc", Err: sentinel},
		&url.Error{Op: "Get", URL: "https://user:SECRET@auth.example.com/token", Err: sentinel},
		fmt.Errorf("exchange oidc code: %w", &url.Error{Op: "Post", URL: "https://auth.example.com/token?code=SECRET", Err: sentinel}),
	} {
		got := RedactErr(given)
		if msg := got.Error(); strings.Contains(msg, "SECRET") || !strings.Contains(msg, "auth.example.com/token") {
			t.Fatalf("RedactErr(%q) = %q, want the URL without query/userinfo", given, msg)
		}
		var ue *url.Error
		if !errors.Is(got, sentinel) || !errors.As(got, &ue) {
			t.Fatalf("RedactErr(%q) lost the error chain", given)
		}
	}
	if !strings.Contains(RedactErr(fmt.Errorf("exchange oidc code: %w", &url.Error{URL: "https://h/?a=b", Err: sentinel})).Error(), "exchange oidc code") {
		t.Fatal("RedactErr dropped the outer wrap context")
	}

	plain := errors.New("plain failure")
	if got := RedactErr(plain); !errors.Is(got, plain) || got.Error() != "plain failure" {
		t.Fatalf("RedactErr(plain) = %v, want it passed through", got)
	}
	if RedactErr(nil) != nil {
		t.Fatal("RedactErr(nil) should be nil")
	}
}

// yt-dlp's stderr is plain text, not an error, and can echo a signed
// googlevideo URL; RedactText is what a log site uses on it.
func TestRedactText(t *testing.T) {
	tests := []struct{ given, want string }{
		{"ERROR: HTTP Error 429: Too Many Requests", "ERROR: HTTP Error 429: Too Many Requests"},
		{"fetch https://rr1.googlevideo.com/videoplayback?sig=SECRET&ip=1.2.3.4 failed",
			"fetch https://rr1.googlevideo.com/videoplayback failed"},
		{"GET https://u:pw@example.com/x", "GET https://example.com/x"},
	}
	for _, tt := range tests {
		if got := RedactText(tt.given); got != tt.want {
			t.Fatalf("RedactText(%q) = %q, want %q", tt.given, got, tt.want)
		}
	}
}

// RedactAttr on the handler scrubs "err" whatever the call site did, as a
// *url.Error or as the string kit logs (logging.Err, httpx.ServerError);
// other keys stay untouched.
func TestRedactAttr(t *testing.T) {
	var buf bytes.Buffer
	logger := slog.New(slog.NewTextHandler(&buf, &slog.HandlerOptions{ReplaceAttr: RedactAttr}))
	urlErr := &url.Error{Op: "Get", URL: "https://i.ytimg.com/vi/x/hq.jpg?sqp=SECRET", Err: errors.New("dial tcp: refused")}
	logger.Warn("fetch failed", "video_id", "x", "err", urlErr)
	logger.Warn("string form", "err", `Get "https://h/cb?code=SECRET": refused`)
	logger.Warn("other key untouched", "cause", "plain text")
	out := buf.String()
	if strings.Contains(out, "SECRET") {
		t.Fatalf("query string reached the log: %s", out)
	}
	if !strings.Contains(out, "i.ytimg.com/vi/x/hq.jpg") || !strings.Contains(out, "https://h/cb") {
		t.Fatalf("path was lost: %s", out)
	}
	if !strings.Contains(out, "cause=\"plain text\"") {
		t.Fatalf("a non-err attr was altered: %s", out)
	}
}

// kit's logging.Setup takes no ReplaceAttr, so Handler wraps the handler it
// builds; record attrs, WithAttrs and groups all pass through RedactAttr.
func TestHandler_redactsEveryErrAttr(t *testing.T) {
	var buf bytes.Buffer
	logger := slog.New(Handler(slog.NewTextHandler(&buf, nil)))
	logger.With("err", errors.New("Get https://h/a?token=ONE")).Info("bound")
	logger.Info("record", "err", "Get https://h/b?token=TWO")
	logger.WithGroup("g").Info("grouped", "err", "Get https://h/c?token=THREE")
	logger.Info("nested", slog.Group("fetch", "err", errors.New("Get https://h/d?token=FOUR")))
	out := buf.String()
	for _, secret := range []string{"ONE", "TWO", "THREE", "FOUR"} {
		if strings.Contains(out, secret) {
			t.Errorf("%s reached the log: %s", secret, out)
		}
	}
	if !strings.Contains(out, "https://h/a") || !strings.Contains(out, "g.err=") {
		t.Errorf("path or group lost: %s", out)
	}
}
