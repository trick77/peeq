// Package faulttest makes a real dependency fail on purpose and reads back what
// was logged about it, for tests of the error branches of the workers and
// handlers.
package faulttest

import (
	"bytes"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"testing"
)

// Err is the failure a fake returns; Block's failures carry the same text.
var Err = errors.New("forced failure")

// Block makes one kind of write fail while reads and every other write keep
// working. event is a SQLite trigger event: "UPDATE OF status ON videos",
// "DELETE ON subscriptions".
func Block(t testing.TB, db *sql.DB, event string) {
	t.Helper()
	name := strings.NewReplacer(" ", "_", ",", "").Replace(event)
	exec(t, db, `CREATE TRIGGER "block_`+name+`" BEFORE `+event+
		` BEGIN SELECT RAISE(ABORT, 'forced failure'); END`)
}

// Hide renames a column away, so every statement that names it fails.
func Hide(t testing.TB, db *sql.DB, table, column string) {
	t.Helper()
	exec(t, db, `ALTER TABLE `+table+` RENAME COLUMN `+column+` TO `+column+`_hidden`)
}

func exec(t testing.TB, db *sql.DB, query string) {
	t.Helper()
	if _, err := db.ExecContext(t.Context(), query); err != nil {
		t.Fatalf("%s: %v", query, err)
	}
}

// Logs collects log lines, from any goroutine.
type Logs struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

// Write implements io.Writer.
func (l *Logs) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.buf.Write(p)
}

// Capture returns a logger at debug level and the lines it writes.
func Capture() (*slog.Logger, *Logs) {
	l := &Logs{}
	return slog.New(slog.NewJSONHandler(l, &slog.HandlerOptions{Level: slog.LevelDebug})), l
}

// CaptureDefault is Capture for code that logs through slog's default logger.
func CaptureDefault(t testing.TB) *Logs {
	t.Helper()
	log, l := Capture()
	previous := slog.Default()
	slog.SetDefault(log)
	t.Cleanup(func() { slog.SetDefault(previous) })
	return l
}

// Has reports whether a line with this message was written. kv narrows it to
// lines carrying those fields; "err" only has to contain its value.
func (l *Logs) Has(msg string, kv ...string) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	for line := range strings.Lines(l.buf.String()) {
		var rec map[string]any
		if json.Unmarshal([]byte(line), &rec) == nil && rec["msg"] == msg && matches(rec, kv) {
			return true
		}
	}
	return false
}

func matches(rec map[string]any, kv []string) bool {
	for i := 0; i+1 < len(kv); i += 2 {
		got := fmt.Sprint(rec[kv[i]])
		if got != kv[i+1] && (kv[i] != "err" || !strings.Contains(got, kv[i+1])) {
			return false
		}
	}
	return true
}

// Want fails the test unless Has finds the line.
func (l *Logs) Want(t testing.TB, msg string, kv ...string) {
	t.Helper()
	if !l.Has(msg, kv...) {
		t.Errorf("no log line %q with %q in:\n%s", msg, kv, l)
	}
}

// String is everything logged so far.
func (l *Logs) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.buf.String()
}
