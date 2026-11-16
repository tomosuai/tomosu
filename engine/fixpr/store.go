package fixpr

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"sync"
	"time"

	"github.com/tomosuai/tomosu/engine/ghapp"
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

// Store keeps fix pull requests in the data folder (github/fix-prs.json).
type Store struct {
	path string
	mu   sync.Mutex
}

// OpenStore returns the store for dataDir.
func OpenStore(dataDir string) *Store {
	return &Store{path: filepath.Join(dataDir, "github", "fix-prs.json")}
}

func (s *Store) load() ([]Record, error) {
	b, err := os.ReadFile(s.path)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var rs []Record
	return rs, json.Unmarshal(b, &rs)
}

func (s *Store) save(rs []Record) error {
	if err := os.MkdirAll(filepath.Dir(s.path), 0o700); err != nil {
		return err
	}
	b, err := json.MarshalIndent(rs, "", "  ")
	if err != nil {
		return err
	}
	tmp := s.path + ".tmp"
	if err := os.WriteFile(tmp, b, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, s.path)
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
	s.mu.Lock()
	defer s.mu.Unlock()
	rs, err := s.load()
	if err != nil {
		return false, err
	}
	r.Note, r.Existing = "", false
	for i := range rs {
		if rs[i].Repo == r.Repo && rs[i].Number == r.Number && (rs[i].FindingID == r.FindingID || rs[i].FindingID == "" || r.FindingID == "") {
			if r.OpenedAt.IsZero() || rs[i].OpenedAt.Before(r.OpenedAt) {
				r.OpenedAt = rs[i].OpenedAt
			}
			rs[i] = r
			return false, s.save(rs)
		}
	}
	return true, s.save(append(rs, r))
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
