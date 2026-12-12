package rag

import (
	"context"
	"database/sql"
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/trick77/peeq/internal/store"
)

// filterFixture builds the adversarial library these tests need: 100 "Alpha"
// videos clustered right at the query point, and one "Beta" video far away.
// The global top-40 is therefore entirely Alpha, so any test that finds Beta
// through a filter has proved the filter ran BEFORE the KNN picked its k.
func filterFixture(t *testing.T) (*sql.DB, *Store, []float32) {
	t.Helper()
	db, err := store.Open(filepath.Join(t.TempDir(), "t.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	if err := store.Migrate(t.Context(), db); err != nil {
		t.Fatal(err)
	}
	const dim = 1536
	mk := func(v float32) []float32 {
		out := make([]float32, dim)
		out[0] = v
		return out
	}
	s := NewStore(db)
	ctx := context.Background()
	meta := IndexMeta{Model: "e5", Dim: dim, Rev: ChunkRecipeRev}

	for i := 0; i < 100; i++ {
		id := fmt.Sprintf("a%d", i)
		if _, err := db.Exec(`INSERT INTO videos
			(id, url, channel_id, channel_name, watched, favorite, category, published_at)
			VALUES (?,?,?,?,1,0,'science','2020-01-01')`,
			id, "u", "UCA", "Alpha"); err != nil {
			t.Fatal(err)
		}
		if err := s.ReplaceVideoChunks(ctx, id, meta,
			[]ChunkRow{{Ordinal: 0, Text: "alpha ontology", StartSeconds: i}},
			[][]float32{mk(0.9 + float32(i)/10000)}); err != nil {
			t.Fatal(err)
		}
	}
	// The needle: far from the query point, a different channel, unwatched,
	// favorited, a different category and a later release date — so one fixture
	// exercises every predicate.
	if _, err := db.Exec(`INSERT INTO videos
		(id, url, channel_id, channel_name, watched, favorite, category, published_at)
		VALUES ('b1','u','UCB','Beta',0,1,'tech','2026-03-04')`); err != nil {
		t.Fatal(err)
	}
	if err := s.ReplaceVideoChunks(ctx, "b1", meta,
		[]ChunkRow{{Ordinal: 0, Text: "beta ontology", StartSeconds: 42}},
		[][]float32{mk(-0.9)}); err != nil {
		t.Fatal(err)
	}
	return db, s, mk(0.9)
}

func boolPtr(b bool) *bool { return &b }

// TestRetrieveWithinFilteredIsAPreFilter is the contract the whole feature rests
// on. If vec0 ever stops honouring `rowid IN (...)` as a KNN constraint — a
// version bump, a build without SQLITE_ENABLE_VTAB_IN — the filter silently
// degrades to a post-filter and every narrow-channel search starts returning
// nothing. This test fails loudly when that happens.
func TestRetrieveWithinFilteredIsAPreFilter(t *testing.T) {
	_, s, q := filterFixture(t)
	ctx := context.Background()

	// The fixture must actually be adversarial, or the rest proves nothing.
	unfiltered, err := s.RetrieveWithinFiltered(ctx, q, 40, 0, Filter{})
	if err != nil {
		t.Fatal(err)
	}
	for _, h := range unfiltered {
		if h.VideoID == "b1" {
			t.Fatal("fixture is not adversarial: b1 is inside the global top-40")
		}
	}

	cases := []struct {
		name   string
		filter Filter
	}{
		{"channel id", Filter{ChannelIDs: []string{"UCB"}}},
		{"unwatched", Filter{Watched: boolPtr(false)}},
		{"favorite", Filter{Favorite: boolPtr(true)}},
		{"category", Filter{Category: "tech"}},
		{"released after", Filter{After: "2026-01-01"}},
		{"video id", Filter{VideoIDs: []string{"b1"}}},
		{"channel and unwatched", Filter{ChannelIDs: []string{"UCB"}, Watched: boolPtr(false)}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			// maxDistance 0 disables the bound: b1 is deliberately far away.
			hits, err := s.RetrieveWithinFiltered(ctx, q, 40, 0, tc.filter)
			if err != nil {
				t.Fatal(err)
			}
			if len(hits) != 1 || hits[0].VideoID != "b1" {
				t.Fatalf("got %+v, want only b1 — the filter did not run before the KNN", hits)
			}
		})
	}
}

