// Copyright 2026 Tomosu AI Inc and the Tomosu contributors
// SPDX-License-Identifier: AGPL-3.0-only
// Additional terms under AGPL section 7 apply: see ADDITIONAL-TERMS.md.

package appsvc

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"

	_ "github.com/mattn/go-sqlite3"
)

// The service keeps its own small database, <data-dir>/app-service/app.db,
// apart from the engine's state database: a service that only hands out
// tokens has no other engine state, and an engine never needs these tables.
// Like the state database, the folder is 0700 and the files 0600.
var storeMigrations = []string{
	// 1: installations, their repositories, and webhook deliveries seen
	`CREATE TABLE IF NOT EXISTS installations (
		id INTEGER PRIMARY KEY, account_login TEXT NOT NULL, account_id INTEGER NOT NULL,
		account_type TEXT NOT NULL DEFAULT '', suspended INTEGER NOT NULL DEFAULT 0,
		repository_selection TEXT NOT NULL DEFAULT '', updated_at INTEGER NOT NULL);
	CREATE TABLE IF NOT EXISTS installation_repositories (
		installation_id INTEGER NOT NULL REFERENCES installations(id) ON DELETE CASCADE,
		repo_id INTEGER NOT NULL, full_name TEXT NOT NULL,
		PRIMARY KEY (installation_id, repo_id));
	CREATE INDEX IF NOT EXISTS installation_repositories_repo ON installation_repositories(repo_id);
	CREATE TABLE IF NOT EXISTS deliveries (id TEXT PRIMARY KEY, at INTEGER NOT NULL);
	CREATE INDEX IF NOT EXISTS deliveries_at ON deliveries(at);`,
}

// deliveryMemory is how long a webhook delivery id is remembered: GitHub
// lets a delivery be redelivered for three days.
const deliveryMemory = 72 * time.Hour

// Installation is one installation of the app on an account.
type Installation struct {
	ID          int64
	AccountID   int64
	Login       string
	AccountType string // "Organization" or "User"
	Suspended   bool
	Selection   string // "all" or "selected"
}

// Repository is a repository an installation covers.
type Repository struct {
	ID       int64
	FullName string
}

// Store is the installations store.
type Store struct {
	db   *sql.DB
	path string
}

// OpenStore opens (creating on first use) the store under dataDir.
func OpenStore(dataDir string) (*Store, error) {
	dir, err := filepath.Abs(filepath.Join(dataDir, "app-service"))
	if err != nil {
		return nil, err
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, err
	}
	_ = os.Chmod(dir, 0o700)
	path := filepath.Join(dir, "app.db")
	// Created private before SQLite opens it, so it is never briefly readable.
	if f, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0o600); err == nil {
		f.Close()
	}
	db, err := sql.Open("sqlite3", "file:"+path+"?_journal_mode=WAL&_synchronous=NORMAL&_busy_timeout=10000&_txlock=immediate&_foreign_keys=on")
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(4)
	s := &Store{db: db, path: path}
	if err := s.migrate(); err != nil {
		db.Close()
		return nil, err
	}
	for _, p := range []string{path, path + "-wal", path + "-shm"} {
		if _, err := os.Stat(p); err == nil {
			_ = os.Chmod(p, 0o600)
		}
	}
	return s, nil
}

// Path is the database file.
func (s *Store) Path() string { return s.path }

// Close closes the database.
func (s *Store) Close() error { return s.db.Close() }

