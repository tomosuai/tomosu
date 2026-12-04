// Copyright 2026 Tomosu AI Inc and the Tomosu contributors
// SPDX-License-Identifier: AGPL-3.0-only
// Additional terms under AGPL section 7 apply: see ADDITIONAL-TERMS.md.

package events

import (
	"sort"
	"time"
)

// Series is one named line or bar group, by day.
type Series struct {
	Name   string    `json:"name"`
	Values []float64 `json:"values"`
}

// Bar is one category or service with its open and fixed counts.
type Bar struct {
	Name  string `json:"name"`
	Open  int    `json:"open"`
	Fixed int    `json:"fixed"`
}

// Dashboard is everything the dashboard draws, computed from the log.
type Dashboard struct {
	Days     []string `json:"days"` // x axis, YYYY-MM-DD
	Headline struct {
		Open          int     `json:"open"`
		SeenInProd    int     `json:"seen_in_production"`
		Accepted      int     `json:"accepted"`
		Rejected      int     `json:"rejected"`
		AcceptRate    float64 `json:"accept_rate"`
		MedianTTFHrs  float64 `json:"median_time_to_fix_hours"`
		Scans         int     `json:"scans"`
		ModelRequests int     `json:"model_requests"`
	} `json:"headline"`
	FindingsByLabel []Series       `json:"findings_by_label"`
	ByCategory      []Bar          `json:"by_category"`
	ByService       []Bar          `json:"by_service"`
	ByRule          []Bar          `json:"by_rule"`     // by check id (the page shows rule names)
	BySeverity      map[string]int `json:"by_severity"` // open findings now
	// ByRoute is open findings by how each was produced: a rule with its
	// own fix, a fix the model drafted, guidance, a pattern the model
	// found, or a runtime signal.
	ByRoute       map[string]int `json:"by_route"`
	Reactions     []Series       `json:"reactions"` // accepted, rejected per day
	RejectReasons map[string]int `json:"reject_reasons"`
	KeptReverted  map[string]int `json:"kept_reverted"` // empty until the feedback tracker records them
	TimeToFix     map[string]int `json:"time_to_fix"`   // buckets
	FixSources    map[string]int `json:"fix_sources"`   // accepted fixes by source
	Signals       []Series       `json:"signals"`       // runtime signals firing per day
	Impact        map[string]int `json:"impact"`        // impact buckets, when measured
	ModelRequests []Series       `json:"model_requests"`
	ModelBudget   int            `json:"model_budget_per_run"`
	ModelTokens   int            `json:"model_tokens_estimate"`
	AgentOutcomes map[string]int `json:"agent_outcomes"`
	IndexPulls    []Series       `json:"index_pulls"`
	PullRequests  []Series       `json:"pull_requests"` // fix pull requests opened, merged, closed per day
	LastIndexPull *time.Time     `json:"last_index_pull,omitempty"`
	Recent        []Event        `json:"recent"`
}

// text reads a string from an event's data.
func text(m map[string]any, k string) string {
	s, _ := m[k].(string)
	return s
}

func num(m map[string]any, k string) int {
	switch v := m[k].(type) {
	case float64:
		return int(v)
	case int:
		return v
	}
	return 0
}

func counts(m map[string]any, k string) map[string]int {
	out := map[string]int{}
	if mm, ok := m[k].(map[string]any); ok {
		for kk, v := range mm {
			if f, ok := v.(float64); ok {
				out[kk] = int(f)
			}
		}
	}
	return out
}

