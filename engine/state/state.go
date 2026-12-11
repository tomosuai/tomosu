// Copyright 2026 Tomosu AI Inc and the Tomosu contributors
// SPDX-License-Identifier: AGPL-3.0-only
// Additional terms under AGPL section 7 apply: see ADDITIONAL-TERMS.md.

// Package state is the engine's own small database: everything it remembers
// that is not a signed artifact, a rule, a setting or the telemetry graph.
// It lives in <data-dir>/state/state.db (SQLite, WAL) and replaces the JSON
// and JSONL files earlier versions kept next to it (fix pull requests, branch
// scans, agent memory, sign-ins and so on).
//
// The folder is private to the owner (0700) and so are the database and its
// WAL files (0600): credentials the customer gave this engine are kept here,
// exactly as protected as the files they used to be in.
//
// Each older file is imported once, in one transaction, when its table is
// still empty, and is then renamed to <name>.migrated so nothing is lost and
// a rollback is a rename. A file that cannot be read is left where it is and
// does not stop the engine.
package state

import (
	"context"
	"database/sql"
	"fmt"
	"os"
	"path/filepath"
	"sync"

	_ "github.com/mattn/go-sqlite3"

	"github.com/tomosuai/tomosu/engine/internal/sqlitespace"
)

// migrations are run in order on open; the number done is kept in meta.
var migrations = []string{
	// 1: stores that were JSON arrays, maps or JSONL files
	`CREATE TABLE IF NOT EXISTS fix_prs (
		id INTEGER PRIMARY KEY AUTOINCREMENT, host TEXT NOT NULL DEFAULT '', repo TEXT NOT NULL, number INTEGER NOT NULL,
		finding_id TEXT NOT NULL DEFAULT '', opened_at INTEGER NOT NULL, state TEXT NOT NULL DEFAULT '', data TEXT NOT NULL);
	CREATE INDEX IF NOT EXISTS fix_prs_pr ON fix_prs(repo, number);
	CREATE INDEX IF NOT EXISTS fix_prs_finding ON fix_prs(finding_id);
	CREATE TABLE IF NOT EXISTS branch_scans (
		seq INTEGER PRIMARY KEY AUTOINCREMENT, id TEXT NOT NULL UNIQUE, repo TEXT NOT NULL, branch TEXT NOT NULL,
		at INTEGER NOT NULL, data TEXT NOT NULL);
	CREATE INDEX IF NOT EXISTS branch_scans_at ON branch_scans(at);
	CREATE TABLE IF NOT EXISTS agent_memory (
		id INTEGER PRIMARY KEY AUTOINCREMENT, at INTEGER NOT NULL, kind TEXT NOT NULL, finding_id TEXT NOT NULL DEFAULT '', data TEXT NOT NULL);
	CREATE INDEX IF NOT EXISTS agent_memory_at ON agent_memory(at);
	CREATE INDEX IF NOT EXISTS agent_memory_finding ON agent_memory(finding_id);
	CREATE TABLE IF NOT EXISTS fix_outcomes (fix_id TEXT PRIMARY KEY, data TEXT NOT NULL);
	CREATE TABLE IF NOT EXISTS contributions (id INTEGER PRIMARY KEY AUTOINCREMENT, data TEXT NOT NULL);
	CREATE TABLE IF NOT EXISTS cli_reactions (id INTEGER PRIMARY KEY AUTOINCREMENT, data TEXT NOT NULL);`,
	// 2: credentials, and small documents kept by name (the cloud link, the
	// GitHub app and sign-in, GitLab and Bitbucket applications, browser
	// sessions, the runtime-cause cache)
	`CREATE TABLE IF NOT EXISTS access_keys (id TEXT PRIMARY KEY, data TEXT NOT NULL);
	CREATE TABLE IF NOT EXISTS docs (name TEXT PRIMARY KEY, data TEXT NOT NULL);`,
}

// DB is the open database.
type DB struct {
	*sql.DB
	path string
}

var (
	mu    sync.Mutex
	opens = map[string]*DB{}
)

// Open returns the database under dataDir, creating it on first use. The same
// path always returns the same handle, so every store in a process shares one
// connection pool and one set of locks.
func Open(dataDir string) (*DB, error) {
	dir, err := filepath.Abs(filepath.Join(dataDir, "state"))
	if err != nil {
		return nil, err
	}
	mu.Lock()
	defer mu.Unlock()
	if d := opens[dir]; d != nil {
		return d, nil
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, err
	}
	_ = os.Chmod(dir, 0o700)
	path := filepath.Join(dir, "state.db")
	// Created private before SQLite opens it, so it is never briefly readable.
	if f, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0o600); err == nil {
		f.Close()
	}
	db, err := sql.Open("sqlite3", "file:"+path+"?_journal_mode=WAL&_synchronous=NORMAL&_busy_timeout=10000&_txlock=immediate")
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(4)
	d := &DB{DB: db, path: path}
	if err := d.migrate(); err != nil {
		db.Close()
		return nil, err
	}
	// Deleted rows give their space back (Reclaim); a database made by an
	// older engine is rewritten once (an error leaves it working as before).
	_, _ = sqlitespace.Incremental(context.Background(), db)
	for _, p := range []string{path, path + "-wal", path + "-shm"} {
		if _, err := os.Stat(p); err == nil {
			_ = os.Chmod(p, 0o600)
		}
	}
	opens[dir] = d
	return d, nil
}

