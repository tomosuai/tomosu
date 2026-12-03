// Copyright 2026 Tomosu AI Inc and the Tomosu contributors
// SPDX-License-Identifier: AGPL-3.0-only
// Additional terms under AGPL section 7 apply: see ADDITIONAL-TERMS.md.

// Package outcome follows each accepted fix after its pull request opens:
// merged, present in later code, reverted, deployed, and kept. It is phase 1
// of fix safety and free: everything here is
// worked out on the customer's side from what the engine already has, the
// fix pull request records, the code indexes CI publishes (with the fix
// markers in them) and the services production reports.
//
// The paid steps that follow (watching production after the deploy, acting
// on a regression, following the pull request's checks) come from Tomosu
// cloud and are shown as locked until then.
package outcome

import (
	"database/sql"
	"encoding/json"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/tomosuai/tomosu/engine/fixpr"
	"github.com/tomosuai/tomosu/engine/state"
)

// Stages, in the order a fix moves through them.
const (
	StageOpen     = "open"     // pull request open
	StageClosed   = "closed"   // closed without merging
	StageMerged   = "merged"   // merged, not yet seen in a later index
	StagePresent  = "present"  // in the code at a later commit
	StageDeployed = "deployed" // a running service runs code that contains it
	StageKept     = "kept"     // still present KeptAfter after the merge
	StageReverted = "reverted" // gone from a later commit
)

// KeptAfter is how long a merged fix must stay in the code to count as kept
// (14 days by default).
const KeptAfter = 14 * 24 * time.Hour

// Timeline is one fix's way from its pull request to production.
type Timeline struct {
	FindingID string `json:"finding_id"`
	CheckID   string `json:"check_id"`
	Repo      string `json:"repo"`
	Host      string `json:"host,omitempty"`
	File      string `json:"file,omitempty"`
	Number    int    `json:"pr_number,omitempty"`
	URL       string `json:"pr_url,omitempty"`
	Base      string `json:"base,omitempty"`
	Stage     string `json:"stage"`

	OpenedAt time.Time  `json:"opened_at"`
	MergedAt *time.Time `json:"merged_at,omitempty"`
	ClosedAt *time.Time `json:"closed_at,omitempty"`
	// PresentAt is when an index after the merge first contained the fix,
	// PresentCommit that index's commit.
	PresentAt     *time.Time `json:"present_at,omitempty"`
	PresentCommit string     `json:"present_commit,omitempty"`
	// RevertedAt is when a later index no longer contained it.
	RevertedAt     *time.Time `json:"reverted_at,omitempty"`
	RevertedCommit string     `json:"reverted_commit,omitempty"`
	// DeployedAt is when a running service was first seen on code with the
	// fix; Services are the services running it.
	DeployedAt *time.Time `json:"deployed_at,omitempty"`
	Services   []string   `json:"services,omitempty"`
	KeptAt     *time.Time `json:"kept_at,omitempty"`
	// Note says what the timeline is waiting for, in words.
	Note string `json:"note,omitempty"`
}

// Index is one code index, as the tracker needs it.
type Index struct {
	Repo   string
	Commit string
	At     time.Time
	// Markers maps a file path to the checks whose fixes are marked in it.
	Markers map[string][]string
}

func (ix Index) has(file, check string) bool {
	for _, c := range ix.Markers[file] {
		if c == check {
			return true
		}
	}
	return false
}

// Running is a service production reports, with the code it runs.
type Running struct {
	Service string // "prod / shop-api"
	Repo    string
	Commit  string
}

// Sources is where the tracker reads from. Every function may be nil.
type Sources struct {
	PRs     func() ([]fixpr.Record, error)
	File    func(findingID string) string
	Indexes func() []Index
	Running func() []Running
}

// Tracker keeps the first-seen times (deployed, present, reverted) that
// cannot be read back later, in the engine's state database (table
// fix_outcomes). An outcomes.json from an older version is imported once.
type Tracker struct {
	db  *state.DB
	src Sources
	now func() time.Time

	mu   sync.Mutex
	seen map[string]*seen
}

// seen is what was observed for one fix and must be remembered.
type seen struct {
	PresentAt      *time.Time `json:"present_at,omitempty"`
	PresentCommit  string     `json:"present_commit,omitempty"`
	RevertedAt     *time.Time `json:"reverted_at,omitempty"`
	RevertedCommit string     `json:"reverted_commit,omitempty"`
	DeployedAt     *time.Time `json:"deployed_at,omitempty"`
	KeptAt         *time.Time `json:"kept_at,omitempty"`
}

