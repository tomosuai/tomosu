// Copyright 2026 Tomosu AI Inc and the Tomosu contributors
// SPDX-License-Identifier: AGPL-3.0-only
// Additional terms under AGPL section 7 apply: see ADDITIONAL-TERMS.md.

// Package events is the engine's local operations log: what was scanned and
// found, accepted and rejected, what the model did, which indexes arrived,
// which rules and settings changed and what was contributed. The dashboard
// draws its charts from it and the settings pages use it as their audit log.
//
// It lives in the data folder (events/events.db, SQLite), is written by both
// `scan` and `run`, keeps events for a configurable number of days (default
// 365), and never leaves the machine.
package events

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	_ "github.com/mattn/go-sqlite3"

	"github.com/tomosuai/tomosu/engine/internal/sqlitespace"
)

// Kinds of event.
const (
	KindScan         = "scan"         // a pre-merge scan: Count findings, Data by label and category
	KindFindings     = "findings"     // a snapshot of open findings in the running engine
	KindReaction     = "reaction"     // Accept or Reject: Label is the reaction, Detail the reason
	KindModelRun     = "model_run"    // one model-assist run: Data holds its counts
	KindIndexPull    = "index_pull"   // code indexes pulled: Count downloaded, Detail the store
	KindSignals      = "signals"      // runtime signals firing: Count, Data by signal
	KindRuleChange   = "rule_change"  // a bundle installed or rolled back, or a custom rule saved
	KindSetting      = "setting"      // a setting changed in the UI (audit); secrets masked
	KindContribution = "contribution" // a contribution sent or saved
	KindPublish      = "publish"      // a report or comment published to a code host
	KindAccess       = "access"       // GitHub connected or disconnected, sign-in and sign-out
	KindFixPR        = "fix_pr"       // a fix pull request: Label opened, merged or closed; Data number, url, fix_source
)

// Event is one entry.
type Event struct {
	ID       int64          `json:"id"`
	At       time.Time      `json:"at"`
	Kind     string         `json:"kind"`
	Repo     string         `json:"repo,omitempty"`
	Service  string         `json:"service,omitempty"`
	Env      string         `json:"env,omitempty"`
	CheckID  string         `json:"check_id,omitempty"`
	Category string         `json:"category,omitempty"`
	Label    string         `json:"label,omitempty"`
	Detail   string         `json:"detail,omitempty"`
	Source   string         `json:"source,omitempty"` // cli, ui, run, api
	Actor    string         `json:"actor,omitempty"`  // who made a change, when known
	Count    int            `json:"count,omitempty"`
	Value    float64        `json:"value,omitempty"`
	Data     map[string]any `json:"data,omitempty"`
}

// DefaultDays is the default retention.
const DefaultDays = 365

// Store is the log. Safe for concurrent use.
type Store struct {
	db   *sql.DB
	days int
	now  func() time.Time
	mu   sync.Mutex
}

// Open opens (creating) the log under dataDir. days <= 0 means DefaultDays.
func Open(dataDir string, days int) (*Store, error) {
	if days <= 0 {
		days = DefaultDays
	}
	dir := filepath.Join(dataDir, "events")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, err
	}
	db, err := sql.Open("sqlite3", "file:"+filepath.Join(dir, "events.db")+"?_journal_mode=WAL&_synchronous=NORMAL&_busy_timeout=10000")
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(2)
	s := &Store{db: db, days: days, now: time.Now}
	if _, err := db.Exec(`CREATE TABLE IF NOT EXISTS events (
		id INTEGER PRIMARY KEY AUTOINCREMENT, at INTEGER NOT NULL, kind TEXT NOT NULL,
		repo TEXT, service TEXT, env TEXT, check_id TEXT, category TEXT, label TEXT, detail TEXT,
		source TEXT, actor TEXT, count INTEGER, value REAL, data TEXT);
		CREATE INDEX IF NOT EXISTS events_at ON events(at);
		CREATE INDEX IF NOT EXISTS events_kind ON events(kind, at);
		CREATE TABLE IF NOT EXISTS events_meta (key TEXT PRIMARY KEY, value TEXT)`); err != nil {
		db.Close()
		return nil, err
	}
	// Pruned events give their space back; a log made by an older engine is
	// rewritten once (an error leaves it working as before).
	_, _ = sqlitespace.Incremental(context.Background(), db)
	return s, nil
}

// Close closes the log.
func (s *Store) Close() error { return s.db.Close() }

// SetNow replaces the clock (tests).
func (s *Store) SetNow(now func() time.Time) { s.now = now }

// Add records events.
func (s *Store) Add(es ...Event) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	for _, e := range es {
		if e.At.IsZero() {
			e.At = s.now()
		}
		var data []byte
		if len(e.Data) > 0 {
			data, _ = json.Marshal(e.Data)
		}
		if _, err := tx.Exec(`INSERT INTO events(at,kind,repo,service,env,check_id,category,label,detail,source,actor,count,value,data) VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?)`,
			e.At.UnixMilli(), e.Kind, e.Repo, e.Service, e.Env, e.CheckID, e.Category, e.Label, e.Detail, e.Source, e.Actor, e.Count, e.Value, string(data)); err != nil {
			tx.Rollback()
			return err
		}
	}
	return tx.Commit()
}

