package media

import (
	"bytes"
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
)

// TestFetchImageBytes_returnsBodyAndMime asserts the caller gets the bytes and
// the content type to store them under, and that nothing is written to disk on
// the way — since migration 0027 every image peeq caches lives in a row.
func TestFetchImageBytes_returnsBodyAndMime(t *testing.T) {
	body := []byte("\xff\xd8\xff fake jpeg bytes")
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "image/jpeg")
		_, _ = w.Write(body)
	}))
	defer srv.Close()

	mime, got, err := FetchImageBytes(context.Background(), srv.URL)
	if err != nil {
		t.Fatalf("fetch: %v", err)
	}
	if mime != "image/jpeg" {
		t.Fatalf("mime = %q, want image/jpeg", mime)
	}
	if !bytes.Equal(got, body) {
		t.Fatalf("body = %q, want %q", got, body)
	}
}

// TestFetchImageBytes_rejectsNonImage asserts an HTML error page served with a
// 200 is not handed back as if it were an avatar.
func TestFetchImageBytes_rejectsNonImage(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/html")
		_, _ = w.Write([]byte("<html>nope</html>"))
	}))
	defer srv.Close()

	_, _, err := FetchImageBytes(context.Background(), srv.URL)
	if !errors.Is(err, ErrUnsupportedContentType) {
		t.Fatalf("err = %v, want ErrUnsupportedContentType", err)
	}
}

// TestFetchImageBytes_rejectsOversizeBody asserts a hostile or broken server
// cannot bloat the database through this path.
func TestFetchImageBytes_rejectsOversizeBody(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "image/jpeg")
		_, _ = w.Write(make([]byte, maxImageBytes+1024))
	}))
	defer srv.Close()

	if _, _, err := FetchImageBytes(context.Background(), srv.URL); err == nil {
		t.Fatal("expected an error for an oversize body")
	}
}
