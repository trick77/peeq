package videos

import (
	"bytes"
	"testing"
)

// A poster round-trips through the row it belongs to, and storing again
// replaces rather than duplicates — a re-download must not leave two posters or
// fail on the primary key.
func TestSetThumbnail_roundTripsAndReplaces(t *testing.T) {
	s := newTestStore(t)
	seedThumbVideo(t, s, "v1")

	if err := s.SetThumbnail("v1", "image/jpeg", []byte("first")); err != nil {
		t.Fatalf("set thumbnail: %v", err)
	}
	got, err := s.GetThumbnail("v1")
	if err != nil || got == nil {
		t.Fatalf("get thumbnail = %v, %v", got, err)
	}
	if got.Mime != "image/jpeg" || !bytes.Equal(got.Bytes, []byte("first")) {
		t.Fatalf("stored %q/%q, want image/jpeg/first", got.Mime, got.Bytes)
	}
	if got.UpdatedAt == "" {
		t.Fatal("updated_at empty; conditional requests would lose Last-Modified")
	}

	if err := s.SetThumbnail("v1", "image/webp", []byte("second")); err != nil {
		t.Fatalf("replace thumbnail: %v", err)
	}
	got, err = s.GetThumbnail("v1")
	if err != nil || got == nil {
		t.Fatalf("get after replace = %v, %v", got, err)
	}
	if got.Mime != "image/webp" || !bytes.Equal(got.Bytes, []byte("second")) {
		t.Fatalf("after replace %q/%q, want image/webp/second", got.Mime, got.Bytes)
	}
}

// has_thumbnail rides on the row read, so every list, search and share DTO gets
// it without a second query — and it answers from the stored bytes, never from
// thumbnail_path.
func TestGet_hasThumbnailFollowsTheStoredBytes(t *testing.T) {
	s := newTestStore(t)
	seedThumbVideo(t, s, "v1")

	v, err := s.Get("v1")
	if err != nil || v == nil {
		t.Fatalf("get video = %v, %v", v, err)
	}
	if v.HasThumbnail {
		t.Fatal("has_thumbnail true with no poster stored")
	}

	if err := s.SetThumbnail("v1", "image/jpeg", []byte("bytes")); err != nil {
		t.Fatalf("set thumbnail: %v", err)
	}
	v, err = s.Get("v1")
	if err != nil || v == nil {
		t.Fatalf("get video = %v, %v", v, err)
	}
	if !v.HasThumbnail {
		t.Fatal("has_thumbnail false with a poster stored")
	}
}

func seedThumbVideo(t *testing.T, s *Store, id string) {
	t.Helper()
	seedVideo(t, s, Video{ID: id, URL: "https://example.test/" + id})
}
