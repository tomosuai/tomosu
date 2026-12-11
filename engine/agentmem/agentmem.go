// Copyright 2026 Tomosu AI Inc and the Tomosu contributors
// SPDX-License-Identifier: AGPL-3.0-only
// Additional terms under AGPL section 7 apply: see ADDITIONAL-TERMS.md.

// Package agentmem is model assist's local memory: the
// verdicts, drafts and suggestions a model produced, kept in the engine's
// state database so later runs can reuse verdicts instead of asking again, give
// the model this team's earlier feedback as examples, show every agent step
// in `explain`, and summarise the week's work in a digest.
//
// Memory never leaves the machine. Learning signals are built elsewhere
// and carry none of it. Entries older than the retention (llm.memory_days,
// 30 by default) are dropped, and `memory reset` deletes them.
package agentmem

import (
	"bufio"
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/tomosuai/tomosu/engine/internal/sqlitespace"
	"github.com/tomosuai/tomosu/engine/state"
)

// Entry kinds.
const (
	KindFinding    = "finding"    // the model's work on a rule finding
	KindSuggestion = "suggestion" // a grounded AI-suggested finding
	KindRun        = "run"        // one run's summary
)

// Entry is one remembered item.
type Entry struct {
	Kind      string    `json:"kind"`
	At        time.Time `json:"at"`
	Mode      string    `json:"mode,omitempty"` // scan or run
	Repo      string    `json:"repo,omitempty"`
	FindingID string    `json:"finding_id,omitempty"`
	CheckID   string    `json:"check_id,omitempty"`
	Category  string    `json:"category,omitempty"`
	File      string    `json:"file,omitempty"`
	Line      int       `json:"line,omitempty"`
	Verdict   string    `json:"verdict,omitempty"`
	Reason    string    `json:"reason,omitempty"`
	Steps     []string  `json:"steps,omitempty"`
	// FixSource is template, ai-draft or alternative (an AI draft offered
	// next to a template fix), or "" when no fix was drafted.
	FixSource string `json:"fix_source,omitempty"`
	// DraftOK is true when a model draft passed verification.
	DraftOK bool `json:"draft_ok,omitempty"`
	// Suggestions: the pattern key (category and normalised title), the
	// model's words and the flagged code lines, for `rules propose`.
	Pattern        string `json:"pattern,omitempty"`
	Title          string `json:"title,omitempty"`
	Risk           string `json:"risk,omitempty"`
	Recommendation string `json:"recommendation,omitempty"`
	Code           string `json:"code,omitempty"`
	Shadow         bool   `json:"shadow,omitempty"`
	// Example is the flagged function with its imports, the flagged line
	// marked "# expect-finding"; Fixed is the same with the verified AI
	// draft. They become a proposed rule's positive and negative examples.
	Example  string `json:"example,omitempty"`
	Fixed    string `json:"fixed,omitempty"`
	Language string `json:"language,omitempty"`
	// CodeTrimmed marks an entry whose Code, Example and Fixed were cleared
	// because the fix for its finding merged: the code now lives in the
	// repository, so the memory keeps only the verdict and the words.
	CodeTrimmed bool `json:"code_trimmed,omitempty"`
	// Runs: the counts of report.ModelSummary.
	Run *RunCounts `json:"run,omitempty"`
}

// RunCounts are one run's numbers.
type RunCounts struct {
	Provider      string `json:"provider"`
	Confirmed     int    `json:"confirmed"`
	Doubted       int    `json:"doubted"`
	FixUnsuitable int    `json:"fix_unsuitable,omitempty"`
	FixesDrafted  int    `json:"fixes_drafted"`
	DraftsFailed  int    `json:"drafts_failed,omitempty"`
	NewPatterns   int    `json:"new_patterns"`
	Shadow        int    `json:"shadow,omitempty"`
	Ungrounded    int    `json:"ungrounded,omitempty"`
	Reused        int    `json:"reused,omitempty"`
	Requests      int    `json:"requests"`
	Tokens        int    `json:"tokens_estimate"`
	Stopped       string `json:"stopped,omitempty"`
}