// FTS5 hands rows out ranked and LIMIT stops after n, so the filter must be
// probed per row before LIMIT counts it: 100 Alpha chunks outrank or tie the one
// Beta chunk, and a filter applied after the top 10 were picked would find no
// Beta at all.
func TestSearchFTSFilteredFiltersBeforeTheLimit(t *testing.T) {
	_, s, _ := filterFixture(t)
	beta, err := s.SearchFTSFiltered(context.Background(), "ontology", 10, Filter{ChannelIDs: []string{"UCB"}})
	if err != nil {
		t.Fatal(err)
	}
	if len(beta) != 1 || beta[0].VideoID != "b1" || beta[0].Snippet == "" {
		t.Fatalf("channel-filtered FTS under a small limit = %+v, want one b1 hit with a snippet", beta)
	}
}

// The OR floor matches most of a large library. With the sort left to SQLite
// (a temp b-tree), snippet() and the joins ran for every match before LIMIT cut
// them: 23 s on production. FTS5 consuming ORDER BY rank is what lets LIMIT stop
// after n rows, so the plan must carry no temp b-tree for the ORDER BY.
func TestSearchFTSPlanSortsInsideFTS5(t *testing.T) {
	db, _, _ := filterFixture(t)
	for name, f := range map[string]Filter{
		"unfiltered": {},
		"filtered":   {ChannelIDs: []string{"UCB"}, Watched: boolPtr(false)},
	} {
		q, args := ftsQuery(`"ontology"*`, 10, f)
		rows, err := db.Query("EXPLAIN QUERY PLAN "+q, args...)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		var plan []string
		for rows.Next() {
			var id, parent, notused int
			var detail string
			if err := rows.Scan(&id, &parent, &notused, &detail); err != nil {
				t.Fatal(err)
			}
			plan = append(plan, detail)
		}
		rows.Close()
		if joined := strings.Join(plan, "\n"); strings.Contains(joined, "TEMP B-TREE") {
			t.Errorf("%s: the keyword query sorts in a temp b-tree:\n%s", name, joined)
		}
	}
}

// Subcategory matches the video's own labels, ChannelSubcategory its
// channel's; a video with no labels of its own (an inbox read) is reached only
// through the second.
func TestFilterSubcategories(t *testing.T) {
	db, s, q := filterFixture(t)
	ctx := context.Background()
	for _, stmt := range []string{
		`INSERT INTO channels (id, name) VALUES ('UCA', 'Alpha'), ('UCB', 'Beta')`,
		`INSERT INTO video_subcategories (video_id, subcategory, rank) VALUES ('a1', 'ai/models', 0), ('b1', 'ai/infra', 0)`,
		`INSERT INTO channel_subcategories (channel_id, subcategory, rank) VALUES ('UCB', 'ai/building', 0)`,
	} {
		if _, err := db.Exec(stmt); err != nil {
			t.Fatal(err)
		}
	}
	ids := func(hs []Hit) []string {
		var out []string
		for _, h := range hs {
			if !slices.Contains(out, h.VideoID) {
				out = append(out, h.VideoID)
			}
		}
		slices.Sort(out)
		return out
	}
	for _, c := range []struct {
		f    Filter
		want []string
	}{
		{Filter{Subcategory: "ai/models"}, []string{"a1"}},
		{Filter{ChannelSubcategory: "ai/building"}, []string{"b1"}},
	} {
		fts, err := s.SearchFTSFiltered(ctx, "ontology", 200, c.f)
		if err != nil {
			t.Fatal(err)
		}
		vec, err := s.RetrieveWithinFiltered(ctx, q, 40, 0, c.f)
		if err != nil {
			t.Fatal(err)
		}
		if !slices.Equal(ids(fts), c.want) || !slices.Equal(ids(vec), c.want) {
			t.Errorf("%+v: fts=%v vec=%v, want %v", c.f, ids(fts), ids(vec), c.want)
		}
	}
}

// watched=false is a real constraint, not an absent one: the whole reason the
// field is a pointer.
func TestFilterEmpty(t *testing.T) {
	if !(Filter{}).Empty() {
		t.Fatal("zero Filter must be Empty")
	}
	if (Filter{Watched: boolPtr(false)}).Empty() {
		t.Fatal("watched=false must not read as an absent filter")
	}
}
