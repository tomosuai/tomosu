// Copyright 2026 Tomosu AI Inc and the Tomosu contributors
// SPDX-License-Identifier: AGPL-3.0-only
// Additional terms under AGPL section 7 apply: see ADDITIONAL-TERMS.md.

package ui

import (
	"sort"
	"time"

	"github.com/tomosuai/tomosu/engine/cloudclient"
	"github.com/tomosuai/tomosu/engine/pri"
)

// PRI charts: the Dashboard's second row shows the PRI
// over time, service PRI trends, the PRI now per repository and service,
// and what the score is made of; the PRI page shows its target's score and
// indices over time. They are drawn from the engine's own history of the
// scores Tomosu cloud returned (cloudclient.Store.AppendHistory).

// priTargeter lists the scored targets with their history (*cloudclient.Link).
type priTargeter interface {
	Targets() []cloudclient.Target
}

type priSeries struct {
	Name   string     `json:"name"`
	Values []*float64 `json:"values"`
}

type priNow struct {
	Name string `json:"name"`
	PRI  int    `json:"value"`
}

// priCharts is the data of the PRI charts on one page.
type priCharts struct {
	Signed   bool               `json:"-"`
	Days     []string           `json:"days"`
	Time     []priSeries        `json:"time"`
	Services []priSeries        `json:"services"`
	Now      []priNow           `json:"now"`
	Indices  map[string]float64 `json:"indices"`
	// IndexTime is each index over time (the PRI page, one target).
	IndexTime []priSeries `json:"index_time,omitempty"`
}

func (s *server) priTargets() []cloudclient.Target {
	if t, ok := s.cfg.PRI.(priTargeter); ok && s.cfg.PRI != nil {
		return t.Targets()
	}
	return nil
}

// days lists the days from since to until, as 2006-01-02.
func dayList(since, until time.Time) []string {
	var out []string
	for d := since.UTC().Truncate(24 * time.Hour); !d.After(until.UTC()); d = d.AddDate(0, 0, 1) {
		out = append(out, d.Format("2006-01-02"))
	}
	return out
}

// daily is a value per day: the last point of each day, carried forward;
// nil before the first point.
func daily(days []string, pts []cloudclient.HistoryPoint, val func(cloudclient.HistoryPoint) (float64, bool)) []*float64 {
	out := make([]*float64, len(days))
	j := 0
	var cur *float64
	for i, d := range days {
		end, _ := time.Parse("2006-01-02", d)
		end = end.Add(24 * time.Hour)
		for j < len(pts) && pts[j].At.Before(end) {
			if v, ok := val(pts[j]); ok {
				vv := v
				cur = &vv
			}
			j++
		}
		out[i] = cur
	}
	return out
}

func priOf(p cloudclient.HistoryPoint) (float64, bool) { return float64(p.PRI), true }

// hasAny says a series has at least one value.
func hasAny(v []*float64) bool {
	for _, x := range v {
		if x != nil {
			return true
		}
	}
	return false
}

// dashPRICharts builds the Dashboard's PRI charts for a period, narrowed to
// one repository or service when the filters say so.
func (s *server) dashPRICharts(since, until time.Time, repo, service string) *priCharts {
	v := s.priView()
	pc := &priCharts{Signed: v != nil && v.signed, Indices: map[string]float64{}}
	if !pc.Signed {
		return pc
	}
	ts := s.priTargets()
	pc.Days = dayList(since, until)
	var repos, svcs []cloudclient.Target
	for _, t := range ts {
		switch t.Kind {
		case pri.KindRepo:
			if repo == "" || t.Name == repo {
				repos = append(repos, t)
			}
		case pri.KindService:
			if service == "" || t.Name == service || hasSuffixName(t.Name, service) {
				svcs = append(svcs, t)
			}
		}
	}
	// Lowest score first: what needs attention leads.
	sort.SliceStable(repos, func(i, j int) bool { return repos[i].Score.PRI < repos[j].Score.PRI })
	sort.SliceStable(svcs, func(i, j int) bool { return svcs[i].Score.PRI < svcs[j].Score.PRI })
	if len(repos) > 1 {
		// The average of every repository, then the two lowest.
		avg := make([]*float64, len(pc.Days))
		for i := range pc.Days {
			sum, n := 0.0, 0
			for _, t := range repos {
				if x := daily(pc.Days, t.History, priOf)[i]; x != nil {
					sum += *x
					n++
				}
			}
			if n > 0 {
				a := sum / float64(n)
				avg[i] = &a
			}
		}
		if hasAny(avg) {
			pc.Time = append(pc.Time, priSeries{Name: "All repositories", Values: avg})
		}
	}
	for i, t := range repos {
		if i >= 2 && len(repos) > 1 || i >= 3 {
			break
		}
		if vals := daily(pc.Days, t.History, priOf); hasAny(vals) {
			pc.Time = append(pc.Time, priSeries{Name: t.Name, Values: vals})
		}
	}
	for i, t := range svcs {
		if i >= 3 {
			break
		}
		if vals := daily(pc.Days, t.History, priOf); hasAny(vals) {
			pc.Services = append(pc.Services, priSeries{Name: t.Name, Values: vals})
		}
	}
	all := append(append([]cloudclient.Target{}, repos...), svcs...)
	sums, ns := map[string]float64{}, map[string]int{}
	for _, t := range all {
		pc.Now = append(pc.Now, priNow{Name: t.Name, PRI: t.Score.PRI})
		for k, x := range t.Score.Indices {
			if x.HasData {
				sums[k] += x.Value
				ns[k]++
			}
		}
	}
	for _, n := range priIndexNames {
		if ns[n.Key] > 0 {
			pc.Indices[n.Name] = float64(int(sums[n.Key]/float64(ns[n.Key])*10+0.5)) / 10
		}
	}
	return pc
}

func hasSuffixName(full, short string) bool {
	return len(full) > len(short) && full[len(full)-len(short)-1:] == "/"+short || len(full) > len(short)+2 && full[len(full)-len(short)-3:] == " / "+short
}

// targetPRICharts is one target's score and indices over its whole history
// (the PRI page).
func (s *server) targetPRICharts(kind, name string) *priCharts {
	k := pri.KindService
	if kind == "repository" {
		k = pri.KindRepo
	}
	for _, t := range s.priTargets() {
		if t.Kind != k || t.Name != name || len(t.History) == 0 {
			continue
		}
		since := t.History[0].At
		if until := time.Now(); until.Sub(since) < 6*24*time.Hour {
			since = until.AddDate(0, 0, -6)
		}
		pc := &priCharts{Signed: true, Days: dayList(since, time.Now())}
		pc.Time = []priSeries{{Name: "PRI", Values: daily(pc.Days, t.History, priOf)}}
		for _, n := range priIndexNames {
			key := n.Key
			vals := daily(pc.Days, t.History, func(p cloudclient.HistoryPoint) (float64, bool) {
				v, ok := p.Indices[key]
				return v, ok
			})
			if hasAny(vals) {
				pc.IndexTime = append(pc.IndexTime, priSeries{Name: n.Name, Values: vals})
			}
		}
		return pc
	}
	return nil
}