// PatternKey names an AI-suggested pattern: its category and title, lower
// case with spaces collapsed, so the same suggestion in different places
// counts as one pattern.
func PatternKey(category, title string) string {
	return category + "|" + strings.Join(strings.Fields(strings.ToLower(title)), " ")
}

// DefaultDays is the default retention.
const DefaultDays = 30

// Memory is the store. It is safe for concurrent use, also across processes
// (`scan` and `run` share the engine's state database).
type Memory struct {
	db   *state.DB
	err  error
	path string
	days int
	now  func() time.Time
	mu   sync.Mutex
}

// Open returns the memory kept under dataDir. days <= 0 means DefaultDays.
// A memory.jsonl from an older version is imported once.
func Open(dataDir string, days int) *Memory {
	if days <= 0 {
		days = DefaultDays
	}
	m := &Memory{path: filepath.Join(dataDir, "agent", "memory.jsonl"), days: days, now: time.Now}
	m.db, m.err = state.Open(dataDir)
	if m.err == nil {
		_ = m.db.Import("agent_memory", m.path, func(tx *sql.Tx, b []byte) error {
			sc := bufio.NewScanner(bytes.NewReader(b))
			sc.Buffer(make([]byte, 64*1024), 4<<20)
			for sc.Scan() {
				var e Entry
				if json.Unmarshal(sc.Bytes(), &e) != nil {
					continue
				}
				if err := insert(tx, e); err != nil {
					return err
				}
			}
			return sc.Err()
		})
	}
	return m
}

type execer interface {
	Exec(query string, args ...any) (sql.Result, error)
}

func insert(x execer, e Entry) error {
	b, err := json.Marshal(e)
	if err != nil {
		return err
	}
	_, err = x.Exec(`INSERT INTO agent_memory(at,kind,finding_id,data) VALUES(?,?,?,?)`, e.At.UnixMilli(), e.Kind, e.FindingID, string(b))
	return err
}

// Path is where the memory lives, for messages.
func (m *Memory) Path() string {
	if m.db == nil {
		return m.path
	}
	return m.db.Path() + " (table agent_memory)"
}

// SetNow replaces the clock (tests).
func (m *Memory) SetNow(now func() time.Time) { m.now = now }

