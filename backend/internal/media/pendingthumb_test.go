package media

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
)

// TestFetchPendingThumbnail_refusalAfterTimeoutStaysARefusal: a timeout on the
// large variant, then the fallback refused (YouTube calls paused meanwhile),
// is reported as the refusal — no failure of the poster, no back-off.
func TestFetchPendingThumbnail_refusalAfterTimeoutStaysARefusal(t *testing.T) {
	calls := 0
	fetch := func(context.Context, string) (string, []byte, error) {
		calls++
		if calls == 1 {
			return "", nil, errors.New("fetch image: context deadline exceeded")
		}
		return "", nil, refusal{}
	}
	_, _, err := FetchPendingThumbnail(context.Background(), fetch, "vid1", "https://cdn.test/a.jpg")
	if !errors.As(err, new(refusal)) {
		t.Fatalf("err = %v, want the refusal", err)
	}
}

// jpegHandler writes a minimal valid JPEG response.
func jpegHandler(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Content-Type", "image/jpeg")
	_, _ = w.Write([]byte("\xff\xd8\xff fake jpeg bytes"))
}

// withYTHost points the hqdefault fallback at a test server for the duration of
// a test, restoring the real CDN host afterward.
func withYTHost(t *testing.T, host string) {
	t.Helper()
	prev := ytThumbHost
	ytThumbHost = host
	t.Cleanup(func() { ytThumbHost = prev })
}

// TestFetchPendingThumbnail_usesTheGivenFetcher: every request goes through the
// fetcher the caller hands in, which in production is the YouTube queue.
func TestFetchPendingThumbnail_usesTheGivenFetcher(t *testing.T) {
	var urls []string
	fetch := func(_ context.Context, url string) (string, []byte, error) {
		urls = append(urls, url)
		return "", nil, &FetchStatusError{StatusCode: http.StatusNotFound}
	}
	withYTHost(t, "https://cdn.test")
	if _, _, err := FetchPendingThumbnail(context.Background(), fetch, "vid1", "https://cdn.test/vi/vid1/maxresdefault.jpg"); err == nil {
		t.Fatal("expected an error when the fetcher fails every candidate")
	}
	want := []string{"https://cdn.test/vi/vid1/maxresdefault.jpg", "https://cdn.test/vi/vid1/hqdefault.jpg"}
	if len(urls) != len(want) || urls[0] != want[0] || urls[1] != want[1] {
		t.Fatalf("fetched %v, want %v", urls, want)
	}
}

// TestFetchPendingThumbnail_fallsBackToHqdefault asserts that when the recorded
// (largest) variant 404s — the common missing-maxresdefault case — the
// guaranteed hqdefault fallback is fetched instead.
func TestFetchPendingThumbnail_fallsBackToHqdefault(t *testing.T) {
	recorded := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		http.Error(w, "no such variant", http.StatusNotFound)
	}))
	defer recorded.Close()

	var hqHit int32
	fallback := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt32(&hqHit, 1)
		jpegHandler(w, r)
	}))
	defer fallback.Close()
	withYTHost(t, fallback.URL)

	_, data, err := FetchPendingThumbnail(context.Background(), FetchImageBytes, "vid1", recorded.URL)
	if err != nil {
		t.Fatalf("ensure: %v", err)
	}
	if atomic.LoadInt32(&hqHit) == 0 {
		t.Fatal("hqdefault fallback was never fetched")
	}
	if len(data) == 0 {
		t.Fatal("no bytes returned")
	}
}

// refusal stands in for ytdlp.RefusedError, which media cannot import.
type refusal struct{}

func (refusal) Error() string { return "youtube paused" }
func (refusal) Refused() bool { return true }

// TestFetchPendingThumbnail_refusalStopsBeforeTheFallback: a refusal (YouTube
// calls paused, no valid cookie) was never sent and would meet the fallback
// the same way, so the fallback is not tried.
func TestFetchPendingThumbnail_refusalStopsBeforeTheFallback(t *testing.T) {
	calls := 0
	fetch := func(context.Context, string) (string, []byte, error) {
		calls++
		return "", nil, refusal{}
	}
	if _, _, err := FetchPendingThumbnail(context.Background(), fetch, "vid1", "https://cdn.test/a.jpg"); !errors.As(err, new(refusal)) {
		t.Fatalf("err = %v, want the refusal", err)
	}
	if calls != 1 {
		t.Fatalf("fetcher called %d times, want 1", calls)
	}
}
