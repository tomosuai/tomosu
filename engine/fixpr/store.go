// Copyright 2026 Tomosu AI Inc and the Tomosu contributors
// SPDX-License-Identifier: AGPL-3.0-only
// Additional terms under AGPL section 7 apply: see ADDITIONAL-TERMS.md.

package fixpr

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"sort"
	"sync"
	"time"

	"github.com/tomosuai/tomosu/engine/ghapp"
	"github.com/tomosuai/tomosu/engine/state"
)

// States of a fix pull request.
const (
	StateOpen   = "open"
	StateMerged = "merged"
	StateClosed = "closed" // closed without merging
)

// Record is one fix pull request.
type Record struct {
	FindingID string `json:"finding_id"`
	CheckID   string `json:"check_id"`
	Category  string `json:"category,omitempty"`
	Repo      string `json:"repo"`
	// Host is "gitlab" or "bitbucket" for a merge or pull request there;
	// empty for GitHub.
	Host   string `json:"host,omitempty"`
	Number int    `json:"number"`
	URL    string `json:"url"`
	Branch string `json:"branch"`
	// Base is the branch the pull request merges into.
	Base      string     `json:"base,omitempty"`
	State     string     `json:"state"`
	AutoMerge bool       `json:"auto_merge"`
	Public    bool       `json:"public,omitempty"`
	OpenedBy  string     `json:"opened_by,omitempty"`
	FixSource string     `json:"fix_source"`
	OpenedAt  time.Time  `json:"opened_at"`
	MergedAt  *time.Time `json:"merged_at,omitempty"`
	ClosedAt  *time.Time `json:"closed_at,omitempty"`
	CheckedAt *time.Time `json:"checked_at,omitempty"`
	// Note says what happened about auto-merge, in words. Not stored.
	Note string `json:"note,omitempty"`
	// Existing marks a pull request that was already open. Not stored.
	Existing bool `json:"existing,omitempty"`
	// Joined marks a fix added to an open pull request. Not stored.
	Joined bool `json:"joined,omitempty"`
}

// HoursToMerge is how long the pull request took to merge, or 0.
func (r Record) HoursToMerge() float64 {
	if r.MergedAt == nil {
		return 0
	}
	return r.MergedAt.Sub(r.OpenedAt).Hours()
}

// Store keeps fix pull requests in the engine's state database (table
// fix_prs). A file from an older version (github/fix-prs.json) is imported
// once.
type Store struct {
	db   *state.DB
	err  error
	path string
	mu   sync.Mutex
}

// OpenStore returns the store for dataDir. A database that cannot be opened is
// reported by every call, so a broken data folder shows as an error, never as
// an empty list that hides it.
func OpenStore(dataDir string) *Store {
	s := &Store{path: filepath.Join(dataDir, "github", "fix-prs.json")}
	s.db, s.err = state.Open(dataDir)
	if s.err == nil {
		s.err = s.db.Import("fix_prs", s.path, func(tx *sql.Tx, b []byte) error {
			var rs []Record
			if err := json.Unmarshal(b, &rs); err != nil {
				return err
			}
			for _, r := range rs {
				if err := insert(tx, r); err != nil {
					return err
				}
			}
			return nil
		})
		if s.err != nil {
			// The old file stays where it is and the store starts empty, as
			// it did when the file was missing.
			s.err = nil
		}
	}
	return s
}

type execer interface {
	Exec(query string, args ...any) (sql.Result, error)
}

func insert(x execer, r Record) error {
	b, err := json.Marshal(r)
	if err != nil {
		return err
	}
	_, err = x.Exec(`INSERT INTO fix_prs(host,repo,number,finding_id,opened_at,state,data) VALUES(?,?,?,?,?,?,?)`,
		r.Host, r.Repo, r.Number, r.FindingID, r.OpenedAt.UnixMilli(), r.State, string(b))
	return err
}

