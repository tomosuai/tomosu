// Copyright 2026 Tomosu AI Inc and the Tomosu contributors
// SPDX-License-Identifier: AGPL-3.0-only
// Additional terms under AGPL section 7 apply: see ADDITIONAL-TERMS.md.

package agentmem

import (
	"database/sql"
	"sort"
	"time"
)

// Days is the retention in days.
func (m *Memory) Days() int { return m.days }

// Size is the size of the remembered entries in bytes (0 when there are none).
func (m *Memory) Size() int64 {
	if m.err != nil {
		return 0
	}
	var n sql.NullInt64
	if m.db.QueryRow(`SELECT SUM(LENGTH(data)) FROM agent_memory`).Scan(&n) != nil {
		return 0
	}
	return n.Int64
}

// What each kind of entry is and why it is kept, for the Agent memory page
// and `memory stats`.
var Explained = []struct{ Kind, What, Why string }{
	{KindFinding, "The model's verdict on a rule finding (confirmed, doubtful, fix does not suit), its reason, the steps it took, and whether a drafted fix passed verification.",
		"So the same finding is not sent to the model again while the code is unchanged (verdicts are reused), and so past verdicts on a check can be shown to the model as examples."},
	{KindSuggestion, "An AI-suggested finding where no rule matched: the pattern, the flagged function with its imports, the model's words, and the verified fix if there was one.",
		"So repeated suggestions count as one pattern, are kept in shadow until they prove themselves, and can become candidate rules with `rules propose`."},
	{KindRun, "One model-assist run: the provider, how many requests and tokens, and what it confirmed, doubted, drafted and suggested.",
		"For the budget, the weekly digest and the dashboard's model charts."},
}

// Count is a named number.
type Count struct {
	Name  string `json:"name"`
	Count int    `json:"count"`
}

// Stats describe what the memory holds.
type Stats struct {
	Path        string         `json:"path"`
	Days        int            `json:"retention_days"`
	SizeBytes   int64          `json:"size_bytes"`
	Entries     int            `json:"entries"`
	Oldest      *time.Time     `json:"oldest,omitempty"`
	Newest      *time.Time     `json:"newest,omitempty"`
	ByKind      map[string]int `json:"by_kind"`
	Verdicts    map[string]int `json:"verdicts"`
	FixSources  map[string]int `json:"fix_sources"`
	DraftsOK    int            `json:"drafts_verified"`
	Suggestions struct {
		Patterns int `json:"patterns"`
		Shadow   int `json:"in_shadow"`
	} `json:"suggestions"`
	Runs      int     `json:"runs"`
	Requests  int     `json:"requests"`
	Tokens    int     `json:"tokens_estimate"`
	TopChecks []Count `json:"top_checks"`
	Repos     []Count `json:"repos"`
	// PerDay is entries per day over the last 30 days, oldest first.
	PerDay []Count `json:"per_day"`
}

// Summarize computes Stats for entries.
func Summarize(m *Memory, es []Entry, now time.Time) Stats {
	st := Stats{ByKind: map[string]int{}, Verdicts: map[string]int{}, FixSources: map[string]int{}}
	if m != nil {
		st.Path, st.Days, st.SizeBytes = m.Path(), m.Days(), m.Size()
	}
	checks, repos, patterns, days := map[string]int{}, map[string]int{}, map[string]bool{}, map[string]int{}
	for _, e := range es {
		st.Entries++
		st.ByKind[e.Kind]++
		at := e.At
		if st.Oldest == nil || at.Before(*st.Oldest) {
			st.Oldest = &at
		}
		if st.Newest == nil || at.After(*st.Newest) {
			st.Newest = &at
		}
		days[at.UTC().Format("2006-01-02")]++
		if e.Repo != "" {
			repos[e.Repo]++
		}
		switch e.Kind {
		case KindFinding:
			if e.Verdict != "" {
				st.Verdicts[e.Verdict]++
			}
			if e.CheckID != "" {
				checks[e.CheckID]++
			}
		case KindSuggestion:
			if e.Pattern != "" {
				patterns[e.Pattern] = true
			}
			if e.Shadow {
				st.Suggestions.Shadow++
			}
		case KindRun:
			st.Runs++
			if e.Run != nil {
				st.Requests += e.Run.Requests
				st.Tokens += e.Run.Tokens
			}
		}
		if e.FixSource != "" {
			st.FixSources[e.FixSource]++
		}
		if e.DraftOK {
			st.DraftsOK++
		}
	}
	st.Suggestions.Patterns = len(patterns)
	st.TopChecks = top(checks, 10)
	st.Repos = top(repos, 20)
	for i := 29; i >= 0; i-- {
		d := now.UTC().AddDate(0, 0, -i).Format("2006-01-02")
		st.PerDay = append(st.PerDay, Count{Name: d, Count: days[d]})
	}
	return st
}

func top(m map[string]int, n int) []Count {
	out := []Count{}
	for k, v := range m {
		out = append(out, Count{k, v})
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Count != out[j].Count {
			return out[i].Count > out[j].Count
		}
		return out[i].Name < out[j].Name
	})
	if len(out) > n {
		out = out[:n]
	}
	return out
}
