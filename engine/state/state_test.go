// Copyright 2026 Tomosu AI Inc and the Tomosu contributors
// SPDX-License-Identifier: AGPL-3.0-only
// Additional terms under AGPL section 7 apply: see ADDITIONAL-TERMS.md.

package state

import (
	"database/sql"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"testing"
)

func TestOpenIsPrivateAndShared(t *testing.T) {
	dir := t.TempDir()
	a, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	b, _ := Open(dir)
	if a != b {
		t.Fatal("the same folder must give the same handle")
	}
	st, _ := os.Stat(filepath.Join(dir, "state"))
	if st.Mode().Perm() != 0o700 {
		t.Fatalf("folder mode %v", st.Mode().Perm())
	}
	if _, err := a.Exec(`INSERT INTO docs(name,data) VALUES('x','{}')`); err != nil {
		t.Fatal(err)
	}
	for _, f := range []string{"state.db", "state.db-wal"} {
		fi, err := os.Stat(filepath.Join(dir, "state", f))
		if err == nil && fi.Mode().Perm()&0o077 != 0 {
			t.Fatalf("%s is readable by others: %v", f, fi.Mode().Perm())
		}
	}
}

func TestANewerSchemaIsRefused(t *testing.T) {
	dir := t.TempDir()
	d, _ := Open(dir)
	if _, err := d.Exec(`UPDATE meta SET value='99' WHERE key='schema_version'`); err != nil {
		t.Fatal(err)
	}
	Close()
	if _, err := Open(dir); err == nil {
		t.Fatal("a newer schema must be refused, not overwritten")
	}
}

func TestImportRunsOnceAndKeepsTheOldFile(t *testing.T) {
	dir := t.TempDir()
	d, _ := Open(dir)
	old := filepath.Join(dir, "old.json")
	os.WriteFile(old, []byte(`["a","b"]`), 0o600)
	load := func(tx *sql.Tx, b []byte) error {
		_, err := tx.Exec(`INSERT INTO contributions(data) VALUES(?)`, string(b))
		return err
	}
	if err := d.Import("contributions", old, load); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(old + ".migrated"); err != nil {
		t.Fatal("the old file must be kept as .migrated")
	}
	if _, err := os.Stat(old); err == nil {
		t.Fatal("the old file must be renamed")
	}
	os.WriteFile(old, []byte(`["c"]`), 0o600)
	if err := d.Import("contributions", old, load); err != nil {
		t.Fatal(err)
	}
	var n int
	d.QueryRow(`SELECT COUNT(*) FROM contributions`).Scan(&n)
	if n != 1 {
		t.Fatalf("imported again into a table that had rows: %d", n)
	}
}

func TestABrokenOldFileIsLeftAloneAndReported(t *testing.T) {
	dir := t.TempDir()
	d, _ := Open(dir)
	old := filepath.Join(dir, "old.json")
	os.WriteFile(old, []byte(`nope`), 0o600)
	err := d.Import("contributions", old, func(tx *sql.Tx, b []byte) error { return errors.New("bad") })
	if err == nil {
		t.Fatal("expected the error")
	}
	if _, err := os.Stat(old); err != nil {
		t.Fatal("a file that did not load must stay where it is")
	}
	if !d.Empty("contributions") {
		t.Fatal("nothing may be half imported")
	}
}

func TestTwoWritersDoNotLoseRows(t *testing.T) {
	dir := t.TempDir()
	d, _ := Open(dir)
	var wg sync.WaitGroup
	for w := 0; w < 4; w++ {
		wg.Add(1)
		go func(w int) {
			defer wg.Done()
			for i := 0; i < 50; i++ {
				if _, err := d.Exec(`INSERT INTO contributions(data) VALUES(?)`, fmt.Sprint(w, i)); err != nil {
					t.Error(err)
					return
				}
			}
		}(w)
	}
	wg.Wait()
	var n int
	d.QueryRow(`SELECT COUNT(*) FROM contributions`).Scan(&n)
	if n != 200 {
		t.Fatalf("%d rows", n)
	}
}

func TestDocs(t *testing.T) {
	d, _ := Open(t.TempDir())
	if _, ok, _ := d.GetDoc("a"); ok {
		t.Fatal("empty")
	}
	d.PutDoc("a", []byte(`1`))
	d.PutDoc("a", []byte(`2`))
	b, ok, _ := d.GetDoc("a")
	if !ok || string(b) != "2" {
		t.Fatalf("%s %v", b, ok)
	}
	d.DeleteDoc("a")
	if _, ok, _ := d.GetDoc("a"); ok {
		t.Fatal("deleted")
	}
}

// Review C9: the database and imported legacy files are private to the
// engine's user.
func TestFilesArePrivate(t *testing.T) {
	dir := t.TempDir()
	legacy := filepath.Join(dir, "sessions.json")
	os.WriteFile(legacy, []byte(`{"token":"secret"}`), 0o644)
	d, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer Close()
	if err := d.ImportDoc("sessions", legacy); err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{filepath.Join(dir, "state", "state.db"), legacy + ".migrated"} {
		st, err := os.Stat(p)
		if err != nil {
			t.Fatal(err)
		}
		if st.Mode().Perm()&0o077 != 0 {
			t.Errorf("%s is %v, want readable by its owner only", filepath.Base(p), st.Mode().Perm())
		}
	}
}