// Build computes the dashboard for events between since and until.
func Build(es []Event, since, until time.Time) Dashboard {
	var d Dashboard
	day := func(t time.Time) string { return t.UTC().Format("2006-01-02") }
	for t := since.UTC().Truncate(24 * time.Hour); !t.After(until); t = t.Add(24 * time.Hour) {
		d.Days = append(d.Days, day(t))
	}
	idx := map[string]int{}
	for i, s := range d.Days {
		idx[s] = i
	}
	n := len(d.Days)
	series := map[string][]float64{}
	put := func(group, name string, at time.Time, v float64, max bool) {
		k := group + "|" + name
		if series[k] == nil {
			series[k] = make([]float64, n)
		}
		i, ok := idx[day(at)]
		if !ok {
			return
		}
		if max {
			if v > series[k][i] {
				series[k][i] = v
			}
		} else {
			series[k][i] += v
		}
	}
	d.RejectReasons, d.KeptReverted, d.TimeToFix = map[string]int{}, map[string]int{}, map[string]int{}
	d.FixSources, d.Impact, d.AgentOutcomes = map[string]int{}, map[string]int{}, map[string]int{}
	fixedCat, fixedSvc, fixedRule := map[string]int{}, map[string]int{}, map[string]int{}
	var lastSnap = map[string]Event{} // latest findings snapshot per repo
	var ttf []float64
	for _, e := range es {
		switch e.Kind {
		case KindScan, KindFindings:
			for label, c := range counts(e.Data, "by_label") {
				put("label", label, e.At, float64(c), true)
			}
			key := e.Repo + "|" + e.Kind
			if p, ok := lastSnap[key]; !ok || !e.At.Before(p.At) {
				lastSnap[key] = e
			}
			if e.Kind == KindScan {
				d.Headline.Scans++
			}
		case KindReaction:
			put("reaction", e.Label, e.At, 1, false)
			switch e.Label {
			case "accepted":
				d.Headline.Accepted++
				fixedCat[e.Category]++
				if e.CheckID != "" {
					fixedRule[e.CheckID]++
				}
				if e.Service != "" {
					fixedSvc[e.Service]++
				}
				if src, _ := e.Data["fix_source"].(string); src != "" {
					d.FixSources[src]++
				}
				if h, ok := e.Data["time_to_fix_hours"].(float64); ok {
					ttf = append(ttf, h)
					d.TimeToFix[ttfBucket(h)]++
				}
			case "rejected":
				d.Headline.Rejected++
				if e.Detail != "" {
					d.RejectReasons[e.Detail]++
				}
			case "kept", "reverted":
				d.KeptReverted[e.Label]++
			}
			if b, _ := e.Data["impact"].(string); b != "" {
				d.Impact[b]++
			}
		case KindSignals:
			put("signals", "firing", e.At, float64(e.Count), true)
		case KindModelRun:
			put("model", "requests", e.At, float64(num(e.Data, "requests")), false)
			d.ModelTokens += num(e.Data, "tokens_estimate")
			d.Headline.ModelRequests += num(e.Data, "requests")
			if b := num(e.Data, "request_budget"); b > d.ModelBudget {
				d.ModelBudget = b
			}
			for _, k := range []string{"confirmed", "doubted", "fixes_drafted", "drafts_failed", "new_patterns", "shadow", "ungrounded"} {
				d.AgentOutcomes[k] += num(e.Data, k)
			}
		case KindFixPR:
			put("pr", e.Label, e.At, 1, false)
		case KindIndexPull:
			// Indexes reach the engine two ways: pulled from a bucket, or
			// loaded from the data folder. The chart shows both, named, so
			// an install with no bucket is not left with an empty frame.
			series := "downloaded"
			if text(e.Data, "how") == "loaded" {
				series = "loaded"
			}
			put("index", series, e.At, float64(e.Count), series == "loaded")
			at := e.At
			if d.LastIndexPull == nil || at.After(*d.LastIndexPull) {
				d.LastIndexPull = &at
			}
		}
	}
	collect := func(group string, order ...string) []Series {
		var out []Series
		seen := map[string]bool{}
		for _, name := range order {
			if v, ok := series[group+"|"+name]; ok {
				out = append(out, Series{Name: name, Values: v})
				seen[name] = true
			}
		}
		var rest []string
		for k := range series {
			if g, name, _ := cut(k); g == group && !seen[name] {
				rest = append(rest, name)
			}
		}
		sort.Strings(rest)
		for _, name := range rest {
			out = append(out, Series{Name: name, Values: series[group+"|"+name]})
		}
		return out
	}
	d.FindingsByLabel = collect("label", "Pre-merge + Runtime", "Runtime", "Pre-merge review")
	d.Reactions = collect("reaction", "accepted", "rejected")
	d.Signals = collect("signals")
	d.ModelRequests = collect("model", "requests")
	d.IndexPulls = collect("index")
	d.PullRequests = collect("pr", "opened", "merged", "closed")
	// Open findings now: the latest snapshot per repository (the running
	// engine's when present, else the latest scan).
	openCat, openSvc, openRule := map[string]int{}, map[string]int{}, map[string]int{}
	d.BySeverity, d.ByRoute = map[string]int{}, map[string]int{}
	repos := map[string]Event{}
	for k, e := range lastSnap {
		repo, kind, _ := cut(k)
		if p, ok := repos[repo]; !ok || (kind == KindFindings && p.Kind != KindFindings) || (kind == p.Kind && e.At.After(p.At)) {
			repos[repo] = e
		}
	}
	for _, e := range repos {
		d.Headline.Open += e.Count
		d.Headline.SeenInProd += counts(e.Data, "by_label")["Pre-merge + Runtime"]
		for c, v := range counts(e.Data, "by_category") {
			openCat[c] += v
		}
		for s, v := range counts(e.Data, "by_service") {
			openSvc[s] += v
		}
		for c, v := range counts(e.Data, "by_check") {
			openRule[c] += v
		}
		for c, v := range counts(e.Data, "by_severity") {
			d.BySeverity[c] += v
		}
		for c, v := range counts(e.Data, "by_route") {
			d.ByRoute[c] += v
		}
	}
	d.ByCategory = bars(openCat, fixedCat)
	d.ByService = bars(openSvc, fixedSvc)
	d.ByRule = bars(openRule, fixedRule)
	if t := d.Headline.Accepted + d.Headline.Rejected; t > 0 {
		d.Headline.AcceptRate = float64(d.Headline.Accepted) / float64(t)
	}
	if len(ttf) > 0 {
		sort.Float64s(ttf)
		d.Headline.MedianTTFHrs = ttf[len(ttf)/2]
	}
	return d
}

func cut(k string) (string, string, bool) {
	for i := 0; i < len(k); i++ {
		if k[i] == '|' {
			return k[:i], k[i+1:], true
		}
	}
	return k, "", false
}

func bars(open, fixed map[string]int) []Bar {
	names := map[string]bool{}
	for k := range open {
		names[k] = true
	}
	for k := range fixed {
		names[k] = true
	}
	var out []Bar
	for k := range names {
		if k == "" {
			continue
		}
		out = append(out, Bar{Name: k, Open: open[k], Fixed: fixed[k]})
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Open+out[i].Fixed != out[j].Open+out[j].Fixed {
			return out[i].Open+out[i].Fixed > out[j].Open+out[j].Fixed
		}
		return out[i].Name < out[j].Name
	})
	if len(out) > 12 {
		out = out[:12]
	}
	return out
}

func ttfBucket(h float64) string {
	switch {
	case h < 1:
		return "under 1h"
	case h < 24:
		return "1–24h"
	case h < 24*7:
		return "1–7 days"
	}
	return "over 7 days"
}

// Snapshot builds the Data of a findings or scan event from counts.
func Snapshot(byLabel, byCategory, byService map[string]int) map[string]any {
	return map[string]any{"by_label": byLabel, "by_category": byCategory, "by_service": byService}
}