// Open opens the tracker in dataDir.
func Open(dataDir string, src Sources) *Tracker {
	t := &Tracker{src: src, now: time.Now, seen: map[string]*seen{}}
	db, err := state.Open(dataDir)
	if err != nil {
		return t // nothing is remembered across restarts; timelines still work
	}
	t.db = db
	_ = db.Import("fix_outcomes", filepath.Join(dataDir, "outcomes.json"), func(tx *sql.Tx, b []byte) error {
		var m map[string]*seen
		if err := json.Unmarshal(b, &m); err != nil {
			return err
		}
		for id, sn := range m {
			d, _ := json.Marshal(sn)
			if _, err := tx.Exec(`INSERT INTO fix_outcomes(fix_id,data) VALUES(?,?)`, id, string(d)); err != nil {
				return err
			}
		}
		return nil
	})
	if rows, err := db.Query(`SELECT fix_id, data FROM fix_outcomes`); err == nil {
		defer rows.Close()
		for rows.Next() {
			var id, d string
			var sn seen
			if rows.Scan(&id, &d) == nil && json.Unmarshal([]byte(d), &sn) == nil {
				t.seen[id] = &sn
			}
		}
	}
	return t
}

func (t *Tracker) save() {
	if t.db == nil {
		return
	}
	tx, err := t.db.Begin()
	if err != nil {
		return
	}
	for id, sn := range t.seen {
		d, err := json.Marshal(sn)
		if err != nil {
			continue
		}
		if _, err := tx.Exec(`INSERT INTO fix_outcomes(fix_id,data) VALUES(?,?) ON CONFLICT(fix_id) DO UPDATE SET data=excluded.data`, id, string(d)); err != nil {
			tx.Rollback()
			return
		}
	}
	_ = tx.Commit()
}

// All works out every fix's timeline now, newest pull request first.
func (t *Tracker) All() []Timeline {
	if t == nil || t.src.PRs == nil {
		return nil
	}
	recs, err := t.src.PRs()
	if err != nil {
		return nil
	}
	var idx []Index
	if t.src.Indexes != nil {
		idx = t.src.Indexes()
	}
	var run []Running
	if t.src.Running != nil {
		run = t.src.Running()
	}
	now := t.now()
	t.mu.Lock()
	defer t.mu.Unlock()
	changed := false
	out := make([]Timeline, 0, len(recs))
	for _, r := range recs {
		file := ""
		if t.src.File != nil {
			file = t.src.File(r.FindingID)
		}
		sn := t.seen[r.FindingID]
		if sn == nil {
			sn = &seen{}
		}
		before := *sn
		tl := compute(r, file, idx, run, sn, now)
		if *sn != before {
			t.seen[r.FindingID] = sn
			changed = true
		}
		out = append(out, tl)
	}
	if changed {
		t.save()
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].OpenedAt.After(out[j].OpenedAt) })
	return out
}

// Get is one finding's timeline, or nil when no fix pull request was
// opened for it.
func (t *Tracker) Get(findingID string) *Timeline {
	for _, tl := range t.All() {
		if tl.FindingID == findingID {
			return &tl
		}
	}
	return nil
}

func sameRepo(a, b string) bool {
	return strings.EqualFold(strings.Trim(a, "/"), strings.Trim(b, "/"))
}

func sameCommit(a, b string) bool {
	return a != "" && b != "" && (strings.HasPrefix(a, b) || strings.HasPrefix(b, a))
}

func tp(t time.Time) *time.Time { return &t }

