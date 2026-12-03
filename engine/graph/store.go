// Copyright 2026 Tomosu AI Inc and the Tomosu contributors
// SPDX-License-Identifier: AGPL-3.0-only
// Additional terms under AGPL section 7 apply: see ADDITIONAL-TERMS.md.

// Package graph is the engine's context graph:
// environments, services, instances and the versions each instance runs,
// operations (endpoints and dependencies) with per-minute aggregates, kept
// error and slow spans, exceptions, log templates, metrics, and links from
// each of them to code. It lives in embedded SQLite (WAL) behind this package
// so storage can be swapped later.
package graph

import (
	"database/sql"
	"fmt"
	"os"
	"path/filepath"
	"time"

	_ "github.com/mattn/go-sqlite3"
)

// SchemaVersion of the store. Migrations run on open.
const SchemaVersion = 1

var migrations = []string{
	// 1
	`CREATE TABLE IF NOT EXISTS services (
		id INTEGER PRIMARY KEY, env TEXT NOT NULL, cluster TEXT NOT NULL, namespace TEXT NOT NULL, name TEXT NOT NULL,
		first_seen INTEGER NOT NULL, last_seen INTEGER NOT NULL, UNIQUE(env, cluster, namespace, name));
	CREATE TABLE IF NOT EXISTS instances (
		service_id INTEGER NOT NULL, instance TEXT NOT NULL, version TEXT NOT NULL, language TEXT NOT NULL,
		first_seen INTEGER NOT NULL, last_seen INTEGER NOT NULL, PRIMARY KEY(service_id, instance, version));
	CREATE TABLE IF NOT EXISTS operations (
		id INTEGER PRIMARY KEY, service_id INTEGER NOT NULL, kind TEXT NOT NULL, system TEXT NOT NULL,
		name TEXT NOT NULL, peer TEXT NOT NULL, UNIQUE(service_id, kind, name, peer));
	CREATE TABLE IF NOT EXISTS op_minutes (
		op_id INTEGER NOT NULL, minute INTEGER NOT NULL, version TEXT NOT NULL, count INTEGER NOT NULL, errors INTEGER NOT NULL,
		sum_ms REAL NOT NULL, max_ms REAL NOT NULL, buckets TEXT NOT NULL, codes TEXT NOT NULL,
		PRIMARY KEY(op_id, minute, version));
	CREATE TABLE IF NOT EXISTS spans (
		trace_id TEXT NOT NULL, span_id TEXT NOT NULL, parent_id TEXT NOT NULL, service_id INTEGER NOT NULL, op_id INTEGER NOT NULL,
		instance TEXT NOT NULL, version TEXT NOT NULL, start INTEGER NOT NULL, dur_ms REAL NOT NULL, error INTEGER NOT NULL,
		reason TEXT NOT NULL, attrs TEXT NOT NULL, status TEXT NOT NULL, exc_type TEXT NOT NULL, exc_message TEXT NOT NULL, frames TEXT NOT NULL,
		PRIMARY KEY(trace_id, span_id));
	CREATE INDEX IF NOT EXISTS spans_op ON spans(op_id, start);
	CREATE INDEX IF NOT EXISTS spans_start ON spans(start);
	CREATE TABLE IF NOT EXISTS exceptions (
		id INTEGER PRIMARY KEY, service_id INTEGER NOT NULL, op_id INTEGER NOT NULL, type TEXT NOT NULL, message TEXT NOT NULL,
		count INTEGER NOT NULL, first_seen INTEGER NOT NULL, last_seen INTEGER NOT NULL, UNIQUE(service_id, op_id, type, message));
	CREATE TABLE IF NOT EXISTS log_templates (
		id INTEGER PRIMARY KEY, service_id INTEGER NOT NULL, severity INTEGER NOT NULL, template TEXT NOT NULL,
		count INTEGER NOT NULL, with_trace INTEGER NOT NULL, first_seen INTEGER NOT NULL, last_seen INTEGER NOT NULL,
		UNIQUE(service_id, severity, template));
	CREATE TABLE IF NOT EXISTS log_minutes (
		template_id INTEGER NOT NULL, minute INTEGER NOT NULL, version TEXT NOT NULL, count INTEGER NOT NULL,
		PRIMARY KEY(template_id, minute, version));
	CREATE TABLE IF NOT EXISTS metric_minutes (
		service_id INTEGER NOT NULL, instance TEXT NOT NULL, name TEXT NOT NULL, minute INTEGER NOT NULL, kind TEXT NOT NULL, unit TEXT NOT NULL,
		count INTEGER NOT NULL, sum REAL NOT NULL, min REAL NOT NULL, max REAL NOT NULL, last REAL NOT NULL,
		PRIMARY KEY(service_id, instance, name, minute));
	CREATE TABLE IF NOT EXISTS links (
		service_id INTEGER NOT NULL, version TEXT NOT NULL, subject TEXT NOT NULL,
		repo TEXT NOT NULL, commit_sha TEXT NOT NULL, file TEXT NOT NULL, line INTEGER NOT NULL, symbol TEXT NOT NULL,
		method TEXT NOT NULL, confidence REAL NOT NULL, detail TEXT NOT NULL, updated INTEGER NOT NULL,
		PRIMARY KEY(service_id, version, subject));`,
	// 2: error durations and error classes per operation, call trees, signal state
	`ALTER TABLE op_minutes ADD COLUMN err_sum_ms REAL NOT NULL DEFAULT 0;
	ALTER TABLE op_minutes ADD COLUMN timeouts INTEGER NOT NULL DEFAULT 0;
	ALTER TABLE op_minutes ADD COLUMN refused INTEGER NOT NULL DEFAULT 0;
	ALTER TABLE op_minutes ADD COLUMN dns INTEGER NOT NULL DEFAULT 0;
	ALTER TABLE op_minutes ADD COLUMN throttled INTEGER NOT NULL DEFAULT 0;
	CREATE TABLE IF NOT EXISTS edge_minutes (
		caller_op INTEGER NOT NULL, callee_op INTEGER NOT NULL, minute INTEGER NOT NULL,
		parents INTEGER NOT NULL, calls INTEGER NOT NULL, errors INTEGER NOT NULL, timeouts INTEGER NOT NULL, refused INTEGER NOT NULL,
		dns INTEGER NOT NULL, c429 INTEGER NOT NULL, c5xx INTEGER NOT NULL, sum_ms REAL NOT NULL, err_sum_ms REAL NOT NULL, max_ms REAL NOT NULL,
		buckets TEXT NOT NULL, repeat_parents INTEGER NOT NULL, fast_retries INTEGER NOT NULL, max_per_request INTEGER NOT NULL,
		PRIMARY KEY(caller_op, callee_op, minute));
	CREATE INDEX IF NOT EXISTS edge_minute ON edge_minutes(minute);
	CREATE TABLE IF NOT EXISTS signal_state (
		check_id TEXT NOT NULL, subject TEXT NOT NULL, service_id INTEGER NOT NULL, status TEXT NOT NULL,
		first_seen INTEGER NOT NULL, last_seen INTEGER NOT NULL, last_eval INTEGER NOT NULL,
		evals_true INTEGER NOT NULL, false_streak INTEGER NOT NULL, finding TEXT NOT NULL,
		PRIMARY KEY(check_id, subject));`,
	// 3: Accept / Reject on recommendations. The latest reaction per
	// finding wins; a reject hides the finding for that code location.
	`CREATE TABLE IF NOT EXISTS reactions (
		finding_id TEXT NOT NULL, check_id TEXT NOT NULL, reaction TEXT NOT NULL, reason TEXT NOT NULL DEFAULT '',
		note TEXT NOT NULL DEFAULT '', source TEXT NOT NULL DEFAULT '', at INTEGER NOT NULL);
	CREATE INDEX IF NOT EXISTS reactions_finding ON reactions(finding_id, at);`,
	// 4: client errors and permanent failures on call edges (with the
	// retries made after them and per-status counts), whether a metric is a
	// monotonic counter, and the latest exception seen with a log template.
	// Additive only: existing rows read as zero, empty or false.
	`ALTER TABLE edge_minutes ADD COLUMN c4xx INTEGER NOT NULL DEFAULT 0;
	ALTER TABLE edge_minutes ADD COLUMN permanent INTEGER NOT NULL DEFAULT 0;
	ALTER TABLE edge_minutes ADD COLUMN retries_after_permanent INTEGER NOT NULL DEFAULT 0;
	ALTER TABLE edge_minutes ADD COLUMN failed INTEGER NOT NULL DEFAULT 0;
	ALTER TABLE edge_minutes ADD COLUMN codes TEXT NOT NULL DEFAULT '{}';
	ALTER TABLE metric_minutes ADD COLUMN monotonic INTEGER NOT NULL DEFAULT 0;
	ALTER TABLE log_templates ADD COLUMN exc_type TEXT NOT NULL DEFAULT '';
	ALTER TABLE log_templates ADD COLUMN exc_message TEXT NOT NULL DEFAULT '';
	ALTER TABLE log_templates ADD COLUMN exc_at INTEGER NOT NULL DEFAULT 0;`,
}

