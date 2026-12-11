// Copyright 2026 Tomosu AI Inc and the Tomosu contributors
// SPDX-License-Identifier: AGPL-3.0-only
// Additional terms under AGPL section 7 apply: see ADDITIONAL-TERMS.md.

package sqlitespace

import (
	"context"
	"database/sql"
	"os"
	"path/filepath"
	"strings"
	"testing"

	_ "github.com/mattn/go-sqlite3"
)

func open(t *testing.T, path string) *sql.DB {
	t.Helper()
	db, err := sql.Open("sqlite3", "file:"+path+"?_journal_mode=WAL&_synchronous=NORMAL&_busy_timeout=10000")
	if err != nil {
		t.Fatal(err)
	}
	db.SetMaxOpenConns(4)
	t.Cleanup(func() { db.Close() })
	return db
}

func size(t *testing.T, path string) int64 {
	t.Helper()
	fi, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	return fi.Size()
}

func fill(t *testing.T, db *sql.DB) {
	t.Helper()
	if _, err := db.Exec(`CREATE TABLE IF NOT EXISTS t (id INTEGER PRIMARY KEY, v TEXT)`); err != nil {
		t.Fatal(err)
	}
	tx, err := db.Begin()
	if err != nil {
		t.Fatal(err)
	}
	pad := strings.Repeat("x", 2000)
	for i := 0; i < 4000; i++ {
		if _, err := tx.Exec(`INSERT INTO t(v) VALUES(?)`, pad); err != nil {
			t.Fatal(err)
		}
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
}

// An existing database (made without auto-vacuum) is converted once, and
// after that deleting rows and reclaiming gives the space back.
func TestDeletedRowsGiveSpaceBack(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "x.db")
	db := open(t, path)
	fill(t, db)
	if err := Reclaim(ctx, db); err != nil { // not incremental yet: checkpoint only
		t.Fatal(err)
	}
	full := size(t, path)

	conv, err := Incremental(ctx, db)
	if err != nil || !conv {
		t.Fatalf("first switch: converted=%v err=%v", conv, err)
	}
	if conv, err := Incremental(ctx, db); err != nil || conv {
		t.Fatalf("second switch should be a no-op: converted=%v err=%v", conv, err)
	}
	var mode int
	if err := db.QueryRow(`PRAGMA auto_vacuum`).Scan(&mode); err != nil || mode != autoVacuumIncremental {
		t.Fatalf("auto_vacuum = %d, %v", mode, err)
	}

	if _, err := db.Exec(`DELETE FROM t WHERE id > 200`); err != nil {
		t.Fatal(err)
	}
	if err := Reclaim(ctx, db); err != nil {
		t.Fatal(err)
	}
	after := size(t, path)
	if after*4 > full {
		t.Fatalf("file did not shrink: %d bytes before, %d after deleting 95%% of rows", full, after)
	}
	if fi, err := os.Stat(path + "-wal"); err == nil && fi.Size() != 0 {
		t.Fatalf("write-ahead log not emptied: %d bytes", fi.Size())
	}
	var n int
	if err := db.QueryRow(`SELECT count(*) FROM t`).Scan(&n); err != nil || n != 200 {
		t.Fatalf("rows kept = %d, %v", n, err)
	}
}

// Without the switch, deleting rows leaves the file at its largest size:
// the behaviour this package exists to fix.
func TestWithoutIncrementalFileStaysLarge(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "x.db")
	db := open(t, path)
	fill(t, db)
	if err := Reclaim(ctx, db); err != nil {
		t.Fatal(err)
	}
	full := size(t, path)
	if _, err := db.Exec(`DELETE FROM t WHERE id > 200`); err != nil {
		t.Fatal(err)
	}
	if err := Reclaim(ctx, db); err != nil {
		t.Fatal(err)
	}
	if after := size(t, path); after < full {
		t.Fatalf("expected no shrink without incremental mode: %d -> %d", full, after)
	}
}