func (s *Store) migrate() error {
	if _, err := s.db.Exec(`CREATE TABLE IF NOT EXISTS meta (key TEXT PRIMARY KEY, value TEXT NOT NULL)`); err != nil {
		return err
	}
	var v int
	err := s.db.QueryRow(`SELECT CAST(value AS INTEGER) FROM meta WHERE key='schema_version'`).Scan(&v)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	if v > len(storeMigrations) {
		return fmt.Errorf("%s has schema %d, newer than this version (%d); upgrade or move the data directory", s.path, v, len(storeMigrations))
	}
	for i := v; i < len(storeMigrations); i++ {
		tx, err := s.db.Begin()
		if err != nil {
			return err
		}
		if _, err := tx.Exec(storeMigrations[i]); err != nil {
			tx.Rollback()
			return fmt.Errorf("app service migration %d: %w", i+1, err)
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

// change is one webhook's effect on the store, applied in the same
// transaction that records its delivery id.
type change func(tx *sql.Tx) error

// apply records delivery (when not empty) and runs ch, in one transaction.
// It reports false, and changes nothing, when the delivery was seen before.
func (s *Store) apply(ctx context.Context, delivery string, now time.Time, ch change) (bool, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return false, err
	}
	defer tx.Rollback()
	if delivery != "" {
		res, err := tx.Exec(`INSERT INTO deliveries(id, at) VALUES(?, ?) ON CONFLICT(id) DO NOTHING`, delivery, now.Unix())
		if err != nil {
			return false, err
		}
		if n, _ := res.RowsAffected(); n == 0 {
			return false, nil
		}
		if _, err := tx.Exec(`DELETE FROM deliveries WHERE at < ?`, now.Add(-deliveryMemory).Unix()); err != nil {
			return false, err
		}
	}
	if ch != nil {
		if err := ch(tx); err != nil {
			return false, err
		}
	}
	return true, tx.Commit()
}

func upsertInstallation(tx *sql.Tx, in Installation, now time.Time) error {
	_, err := tx.Exec(`INSERT INTO installations(id, account_login, account_id, account_type, suspended, repository_selection, updated_at)
		VALUES(?,?,?,?,?,?,?)
		ON CONFLICT(id) DO UPDATE SET account_login=excluded.account_login, account_id=excluded.account_id,
			account_type=excluded.account_type, suspended=excluded.suspended,
			repository_selection=CASE WHEN excluded.repository_selection='' THEN installations.repository_selection ELSE excluded.repository_selection END,
			updated_at=excluded.updated_at`,
		in.ID, in.Login, in.AccountID, in.AccountType, in.Suspended, in.Selection, now.Unix())
	return err
}

func deleteInstallation(tx *sql.Tx, id int64) error {
	if _, err := tx.Exec(`DELETE FROM installation_repositories WHERE installation_id=?`, id); err != nil {
		return err
	}
	_, err := tx.Exec(`DELETE FROM installations WHERE id=?`, id)
	return err
}

func replaceRepositories(tx *sql.Tx, id int64, repos []Repository) error {
	if _, err := tx.Exec(`DELETE FROM installation_repositories WHERE installation_id=?`, id); err != nil {
		return err
	}
	return addRepositories(tx, id, repos)
}

func addRepositories(tx *sql.Tx, id int64, repos []Repository) error {
	for _, r := range repos {
		if r.ID <= 0 {
			continue
		}
		if _, err := tx.Exec(`INSERT INTO installation_repositories(installation_id, repo_id, full_name) VALUES(?,?,?)
			ON CONFLICT(installation_id, repo_id) DO UPDATE SET full_name=excluded.full_name`, id, r.ID, r.FullName); err != nil {
			return err
		}
	}
	return nil
}

func removeRepositories(tx *sql.Tx, id int64, repos []Repository) error {
	for _, r := range repos {
		if _, err := tx.Exec(`DELETE FROM installation_repositories WHERE installation_id=? AND repo_id=?`, id, r.ID); err != nil {
			return err
		}
	}
	return nil
}

// Installation returns the installation with this id, or nil.
func (s *Store) Installation(ctx context.Context, id int64) (*Installation, error) {
	return s.one(ctx, `SELECT id, account_id, account_login, account_type, suspended, repository_selection FROM installations WHERE id=?`, id)
}

// ForRepository returns the installation that covers the repository with
// this id, or nil when none does. Should two installations list it (only
// possible after missed webhooks), none is returned: the answer would be a
// guess.
func (s *Store) ForRepository(ctx context.Context, repoID int64) (*Installation, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT i.id, i.account_id, i.account_login, i.account_type, i.suspended, i.repository_selection
		FROM installation_repositories r JOIN installations i ON i.id = r.installation_id WHERE r.repo_id=? LIMIT 2`, repoID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var found []Installation
	for rows.Next() {
		var in Installation
		if err := rows.Scan(&in.ID, &in.AccountID, &in.Login, &in.AccountType, &in.Suspended, &in.Selection); err != nil {
			return nil, err
		}
		found = append(found, in)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if len(found) != 1 {
		return nil, nil
	}
	return &found[0], nil
}

// Repositories lists an installation's repositories, by id.
func (s *Store) Repositories(ctx context.Context, id int64) ([]Repository, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT repo_id, full_name FROM installation_repositories WHERE installation_id=? ORDER BY repo_id`, id)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Repository
	for rows.Next() {
		var r Repository
		if err := rows.Scan(&r.ID, &r.FullName); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

func (s *Store) one(ctx context.Context, q string, args ...any) (*Installation, error) {
	var in Installation
	err := s.db.QueryRowContext(ctx, q, args...).Scan(&in.ID, &in.AccountID, &in.Login, &in.AccountType, &in.Suspended, &in.Selection)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &in, nil
}
