package faulttest

import (
	"log/slog"
	"path/filepath"
	"testing"

	"github.com/trick77/peeq/internal/store"
	"github.com/trick77/ship/kit/logging"
)

// A block hits its own statement and no other: a test that breaks more than it
// names would pass for the wrong reason.
func TestBlockAndHide_breakOnlyWhatTheyName(t *testing.T) {
	db, err := store.Open(filepath.Join(t.TempDir(), "t.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	run := func(q string) error { _, err := db.Exec(q); return err }
	if err := run(`CREATE TABLE things (id INTEGER, name TEXT, note TEXT)`); err != nil {
		t.Fatal(err)
	}
	if err := run(`INSERT INTO things VALUES (1, 'a', 'n')`); err != nil {
		t.Fatal(err)
	}

	Block(t, db, "UPDATE OF name ON things")
	if err := run(`UPDATE things SET name = 'b'`); err == nil {
		t.Error("the blocked update went through")
	}
	if err := run(`UPDATE things SET id = 2`); err != nil {
		t.Errorf("an update of another column failed too: %v", err)
	}

	Hide(t, db, "things", "note")
	if err := run(`UPDATE things SET note = 'x'`); err == nil {
		t.Error("the hidden column was still there")
	}
	if err := run(`DELETE FROM things`); err != nil {
		t.Errorf("a statement without the column failed too: %v", err)
	}
}

func TestLogs_hasMatchesMessageAndFields(t *testing.T) {
	logs := CaptureDefault(t)
	slog.Warn("probe failed", "video_id", "v1", "attempt", 2, logging.Err(Err))

	logs.Want(t, "probe failed", "video_id", "v1", "attempt", "2", "err", "forced")
	for _, kv := range [][]string{{"video_id", "v2"}, {"err", "other"}, {"missing", "x"}} {
		if logs.Has("probe failed", kv...) {
			t.Errorf("matched %q in %s", kv, logs)
		}
	}
	if logs.Has("probe") {
		t.Error("matched a part of the message")
	}
}
