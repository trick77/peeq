package rag

import (
	"bytes"
	"context"
	"database/sql"
	"log/slog"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/trick77/peeq/internal/store"
)

const compactDim = 4

// vecDB is a database holding only a narrow vec_chunks: the compaction reads
// nothing else, and 3000 1536-wide vectors would make every test slow.
func vecDB(t *testing.T) *sql.DB {
	t.Helper()
	db, err := store.Open(filepath.Join(t.TempDir(), "v.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	if _, err := db.Exec(`CREATE VIRTUAL TABLE vec_chunks USING vec0(embedding float[4])`); err != nil {
		t.Fatal(err)
	}
	return db
}

func unit(marker float32) []float32 {
	v := make([]float32, compactDim)
	for i := range v {
		v[i] = marker
	}
	return v
}

// churnVectors inserts n vectors and deletes all but the last keep, the way a
// re-embed does: vec0 clears a deleted row's validity bit and never frees its
// chunk, and inserts only append to the newest chunk.
func churnVectors(t *testing.T, db *sql.DB, n, keep int) {
	t.Helper()
	tx, err := db.Begin()
	if err != nil {
		t.Fatal(err)
	}
	for i := 1; i <= n; i++ {
		if _, err := tx.Exec(`INSERT INTO vec_chunks (rowid, embedding) VALUES (?, ?)`,
			i, store.VecLiteral(unit(float32(i)))); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := tx.Exec(`DELETE FROM vec_chunks WHERE rowid <= ?`, n-keep); err != nil {
		t.Fatal(err)
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
}

func countRows(t *testing.T, db *sql.DB, q string) int64 {
	t.Helper()
	var n int64
	if err := db.QueryRow(q).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

func nearestIDs(t *testing.T, db *sql.DB, marker float32, k int) []int64 {
	t.Helper()
	rows, err := db.Query(`SELECT rowid FROM vec_chunks WHERE embedding MATCH ? AND k = ? ORDER BY distance`,
		store.VecLiteral(unit(marker)), k)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = rows.Close() }()
	var ids []int64
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			t.Fatal(err)
		}
		ids = append(ids, id)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	return ids
}

func TestCompactVectors_dropsTheChunksDeletesLeftBehind(t *testing.T) {
	db := vecDB(t)
	churnVectors(t, db, 3000, 100)
	before := nearestIDs(t, db, 2950, 10)

	got, err := CompactVectors(context.Background(), db)
	if err != nil {
		t.Fatalf("CompactVectors() err = %v", err)
	}

	want := VecCompaction{Compacted: true, Rows: 100, ChunksBefore: 3, ChunksAfter: 1}
	if got != want {
		t.Errorf("CompactVectors() = %+v, want %+v", got, want)
	}
	// Same rowids, same vectors: search joins vec_chunks to transcript_chunks
	// on rowid.
	if after := nearestIDs(t, db, 2950, 10); !slices.Equal(after, before) {
		t.Errorf("nearest after compaction = %v, want %v", after, before)
	}
	var ddl string
	if err := db.QueryRow(`SELECT sql FROM sqlite_master WHERE name = 'vec_chunks'`).Scan(&ddl); err != nil ||
		!strings.Contains(ddl, "float[4]") {
		t.Errorf("ddl = %q, %v, want the table rebuilt as it was", ddl, err)
	}
}

func TestCompactVectors_leavesAHealthyTableAlone(t *testing.T) {
	db := vecDB(t)
	churnVectors(t, db, 1500, 1400)

	got, err := CompactVectors(context.Background(), db)
	if err != nil {
		t.Fatalf("CompactVectors() err = %v", err)
	}
	if got.Compacted || got.ChunksBefore != 2 || got.Rows != 1400 {
		t.Errorf("CompactVectors() = %+v, want untouched with 2 chunks and 1400 rows", got)
	}
}

// Request-path writes only warn; the compaction holds the write lock for
// minutes and runs at boot only (AGENTS.md).
func TestWarnVectorBloat_warnsWithoutTouchingTheTable(t *testing.T) {
	db := vecDB(t)
	churnVectors(t, db, 3000, 100)
	var out bytes.Buffer
	log := slog.New(slog.NewTextHandler(&out, nil))

	WarnVectorBloat(context.Background(), db, log, "video_id", "v1")

	if !strings.Contains(out.String(), `msg="vector index bloated, compacted at next boot"`) {
		t.Errorf("log = %q, want the bloat warning", out.String())
	}
	if n := countRows(t, db, `SELECT COUNT(*) FROM vec_chunks_chunks`); n != 3 {
		t.Errorf("vec_chunks_chunks = %d, want 3 untouched", n)
	}
}

// Outside a KNN query vec0 answers rowid IN (…) with a full scan, so a copy
// batch shaped that way walks the whole table per batch. The copy reads each
// vector by rowid = ?, a point lookup.
func TestCompactCopyOut_readsEachVectorByPointLookup(t *testing.T) {
	db := vecDB(t)
	churnVectors(t, db, 10, 10)
	rows, err := db.Query(`EXPLAIN QUERY PLAN `+copyOutSelect, 0, 10)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = rows.Close() }()
	var plan []string
	for rows.Next() {
		var id, parent, notused int
		var detail string
		if err := rows.Scan(&id, &parent, &notused, &detail); err != nil {
			t.Fatal(err)
		}
		plan = append(plan, detail)
	}
	joined := strings.Join(plan, " | ")
	// vec0's plan number is the index number: 3 is its rowid point lookup,
	// 0 the full scan the rowid IN (…) shape gets.
	if !strings.Contains(joined, "SCAN v VIRTUAL TABLE INDEX 3:") || strings.Contains(joined, "INDEX 0:") {
		t.Errorf("plan = %q, want vec_chunks read by a rowid point lookup", joined)
	}
}
