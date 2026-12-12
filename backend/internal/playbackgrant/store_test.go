package playbackgrant

import (
	"context"
	"database/sql"
	"path/filepath"
	"testing"
	"time"

	"github.com/trick77/peeq/internal/store"
)

// openTestStore opens a migrated temp DB, seeds the video rows the
// playback_grants foreign key needs, and returns a Store over it.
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

func age(t *testing.T, db *sql.DB, token string) {
	t.Helper()
	past := time.Now().UTC().Add(-time.Hour).Format(store.TimeLayout)
	if _, err := db.Exec(`UPDATE playback_grants SET expires_at = ? WHERE token = ?`, past, token); err != nil {
		t.Fatalf("age the grant: %v", err)
	}
}

// Unlike sharelink.Upsert, a grant is never reused: two players opening the
// same video get independent URLs, and the second must not kill the first.
// The token is the whole defence, so its length (32 bytes base64url) is pinned.
func TestMintAndResolve(t *testing.T) {
	s, _ := openTestStore(t)
	ctx := context.Background()

	first, expiresAt, err := s.Mint(ctx, "vid1", DefaultTTL)
	if err != nil {
		t.Fatalf("Mint: %v", err)
	}
	if len(first) != 43 || expiresAt == "" {
		t.Fatalf("Mint = (%q, %q), want a 43-char token and an expiry", first, expiresAt)
	}
	second, _, err := s.Mint(ctx, "vid1", DefaultTTL)
	if err != nil {
		t.Fatalf("Mint second: %v", err)
	}
	if first == second {
		t.Fatal("minting twice for one video must produce two distinct tokens")
	}
	for _, tok := range []string{first, second} {
		if got, ok, err := s.Resolve(ctx, tok); err != nil || !ok || got != "vid1" {
			t.Fatalf("Resolve(%q) = (%q, %v, %v), want (vid1, true)", tok, got, ok, err)
		}
	}
}

// An expired grant is indistinguishable from one that never existed: ok=false,
// no error. The handler turns both into the same bare 404.
func TestResolve_deadTokens(t *testing.T) {
	s, db := openTestStore(t)
	ctx := context.Background()
	expired, _, err := s.Mint(ctx, "vid1", DefaultTTL)
	if err != nil {
		t.Fatalf("Mint: %v", err)
	}
	age(t, db, expired)
	for _, tok := range []string{"", "does-not-exist", expired} {
		if _, ok, err := s.Resolve(ctx, tok); err != nil || ok {
			t.Fatalf("Resolve(%q) = (_, %v, %v), want not found", tok, ok, err)
		}
	}
}

func TestPruneExpired_removesOnlyDeadGrants(t *testing.T) {
	s, db := openTestStore(t)
	ctx := context.Background()

	live, _, err := s.Mint(ctx, "vid1", DefaultTTL)
	if err != nil {
		t.Fatalf("Mint live: %v", err)
	}
	dead, _, err := s.Mint(ctx, "vid2", DefaultTTL)
	if err != nil {
		t.Fatalf("Mint dead: %v", err)
	}
	age(t, db, dead)
	if err := s.PruneExpired(ctx); err != nil {
		t.Fatalf("PruneExpired: %v", err)
	}
	var n int
	if err := db.QueryRow(`SELECT count(*) FROM playback_grants`).Scan(&n); err != nil {
		t.Fatalf("count grants: %v", err)
	}
	if n != 1 {
		t.Fatalf("grant rows after prune = %d, want 1", n)
	}
	if _, ok, err := s.Resolve(ctx, live); err != nil || !ok {
		t.Fatal("PruneExpired must not touch a live grant")
	}
}