// Filter selects events. Zero fields match everything.
type Filter struct {
	Kinds   []string
	Since   time.Time
	Until   time.Time
	Repo    string
	Service string
	Env     string
	// AfterID keeps only events with a larger id (the learning signals'
	// cursor), so a payload is built from what is new, not the whole log.
	AfterID int64
	Limit   int // newest first when set
}

// Query returns events, oldest first (newest first when Limit is set).
func (s *Store) Query(f Filter) ([]Event, error) {
	var where []string
	var args []any
	if len(f.Kinds) > 0 {
		where = append(where, "kind IN ("+strings.TrimSuffix(strings.Repeat("?,", len(f.Kinds)), ",")+")")
		for _, k := range f.Kinds {
			args = append(args, k)
		}
	}
	if f.AfterID > 0 {
		where, args = append(where, "id > ?"), append(args, f.AfterID)
	}
	if !f.Since.IsZero() {
		where, args = append(where, "at >= ?"), append(args, f.Since.UnixMilli())
	}
	if !f.Until.IsZero() {
		where, args = append(where, "at <= ?"), append(args, f.Until.UnixMilli())
	}
	for col, v := range map[string]string{"repo": f.Repo, "service": f.Service, "env": f.Env} {
		if v != "" {
			where, args = append(where, col+" = ?"), append(args, v)
		}
	}
	q := "SELECT id,at,kind,repo,service,env,check_id,category,label,detail,source,actor,count,value,data FROM events"
	if len(where) > 0 {
		q += " WHERE " + strings.Join(where, " AND ")
	}
	if f.Limit > 0 {
		q += " ORDER BY at DESC, id DESC LIMIT ?"
		args = append(args, f.Limit)
	} else {
		q += " ORDER BY at, id"
	}
	rows, err := s.db.Query(q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Event
	for rows.Next() {
		var e Event
		var at int64
		var repo, service, env, check, cat, label, detail, source, actor, data sql.NullString
		var count sql.NullInt64
		var value sql.NullFloat64
		if err := rows.Scan(&e.ID, &at, &e.Kind, &repo, &service, &env, &check, &cat, &label, &detail, &source, &actor, &count, &value, &data); err != nil {
			return nil, err
		}
		e.At = time.UnixMilli(at)
		e.Repo, e.Service, e.Env, e.CheckID, e.Category = repo.String, service.String, env.String, check.String, cat.String
		e.Label, e.Detail, e.Source, e.Actor = label.String, detail.String, source.String, actor.String
		e.Count, e.Value = int(count.Int64), value.Float64
		if data.String != "" {
			_ = json.Unmarshal([]byte(data.String), &e.Data)
		}
		out = append(out, e)
	}
	return out, rows.Err()
}

// Prune drops events older than the retention.
func (s *Store) Prune() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, err := s.db.Exec(`DELETE FROM events WHERE at < ?`, s.now().AddDate(0, 0, -s.days).UnixMilli()); err != nil {
		return err
	}
	return sqlitespace.Reclaim(context.Background(), s.db)
}

// Purge deletes the events recorded before cutoff (every event when cutoff is
// zero). With apply false it only counts them.
func (s *Store) Purge(cutoff time.Time, apply bool) (int64, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	where, args := "", []any{}
	if !cutoff.IsZero() {
		where, args = ` WHERE at < ?`, []any{cutoff.UnixMilli()}
	}
	if !apply {
		var n int64
		err := s.db.QueryRow(`SELECT COUNT(*) FROM events`+where, args...).Scan(&n)
		return n, err
	}
	res, err := s.db.Exec(`DELETE FROM events`+where, args...)
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}

// Seeded reports whether a one-time seed with this name ran, and marks it.
func (s *Store) Seeded(name string) (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var v string
	err := s.db.QueryRow(`SELECT value FROM events_meta WHERE key = ?`, "seed:"+name).Scan(&v)
	if err == nil {
		return true, nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return false, err
	}
	_, err = s.db.Exec(`INSERT INTO events_meta(key, value) VALUES(?, ?)`, "seed:"+name, s.now().Format(time.RFC3339))
	return false, err
}

// Facets lists the repos, services and environments seen, for filters.
func (s *Store) Facets() (repos, services, envs []string) {
	for col, dst := range map[string]*[]string{"repo": &repos, "service": &services, "env": &envs} {
		rows, err := s.db.Query("SELECT DISTINCT " + col + " FROM events WHERE " + col + " != '' ORDER BY 1")
		if err != nil {
			continue
		}
		for rows.Next() {
			var v string
			if rows.Scan(&v) == nil {
				*dst = append(*dst, v)
			}
		}
		rows.Close()
	}
	return
}