// Store is the context graph database.
type Store struct {
	db   *sql.DB
	path string
}

// Open opens (creating if needed) the store at path and runs migrations.
// An unreadable or newer store is refused rather than overwritten.
func Open(path string) (*Store, error) {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return nil, err
	}
	db, err := sql.Open("sqlite3", "file:"+path+"?_journal_mode=WAL&_synchronous=NORMAL&_busy_timeout=10000&_txlock=immediate")
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(4)
	s := &Store{db: db, path: path}
	if err := s.migrate(); err != nil {
		db.Close()
		return nil, err
	}
	return s, nil
}

func (s *Store) migrate() error {
	if _, err := s.db.Exec(`CREATE TABLE IF NOT EXISTS meta (key TEXT PRIMARY KEY, value TEXT NOT NULL)`); err != nil {
		return err
	}
	var v int
	err := s.db.QueryRow(`SELECT CAST(value AS INTEGER) FROM meta WHERE key='schema_version'`).Scan(&v)
	if err != nil && err != sql.ErrNoRows {
		return err
	}
	if v > len(migrations) {
		return fmt.Errorf("store %s has schema %d, newer than this engine (%d); upgrade the engine or move the data directory", s.path, v, len(migrations))
	}
	for i := v; i < len(migrations); i++ {
		tx, err := s.db.Begin()
		if err != nil {
			return err
		}
		if _, err := tx.Exec(migrations[i]); err != nil {
			tx.Rollback()
			return fmt.Errorf("migration %d: %w", i+1, err)
		}
		if _, err := tx.Exec(`INSERT INTO meta(key, value) VALUES('schema_version', ?) ON CONFLICT(key) DO UPDATE SET value=excluded.value`, fmt.Sprint(i+1)); err != nil {
			tx.Rollback()
			return err
		}
		if err := tx.Commit(); err != nil {
			return err
		}
	}
	return nil
}

// Close closes the store.
func (s *Store) Close() error { return s.db.Close() }

// DB exposes the database to the runtime evaluator.
func (s *Store) DB() *sql.DB { return s.db }

// Prune deletes detail older than detail and aggregates older than agg.
func (s *Store) Prune(now time.Time, detail, agg time.Duration) error {
	dcut := now.Add(-detail).UnixMilli()
	acut := now.Add(-agg).Unix() / 60 * 60
	stmts := []struct {
		q   string
		arg int64
	}{
		{`DELETE FROM spans WHERE start < ?`, dcut},
		{`DELETE FROM op_minutes WHERE minute < ?`, acut},
		{`DELETE FROM log_minutes WHERE minute < ?`, acut},
		{`DELETE FROM metric_minutes WHERE minute < ?`, acut},
		{`DELETE FROM edge_minutes WHERE minute < ?`, acut},
		{`DELETE FROM signal_state WHERE status = 'resolved' AND last_seen < ?`, now.Add(-agg).UnixMilli()},
		{`DELETE FROM exceptions WHERE last_seen < ?`, now.Add(-agg).UnixMilli()},
	}
	for _, st := range stmts {
		if _, err := s.db.Exec(st.q, st.arg); err != nil {
			return err
		}
	}
	return nil
}