// Close closes every open database (tests, and a clean exit).
func Close() {
	mu.Lock()
	defer mu.Unlock()
	for k, d := range opens {
		d.DB.Close()
		delete(opens, k)
	}
}

// Path is the database file.
func (d *DB) Path() string { return d.path }

func (d *DB) migrate() error {
	if _, err := d.Exec(`CREATE TABLE IF NOT EXISTS meta (key TEXT PRIMARY KEY, value TEXT NOT NULL)`); err != nil {
		return err
	}
	var v int
	err := d.QueryRow(`SELECT CAST(value AS INTEGER) FROM meta WHERE key='schema_version'`).Scan(&v)
	if err != nil && err != sql.ErrNoRows {
		return err
	}
	if v > len(migrations) {
		return fmt.Errorf("state %s has schema %d, newer than this engine (%d); upgrade the engine or move the data directory", d.path, v, len(migrations))
	}
	for i := v; i < len(migrations); i++ {
		tx, err := d.Begin()
		if err != nil {
			return err
		}
		if _, err := tx.Exec(migrations[i]); err != nil {
			tx.Rollback()
			return fmt.Errorf("state migration %d: %w", i+1, err)
		}
		if _, err := tx.Exec(`INSERT INTO meta(key,value) VALUES('schema_version',?) ON CONFLICT(key) DO UPDATE SET value=excluded.value`, fmt.Sprint(i+1)); err != nil {
			tx.Rollback()
			return err
		}
		if err := tx.Commit(); err != nil {
			return err
		}
	}
	return nil
}

// Empty reports whether table has no rows.
func (d *DB) Empty(table string) bool {
	var n int
	if d.QueryRow(`SELECT COUNT(*) FROM `+table).Scan(&n) != nil {
		return false
	}
	return n == 0
}

// Import loads an older file into the database once. When table is empty and
// path exists, load runs inside one transaction with the file's bytes; on
// success the file is renamed to path+".migrated". When load fails the file is
// left alone and the error is returned for the caller to log; the store then
// simply starts empty, as it did when the file was missing.
func (d *DB) Import(table, path string, load func(tx *sql.Tx, b []byte) error) error {
	if !d.Empty(table) {
		return nil
	}
	b, err := os.ReadFile(path)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return err
	}
	tx, err := d.Begin()
	if err != nil {
		return err
	}
	if err := load(tx, b); err != nil {
		tx.Rollback()
		return fmt.Errorf("importing %s: %w", path, err)
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	return keepMigrated(path)
}

// keepMigrated renames an imported legacy file to path+".migrated" and makes
// it readable by the engine's user only: these files can hold sign-in
// tokens and app keys (review C9). It is kept, not deleted, so nothing is
// lost if the import has to be redone; delete it once the engine works.
func keepMigrated(path string) error {
	if err := os.Rename(path, path+".migrated"); err != nil {
		return err
	}
	return os.Chmod(path+".migrated", 0o600)
}

// GetDoc and PutDoc keep one small JSON document by name (a singleton store).
func (d *DB) GetDoc(name string) ([]byte, bool, error) {
	var s string
	err := d.QueryRow(`SELECT data FROM docs WHERE name=?`, name).Scan(&s)
	if err == sql.ErrNoRows {
		return nil, false, nil
	}
	return []byte(s), err == nil, err
}

// PutDoc stores or replaces the document called name.
func (d *DB) PutDoc(name string, b []byte) error {
	_, err := d.Exec(`INSERT INTO docs(name,data) VALUES(?,?) ON CONFLICT(name) DO UPDATE SET data=excluded.data`, name, string(b))
	return err
}

// DeleteDoc removes the document called name (not an error when absent).
func (d *DB) DeleteDoc(name string) error {
	_, err := d.Exec(`DELETE FROM docs WHERE name=?`, name)
	return err
}

// ImportDoc imports a legacy file as the document called name, once.
func (d *DB) ImportDoc(name, path string) error {
	if _, ok, _ := d.GetDoc(name); ok {
		return nil
	}
	b, err := os.ReadFile(path)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return err
	}
	if err := d.PutDoc(name, b); err != nil {
		return err
	}
	return keepMigrated(path)
}

// DocNames lists the documents whose name starts with prefix.
func (d *DB) DocNames(prefix string) ([]string, error) {
	rows, err := d.Query(`SELECT name FROM docs WHERE substr(name,1,?)=? ORDER BY name`, len(prefix), prefix)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var n string
		if err := rows.Scan(&n); err != nil {
			return nil, err
		}
		out = append(out, n)
	}
	return out, rows.Err()
}