func (s *Store) load() ([]Record, error) {
	if s.err != nil {
		return nil, s.err
	}
	rows, err := s.db.Query(`SELECT data FROM fix_prs ORDER BY id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var rs []Record
	for rows.Next() {
		var d string
		var r Record
		if err := rows.Scan(&d); err != nil {
			return nil, err
		}
		if err := json.Unmarshal([]byte(d), &r); err != nil {
			return nil, err
		}
		rs = append(rs, r)
	}
	return rs, rows.Err()
}

// List returns all records, newest first.
func (s *Store) List() ([]Record, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	rs, err := s.load()
	sort.SliceStable(rs, func(i, j int) bool { return rs[i].OpenedAt.After(rs[j].OpenedAt) })
	return rs, err
}

// ForFinding returns the latest pull request for a finding, or nil.
func (s *Store) ForFinding(id string) *Record {
	rs, _ := s.List()
	for i := range rs {
		if rs[i].FindingID == id {
			return &rs[i]
		}
	}
	return nil
}

// Put adds a record, or updates the one for the same finding in the same
// pull request (several findings can share one pull request).
// It reports whether the record is new.
func (s *Store) Put(r Record) (bool, error) {
	if s.err != nil {
		return false, s.err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	tx, err := s.db.Begin()
	if err != nil {
		return false, err
	}
	defer tx.Rollback()
	rows, err := tx.Query(`SELECT id, data FROM fix_prs WHERE repo=? AND number=? ORDER BY id`, r.Repo, r.Number)
	if err != nil {
		return false, err
	}
	r.Note, r.Existing = "", false
	var hit int64
	for rows.Next() {
		var id int64
		var d string
		var old Record
		if err := rows.Scan(&id, &d); err != nil {
			rows.Close()
			return false, err
		}
		if json.Unmarshal([]byte(d), &old) != nil {
			continue
		}
		if old.FindingID == r.FindingID || old.FindingID == "" || r.FindingID == "" {
			if r.OpenedAt.IsZero() || old.OpenedAt.Before(r.OpenedAt) {
				r.OpenedAt = old.OpenedAt
			}
			hit = id
			break
		}
	}
	rows.Close()
	if hit != 0 {
		b, err := json.Marshal(r)
		if err != nil {
			return false, err
		}
		if _, err := tx.Exec(`UPDATE fix_prs SET host=?, finding_id=?, opened_at=?, state=?, data=? WHERE id=?`,
			r.Host, r.FindingID, r.OpenedAt.UnixMilli(), r.State, string(b), hit); err != nil {
			return false, err
		}
		return false, tx.Commit()
	}
	if err := insert(tx, r); err != nil {
		return false, err
	}
	return true, tx.Commit()
}

// Change is a pull request that merged or closed since it was last checked.
type Change struct{ Record Record }

// Refresh asks GitHub about every open pull request and records merges and
// closes. token returns a token that can read repo (the app's installation
// token, so it works without anyone signed in).
func (s *Store) Refresh(ctx context.Context, hosts ghapp.Hosts, token func(ctx context.Context, repo string) (string, error)) ([]Record, error) {
	rs, err := s.List()
	if err != nil {
		return nil, err
	}
	cl := ghapp.NewClient(hosts)
	var changed []Record
	var firstErr error
	now := time.Now().UTC()
	for _, r := range rs {
		if r.State != StateOpen || r.Host != "" {
			continue // GitLab and Bitbucket are checked with RefreshOn
		}
		tok, err := token(ctx, r.Repo)
		if err != nil {
			firstErr = errors.Join(firstErr, fmt.Errorf("%s: %w", r.Repo, err))
			continue
		}
		var p pull
		if err := cl.API(ctx, "GET", fmt.Sprintf("/repos/%s/pulls/%d", r.Repo, r.Number), tok, nil, &p); err != nil {
			firstErr = errors.Join(firstErr, fmt.Errorf("%s#%d: %w", r.Repo, r.Number, err))
			continue
		}
		r.CheckedAt = &now
		r.AutoMerge = p.AutoMerge != nil
		switch {
		case p.Merged || p.MergedAt != nil:
			r.State, r.MergedAt = StateMerged, firstTime(p.MergedAt, now)
		case p.State == "closed":
			r.State, r.ClosedAt = StateClosed, firstTime(p.ClosedAt, now)
		}
		if _, err := s.Put(r); err != nil {
			return changed, err
		}
		if r.State != StateOpen {
			changed = append(changed, r)
		}
	}
	return changed, firstErr
}

// RefreshOn asks GitLab or Bitbucket about this host's open requests, as
// the person signed in there (only the repositories they can reach).
func (s *Store) RefreshOn(ctx context.Context, f Forge, canRead func(repo string) bool) ([]Record, error) {
	rs, err := s.List()
	if err != nil {
		return nil, err
	}
	var changed []Record
	var firstErr error
	now := time.Now().UTC()
	for _, r := range rs {
		if r.State != StateOpen || r.Host != f.Name() || (canRead != nil && !canRead(r.Repo)) {
			continue
		}
		st, err := f.RequestState(ctx, r.Repo, r.Number)
		if err != nil {
			firstErr = errors.Join(firstErr, fmt.Errorf("%s#%d: %w", r.Repo, r.Number, err))
			continue
		}
		r.CheckedAt = &now
		switch st {
		case "merged":
			r.State, r.MergedAt = StateMerged, &now
		case "closed":
			r.State, r.ClosedAt = StateClosed, &now
		}
		if _, err := s.Put(r); err != nil {
			return changed, err
		}
		if r.State != StateOpen {
			changed = append(changed, r)
		}
	}
	return changed, firstErr
}

func firstTime(t *time.Time, def time.Time) *time.Time {
	if t != nil {
		u := t.UTC()
		return &u
	}
	return &def
}

// Stats summarise fix pull requests for the dashboard.
type Stats struct {
	Opened             int                       `json:"opened"`
	Open               int                       `json:"open"`
	Merged             int                       `json:"merged"`
	Closed             int                       `json:"closed"`
	AutoMerge          int                       `json:"auto_merge"`
	MedianHoursToMerge float64                   `json:"median_hours_to_merge"`
	BySource           map[string]map[string]int `json:"by_source"` // fix source → state → count
	Recent             []Record                  `json:"recent"`
}

// Summarise computes Stats for pull requests opened since since (zero: all).
func Summarise(rs []Record, since time.Time) Stats {
	st := Stats{BySource: map[string]map[string]int{}}
	var hours []float64
	// One pull request can fix several findings: count pull requests.
	var pulls []Record
	seen := map[string]bool{}
	for _, r := range rs {
		key := fmt.Sprintf("%s#%d", r.Repo, r.Number)
		if r.Number == 0 {
			key = r.FindingID
		}
		if !seen[key] {
			seen[key] = true
			pulls = append(pulls, r)
		}
	}
	for _, r := range pulls {
		if !since.IsZero() && r.OpenedAt.Before(since) {
			continue
		}
		st.Opened++
		switch r.State {
		case StateOpen:
			st.Open++
		case StateMerged:
			st.Merged++
			hours = append(hours, r.HoursToMerge())
		case StateClosed:
			st.Closed++
		}
		if r.AutoMerge {
			st.AutoMerge++
		}
		src := r.FixSource
		if src == "" {
			src = "template"
		}
		if st.BySource[src] == nil {
			st.BySource[src] = map[string]int{}
		}
		st.BySource[src][r.State]++
		st.BySource[src]["opened"]++
		if len(st.Recent) < 10 {
			st.Recent = append(st.Recent, r)
		}
	}
	if len(hours) > 0 {
		sort.Float64s(hours)
		st.MedianHoursToMerge = hours[len(hours)/2]
	}
	return st
}

// OpenPulls are the open fix pull requests, newest first: one record per
// pull request.
func (s *Store) OpenPulls() []Record {
	rs, err := s.List()
	if err != nil {
		return nil
	}
	var out []Record
	for _, p := range ByPull(rs) {
		if p.State == StateOpen {
			out = append(out, p.Record)
		}
	}
	return out
}

// ByPull groups records by pull request: one entry per pull request with
// the findings it fixes, newest first.
func ByPull(rs []Record) []Pull {
	idx := map[string]int{}
	var out []Pull
	for _, r := range rs {
		key := r.URL
		if key == "" {
			continue
		}
		i, ok := idx[key]
		if !ok {
			idx[key] = len(out)
			out = append(out, Pull{Record: r})
			i = len(out) - 1
		}
		p := &out[i]
		p.Findings = append(p.Findings, r.FindingID)
		if r.OpenedAt.Before(p.OpenedAt) {
			p.OpenedAt = r.OpenedAt
		}
		if r.State != "" {
			p.State = r.State
		}
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].OpenedAt.After(out[j].OpenedAt) })
	return out
}

// Pull is one pull request and the findings it fixes.
type Pull struct {
	Record
	Findings []string
}

// Forget deletes the records of fix pull requests for the findings in ids,
// for a repository or branch removed from the app, and returns them. Pull
// requests still open on the code host stay open there.
func (s *Store) Forget(ids map[string]bool) ([]Record, error) {
	if s.err != nil {
		return nil, s.err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	rows, err := s.db.Query(`SELECT id, finding_id, data FROM fix_prs`)
	if err != nil {
		return nil, err
	}
	var gone []Record
	var drop []int64
	for rows.Next() {
		var id int64
		var fid, d string
		if err := rows.Scan(&id, &fid, &d); err != nil {
			rows.Close()
			return nil, err
		}
		if !ids[fid] {
			continue
		}
		var r Record
		if json.Unmarshal([]byte(d), &r) == nil {
			gone = append(gone, r)
		}
		drop = append(drop, id)
	}
	rows.Close()
	for _, id := range drop {
		if _, err := s.db.Exec(`DELETE FROM fix_prs WHERE id=?`, id); err != nil {
			return gone, err
		}
	}
	return gone, nil
}
