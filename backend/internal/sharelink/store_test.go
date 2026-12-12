package sharelink

import (
	"context"
	"database/sql"
	"path/filepath"
	"testing"
	"time"

	"github.com/trick77/peeq/internal/store"
)

// openTestStore opens a migrated temp DB, seeds a couple of video rows the
// share_links foreign key needs, and returns a Store over it.
func openTestStore(t *testing.T) (*Store, *sql.DB) {
	t.Helper()
	db, err := store.Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatalf("open test db: %v", err)
	}
	if err := store.Migrate(t.Context(), db); err != nil {
		t.Fatalf("migrate test db: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })
	for _, id := range []string{"vid1", "vid2"} {
		if _, err := db.Exec(`INSERT INTO videos (id, url) VALUES (?, ?)`, id, "https://youtu.be/"+id); err != nil {
			t.Fatalf("seed video %s: %v", id, err)
		}
	}
	return New(db), db
}

func expire(t *testing.T, db *sql.DB, token string) {
	t.Helper()
	if _, err := db.Exec(`UPDATE share_links SET expires_at = ? WHERE token = ?`,
		time.Now().UTC().Add(-time.Minute).Format(store.TimeLayout), token); err != nil {
		t.Fatalf("expire link: %v", err)
	}
}

func resolves(t *testing.T, s *Store, token string) bool {
	t.Helper()
	_, ok, err := s.Resolve(context.Background(), token)
	if err != nil {
		t.Fatalf("Resolve(%q): %v", token, err)
	}
	return ok
}

func TestCreateAndResolve(t *testing.T) {
	s, db := openTestStore(t)
	ctx := context.Background()

	link, err := s.Upsert(ctx, "vid1", 7*24*time.Hour)
	if err != nil {
		t.Fatalf("Upsert: %v", err)
	}
	if link.Token == "" || link.ExpiresAt == "" {
		t.Fatalf("Upsert with a ttl = %+v, want a token and an expiry", link)
	}
	got, ok, err := s.Resolve(ctx, link.Token)
	if err != nil || !ok || got != "vid1" {
		t.Fatalf("Resolve = (%q, %v, %v), want (vid1, true)", got, ok, err)
	}

	forever, err := s.Upsert(ctx, "vid2", 0)
	if err != nil {
		t.Fatalf("Upsert: %v", err)
	}
	if forever.ExpiresAt != "" || !resolves(t, s, forever.Token) {
		t.Fatalf("ttl<=0 link = %+v, want a never-expiring live token", forever)
	}

	expire(t, db, link.Token)
	for _, tok := range []string{"", "does-not-exist", link.Token} {
		if resolves(t, s, tok) {
			t.Fatalf("token %q resolved, want dead", tok)
		}
	}
}

// Changing the expiry of a live link must NOT rotate the token: the owner may
// have already handed it out. After expiry, re-sharing mints a fresh one.
func TestUpsert_tokenRotation(t *testing.T) {
	s, db := openTestStore(t)
	ctx := context.Background()

	first, err := s.Upsert(ctx, "vid1", 24*time.Hour)
	if err != nil {
		t.Fatalf("Upsert first: %v", err)
	}
	second, err := s.Upsert(ctx, "vid1", 7*24*time.Hour)
	if err != nil {
		t.Fatalf("Upsert second: %v", err)
	}
	if first.Token != second.Token || second.ExpiresAt == first.ExpiresAt {
		t.Fatalf("re-stamp of a live link: %+v -> %+v, want same token, new expiry", first, second)
	}

	expire(t, db, first.Token)
	third, err := s.Upsert(ctx, "vid1", time.Hour)
	if err != nil {
		t.Fatalf("Upsert third: %v", err)
	}
	if third.Token == first.Token || resolves(t, s, first.Token) || !resolves(t, s, third.Token) {
		t.Fatal("re-sharing after expiry must mint a new live token and keep the old one dead")
	}
}

func TestGetAndDeleteByVideo(t *testing.T) {
	s, db := openTestStore(t)
	ctx := context.Background()

	if l, err := s.GetByVideo(ctx, "vid1"); err != nil || l != nil {
		t.Fatalf("GetByVideo on unshared video = (%v, %v), want (nil, nil)", l, err)
	}
	created, err := s.Upsert(ctx, "vid1", time.Hour)
	if err != nil {
		t.Fatalf("Upsert: %v", err)
	}
	if got, err := s.GetByVideo(ctx, "vid1"); err != nil || got == nil || got.Token != created.Token {
		t.Fatalf("GetByVideo = (%+v, %v), want token %q", got, err, created.Token)
	}
	if err := s.DeleteByVideo(ctx, "vid1"); err != nil {
		t.Fatalf("DeleteByVideo: %v", err)
	}
	if resolves(t, s, created.Token) {
		t.Fatal("token must not resolve after stop-sharing")
	}
	if err := s.DeleteByVideo(ctx, "vid1"); err != nil {
		t.Fatalf("DeleteByVideo must be idempotent: %v", err)
	}

	stale, err := s.Upsert(ctx, "vid2", time.Hour)
	if err != nil {
		t.Fatalf("Upsert: %v", err)
	}
	expire(t, db, stale.Token)
	if l, err := s.GetByVideo(ctx, "vid2"); err != nil || l != nil {
		t.Fatalf("GetByVideo on expired link = (%v, %v), want (nil, nil)", l, err)
	}
}