// compute is one fix's timeline from what is known now. It updates sn with
// anything seen for the first time.
func compute(r fixpr.Record, file string, idx []Index, run []Running, sn *seen, now time.Time) Timeline {
	tl := Timeline{FindingID: r.FindingID, CheckID: r.CheckID, Repo: r.Repo, Host: r.Host, File: file, Number: r.Number, URL: r.URL,
		Base: r.Base, OpenedAt: r.OpenedAt, MergedAt: r.MergedAt, ClosedAt: r.ClosedAt, Stage: StageOpen}
	switch r.State {
	case fixpr.StateClosed:
		tl.Stage, tl.Note = StageClosed, "closed without merging"
		return tl
	case fixpr.StateMerged:
	default:
		tl.Note = "waiting for the repository's checks and reviews, then it merges itself"
		return tl
	}
	tl.Stage = StageMerged
	merged := r.OpenedAt
	if r.MergedAt != nil {
		merged = *r.MergedAt
	}

	// The repository's indexes delivered after the merge, oldest first.
	var after []Index
	for _, ix := range idx {
		if sameRepo(ix.Repo, r.Repo) && !ix.At.Before(merged) {
			after = append(after, ix)
		}
	}
	sort.Slice(after, func(i, j int) bool { return after[i].At.Before(after[j].At) })
	if file == "" {
		tl.Note = "merged; the fixed file is not known, so later code is not checked"
	} else if len(after) == 0 {
		tl.Note = "merged; waiting for a code index of a later commit (built by CI on every merge)"
	}
	if file != "" {
		var with *Index
		for i := range after {
			if after[i].has(file, r.CheckID) {
				if sn.PresentAt == nil {
					sn.PresentAt, sn.PresentCommit = tp(after[i].At), after[i].Commit
				}
				with = &after[i]
				continue
			}
			if with != nil && sn.RevertedAt == nil {
				// It was there, and a newer index no longer has it.
				sn.RevertedAt, sn.RevertedCommit = tp(after[i].At), after[i].Commit
			}
		}
		if len(after) > 0 && sn.PresentAt == nil {
			tl.Note = "merged; later code does not show the fix's marker yet"
		}
	}
	tl.PresentAt, tl.PresentCommit = sn.PresentAt, sn.PresentCommit
	tl.RevertedAt, tl.RevertedCommit = sn.RevertedAt, sn.RevertedCommit
	if sn.RevertedAt != nil {
		tl.Stage, tl.Note = StageReverted, "removed from the code at a later commit"
		return tl
	}
	if sn.PresentAt == nil {
		return tl
	}
	tl.Stage, tl.Note = StagePresent, "in the code; waiting for a service to run it"

	// Deployed: a running service's code index contains the fix.
	withFix := map[string]bool{}
	for _, ix := range idx {
		if sameRepo(ix.Repo, r.Repo) && ix.has(file, r.CheckID) {
			withFix[ix.Commit] = true
		}
	}
	for _, rs := range run {
		if !sameRepo(rs.Repo, r.Repo) {
			continue
		}
		for c := range withFix {
			if sameCommit(c, rs.Commit) {
				tl.Services = append(tl.Services, rs.Service)
				break
			}
		}
	}
	sort.Strings(tl.Services)
	if len(tl.Services) > 0 && sn.DeployedAt == nil {
		sn.DeployedAt = tp(now)
	}
	tl.DeployedAt = sn.DeployedAt
	if tl.DeployedAt != nil {
		tl.Stage, tl.Note = StageDeployed, "running in production"
		if len(tl.Services) == 0 {
			tl.Note = "was running in production; no service reports it right now"
		}
	}
	if now.Sub(merged) >= KeptAfter {
		if sn.KeptAt == nil {
			sn.KeptAt = tp(now)
		}
		tl.KeptAt = sn.KeptAt
		tl.Stage, tl.Note = StageKept, "kept: still in the code 14 days after the merge"
	}
	return tl
}

// Counts is how many fixes are at each stage.
type Counts struct {
	Open     int `json:"open"`
	Merged   int `json:"merged"`
	Present  int `json:"present"`
	Deployed int `json:"deployed"`
	Kept     int `json:"kept"`
	Reverted int `json:"reverted"`
	Closed   int `json:"closed"`
}

// Count counts timelines by stage.
func Count(ts []Timeline) Counts {
	var c Counts
	for _, t := range ts {
		switch t.Stage {
		case StageOpen:
			c.Open++
		case StageMerged:
			c.Merged++
		case StagePresent:
			c.Present++
		case StageDeployed:
			c.Deployed++
		case StageKept:
			c.Kept++
		case StageReverted:
			c.Reverted++
		case StageClosed:
			c.Closed++
		}
	}
	return c
}

// InFlight is the number of fixes still on their way (not kept, reverted
// or closed).
func (c Counts) InFlight() int { return c.Open + c.Merged + c.Present + c.Deployed }