// Append adds entries. The database is readable by its owner only.
func (m *Memory) Append(es ...Entry) error {
	if len(es) == 0 {
		return nil
	}
	if m.err != nil {
		return m.err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	tx, err := m.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	for _, e := range es {
		if e.At.IsZero() {
			e.At = m.now()
		}
		if err := insert(tx, e); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// Load returns the entries within the retention, oldest first. An empty
// memory is not an error.
func (m *Memory) Load() ([]Entry, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.load()
}

func (m *Memory) load() ([]Entry, error) {
	if m.err != nil {
		return nil, m.err
	}
	cutoff := m.now().AddDate(0, 0, -m.days)
	rows, err := m.db.Query(`SELECT data FROM agent_memory WHERE at > ? ORDER BY id`, cutoff.UnixMilli())
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Entry
	for rows.Next() {
		var d string
		var e Entry
		if err := rows.Scan(&d); err != nil {
			return nil, err
		}
		if json.Unmarshal([]byte(d), &e) == nil {
			out = append(out, e)
		}
	}
	return out, rows.Err()
}

// Prune drops entries older than the retention.
func (m *Memory) Prune() error {
	if m.err != nil {
		return m.err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if _, err := m.db.Exec(`DELETE FROM agent_memory WHERE at <= ?`, m.now().AddDate(0, 0, -m.days).UnixMilli()); err != nil {
		return err
	}
	return sqlitespace.Reclaim(context.Background(), m.db.DB)
}

// TrimCode clears the code an entry holds (Code, Example, Fixed) for the
// findings in ids, keeping its verdict, reason, pattern and words. It is
// called when a finding's fix pull request merges: the code is then in the
// repository and the memory needs no copy. It returns how many entries
// changed; entries without code are left alone.
func (m *Memory) TrimCode(ids map[string]bool) (int, error) {
	if m.err != nil {
		return 0, m.err
	}
	if len(ids) == 0 {
		return 0, nil
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	rows, err := m.db.Query(`SELECT rowid, finding_id, data FROM agent_memory WHERE finding_id <> ''`)
	if err != nil {
		return 0, err
	}
	type upd struct {
		id   int64
		data string
	}
	var ups []upd
	for rows.Next() {
		var id int64
		var fid, data string
		if err := rows.Scan(&id, &fid, &data); err != nil {
			rows.Close()
			return 0, err
		}
		if !ids[fid] {
			continue
		}
		var e Entry
		if json.Unmarshal([]byte(data), &e) != nil || (e.Code == "" && e.Example == "" && e.Fixed == "") {
			continue
		}
		e.Code, e.Example, e.Fixed, e.CodeTrimmed = "", "", "", true
		b, err := json.Marshal(e)
		if err != nil {
			rows.Close()
			return 0, err
		}
		ups = append(ups, upd{id, string(b)})
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return 0, err
	}
	for _, u := range ups {
		if _, err := m.db.Exec(`UPDATE agent_memory SET data=? WHERE rowid=?`, u.data, u.id); err != nil {
			return 0, err
		}
	}
	return len(ups), nil
}

// Purge deletes the entries recorded before cutoff (every entry when cutoff
// is zero). With apply false it only counts them.
func (m *Memory) Purge(cutoff time.Time, apply bool) (int64, error) {
	if m.err != nil {
		return 0, m.err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	where, args := "", []any{}
	if !cutoff.IsZero() {
		where, args = ` WHERE at < ?`, []any{cutoff.UnixMilli()}
	}
	if !apply {
		var n int64
		err := m.db.QueryRow(`SELECT COUNT(*) FROM agent_memory`+where, args...).Scan(&n)
		return n, err
	}
	res, err := m.db.Exec(`DELETE FROM agent_memory`+where, args...)
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}

// Reset deletes the memory.
func (m *Memory) Reset() error {
	if m.err != nil {
		return m.err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	_, err := m.db.Exec(`DELETE FROM agent_memory`)
	return err
}

// Index is a loaded memory with lookups.
type Index struct {
	Entries []Entry
	byID    map[string][]int
	byCheck map[string][]int
}

// NewIndex indexes entries.
func NewIndex(es []Entry) *Index {
	ix := &Index{Entries: es, byID: map[string][]int{}, byCheck: map[string][]int{}}
	for i, e := range es {
		if e.FindingID != "" {
			ix.byID[e.FindingID] = append(ix.byID[e.FindingID], i)
		}
		if e.CheckID != "" {
			ix.byCheck[e.CheckID] = append(ix.byCheck[e.CheckID], i)
		}
	}
	return ix
}

// ForFinding returns the entries about one finding, oldest first.
func (ix *Index) ForFinding(id string) []Entry {
	if ix == nil {
		return nil
	}
	var out []Entry
	for _, i := range ix.byID[id] {
		out = append(out, ix.Entries[i])
	}
	return out
}

// LastVerdict returns the latest verdict on a finding.
func (ix *Index) LastVerdict(id string) (Entry, bool) {
	es := ix.ForFinding(id)
	for i := len(es) - 1; i >= 0; i-- {
		if es[i].Verdict != "" {
			return es[i], true
		}
	}
	return Entry{}, false
}

// CheckHistory returns up to n recent model reasons given on findings of a
// check, newest first, for use as examples in prompts.
func (ix *Index) CheckHistory(checkID string, n int) []string {
	if ix == nil {
		return nil
	}
	var out []string
	seen := map[string]bool{}
	idx := ix.byCheck[checkID]
	for k := len(idx) - 1; k >= 0 && len(out) < n; k-- {
		e := ix.Entries[idx[k]]
		if e.Verdict == "" || e.Reason == "" {
			continue
		}
		s := e.Verdict + ": " + e.Reason
		if !seen[s] {
			seen[s] = true
			out = append(out, s)
		}
	}
	return out
}

// Recent returns the n newest entries of the given kinds (all kinds when
// none are given), newest first.
func (ix *Index) Recent(n int, kinds ...string) []Entry {
	if ix == nil {
		return nil
	}
	want := map[string]bool{}
	for _, k := range kinds {
		want[k] = true
	}
	var out []Entry
	for i := len(ix.Entries) - 1; i >= 0 && len(out) < n; i-- {
		if len(want) == 0 || want[ix.Entries[i].Kind] {
			out = append(out, ix.Entries[i])
		}
	}
	return out
}

// Pattern is an AI-suggested pattern and how often it was seen.
type Pattern struct {
	Key      string   `json:"key"`
	Category string   `json:"category"`
	Title    string   `json:"title"`
	Count    int      `json:"count"`
	Repos    int      `json:"repos"`
	Accepted int      `json:"accepted"`
	Rejected int      `json:"rejected"`
	Examples []Entry  `json:"-"`
	Findings []string `json:"finding_ids,omitempty"`
}

// Reaction is an Accept or Reject on a finding (from reactions.jsonl or the
// engine's store).
type Reaction struct {
	FindingID string
	CheckID   string
	Reaction  string // accepted or rejected
	Reason    string
	At        time.Time
}

// Patterns groups suggestions by pattern, with the reactions they got,
// most-seen first.
func (ix *Index) Patterns(reactions []Reaction) []Pattern {
	if ix == nil {
		return nil
	}
	react := map[string]string{}
	for _, r := range reactions {
		react[r.FindingID] = r.Reaction
	}
	byKey := map[string]*Pattern{}
	repos := map[string]map[string]bool{}
	seenID := map[string]bool{}
	for _, e := range ix.Entries {
		if e.Kind != KindSuggestion || e.Pattern == "" {
			continue
		}
		p := byKey[e.Pattern]
		if p == nil {
			p = &Pattern{Key: e.Pattern, Category: e.Category, Title: e.Title}
			byKey[e.Pattern] = p
			repos[e.Pattern] = map[string]bool{}
		}
		if seenID[e.FindingID] {
			continue
		}
		seenID[e.FindingID] = true
		p.Count++
		repos[e.Pattern][e.Repo] = true
		p.Findings = append(p.Findings, e.FindingID)
		if len(p.Examples) < 5 {
			p.Examples = append(p.Examples, e)
		}
		switch react[e.FindingID] {
		case "accepted":
			p.Accepted++
		case "rejected":
			p.Rejected++
		}
	}
	var out []Pattern
	for k, p := range byKey {
		p.Repos = len(repos[k])
		out = append(out, *p)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Accepted != out[j].Accepted {
			return out[i].Accepted > out[j].Accepted
		}
		if out[i].Count != out[j].Count {
			return out[i].Count > out[j].Count
		}
		return out[i].Key < out[j].Key
	})
	return out
}

// Forget deletes what the memory holds about the findings in ids, and, when
// repo is set, the entries of that repository's scans that name no finding
// (patterns and examples), for a repository removed from the app. Entries
// from the running engine (mode "run") are kept: they belong to its sources.
func (m *Memory) Forget(ids map[string]bool, repo string) (int, error) {
	if m.err != nil {
		return 0, m.err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	rows, err := m.db.Query(`SELECT rowid, finding_id, data FROM agent_memory`)
	if err != nil {
		return 0, err
	}
	var drop []int64
	for rows.Next() {
		var id int64
		var fid, data string
		if err := rows.Scan(&id, &fid, &data); err != nil {
			rows.Close()
			return 0, err
		}
		if ids[fid] {
			drop = append(drop, id)
			continue
		}
		if repo == "" || fid != "" {
			continue
		}
		var e Entry
		if json.Unmarshal([]byte(data), &e) == nil && strings.EqualFold(e.Repo, repo) && e.Mode != "run" {
			drop = append(drop, id)
		}
	}
	rows.Close()
	for _, id := range drop {
		if _, err := m.db.Exec(`DELETE FROM agent_memory WHERE rowid=?`, id); err != nil {
			return 0, err
		}
	}
	return len(drop), nil
}
