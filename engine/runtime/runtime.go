// Copyright 2026 Tomosu AI Inc and the Tomosu contributors
// SPDX-License-Identifier: AGPL-3.0-only
// Additional terms under AGPL section 7 apply: see ADDITIONAL-TERMS.md.

// Package runtime evaluates runtime signals over rolling windows of
// production data and turns firings into findings labeled "Runtime".
//
// Every interval it computes facts per subject (an endpoint, the calls one
// endpoint makes to one dependency, a log message, a service, a metric) for
// the recent window and the baseline before it, runs every active runtime
// check whose target matches, and keeps one finding per (check, subject).
// A finding is active while its check keeps matching and resolves after a
// few evaluations without a match. Each finding is traced to code through
// the context graph's links and carries its evidence and link confidence.
// Evaluation is asynchronous: it may lag ingest but never slows it.
package runtime

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/tomosuai/tomosu/engine/correlate"
	"github.com/tomosuai/tomosu/engine/finding"
	"github.com/tomosuai/tomosu/engine/graph"
	"github.com/tomosuai/tomosu/engine/rules"
)

// Rules supplies the current checks; it may change between ticks (bundle
// updates, kill switch) without a restart.
type Rules interface {
	Current() (checks []*rules.Check, version string)
}

// Config tunes evaluation.
type Config struct {
	Interval     time.Duration // how often to evaluate
	Recent       time.Duration // the window judged
	Baseline     time.Duration // the window before it, for comparison
	Long         time.Duration // trend window for metrics
	ResolveAfter int           // evaluations without a match before a finding resolves
	// Unlinked says why a service running a version has no code to tie a
	// signal to (which index is missing), for findings that stay unlinked.
	// Optional.
	Unlinked func(service, version string) string
}

// DefaultConfig returns defaults.
func DefaultConfig() Config {
	return Config{Interval: time.Minute, Recent: 5 * time.Minute, Baseline: time.Hour, Long: 30 * time.Minute, ResolveAfter: 3}
}

// Stats describe the last evaluation.
type Stats struct {
	LastRun   time.Time      `json:"last_run,omitempty"`
	Took      string         `json:"took,omitempty"`
	Checks    int            `json:"checks"`
	Subjects  int            `json:"subjects"`
	Active    int            `json:"active_findings"`
	Fired     int            `json:"fired_this_run"`
	Resolved  int            `json:"resolved_this_run"`
	Shadow    map[string]int `json:"shadow_matches,omitempty"`
	Errors    map[string]int `json:"check_errors,omitempty"`
	LastError string         `json:"last_error,omitempty"`
}

// Evaluator evaluates runtime signals.
type Evaluator struct {
	st    *graph.Store
	ev    *rules.Evaluator
	rules Rules
	cfg   Config
	now   func() time.Time

	mu    sync.Mutex
	stats Stats
}

// New returns an Evaluator.
func New(st *graph.Store, ev *rules.Evaluator, r Rules, cfg Config) *Evaluator {
	d := DefaultConfig()
	if cfg.Interval <= 0 {
		cfg.Interval = d.Interval
	}
	if cfg.Recent <= 0 {
		cfg.Recent = d.Recent
	}
	if cfg.Baseline <= 0 {
		cfg.Baseline = d.Baseline
	}
	if cfg.Long <= 0 {
		cfg.Long = d.Long
	}
	if cfg.ResolveAfter <= 0 {
		cfg.ResolveAfter = d.ResolveAfter
	}
	return &Evaluator{st: st, ev: ev, rules: r, cfg: cfg, now: time.Now}
}

// Stats returns the last evaluation's stats.
func (e *Evaluator) Stats() Stats {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.stats
}

// Applicable splits runtime checks into reported and shadow ones.
func Applicable(checks []*rules.Check) (report, shadow []*rules.Check) {
	for _, c := range checks {
		if c.Kind != rules.KindRuntime || !c.Implemented() {
			continue
		}
		switch c.Status {
		case rules.StatusActive, rules.StatusTrusted:
			report = append(report, c)
		case rules.StatusShadow:
			shadow = append(shadow, c)
		}
	}
	return report, shadow
}

type stateKey struct{ check, subject string }

// Tick runs one evaluation.
func (e *Evaluator) Tick(ctx context.Context) error {
	start := time.Now()
	now := e.now().UTC()
	checks, version := e.rules.Current()
	report, shadow := Applicable(checks)
	win := graph.Window{Now: now, Recent: e.cfg.Recent, Baseline: e.cfg.Baseline, Long: e.cfg.Long}
	st := Stats{LastRun: now, Checks: len(report), Shadow: map[string]int{}, Errors: map[string]int{}}

	subjects := map[string][]graph.Subject{}
	load := func(target string) ([]graph.Subject, error) {
		if s, ok := subjects[target]; ok {
			return s, nil
		}
		s, err := e.st.Subjects(target, win)
		if err != nil {
			return nil, err
		}
		subjects[target] = s
		st.Subjects += len(s)
		return s, nil
	}
	matched := map[stateKey]bool{}
	evaluated := map[string]bool{}
	var firstErr error
	for _, group := range []struct {
		checks []*rules.Check
		shadow bool
	}{{report, false}, {shadow, true}} {
		for _, c := range group.checks {
			subs, err := load(c.Detect.Target)
			if err != nil {
				st.Errors[c.ID]++
				if firstErr == nil {
					firstErr = err
				}
				continue
			}
			if !group.shadow {
				evaluated[c.ID] = true
			}
			// One time budget per check per evaluation.
			cctx, cancel := context.WithTimeout(ctx, rules.DefaultLimits.Timeout*time.Duration(1+len(subs)/20))
			for i := range subs {
				s := &subs[i]
				m, err := e.ev.Eval(cctx, c, rules.Facts{Runtime: s.Facts, Code: map[string]any{
					"service": s.Service.Name, "env": s.Service.Env, "cluster": s.Service.Cluster, "versions": anyList(s.Versions)}})
				if err != nil {
					if !errors.Is(err, rules.ErrNotImplemented) {
						st.Errors[c.ID]++
					}
					continue
				}
				if !m.Matched {
					continue
				}
				if group.shadow {
					st.Shadow[c.ID]++
					continue
				}
				matched[stateKey{c.ID, s.Key}] = true
				if err := e.fire(c, s, win, version, now); err != nil && firstErr == nil {
					firstErr = err
				}
				st.Fired++
			}
			cancel()
		}
	}
	resolved, active, err := e.settle(matched, evaluated, now)
	if err != nil && firstErr == nil {
		firstErr = err
	}
	st.Resolved, st.Active = resolved, active
	st.Took = time.Since(start).Round(time.Millisecond).String()
	if firstErr != nil {
		st.LastError = firstErr.Error()
	}
	if len(st.Shadow) == 0 {
		st.Shadow = nil
	}
	if len(st.Errors) == 0 {
		st.Errors = nil
	}
	e.mu.Lock()
	e.stats = st
	e.mu.Unlock()
	return firstErr
}

// Run evaluates every interval until ctx ends.
func (e *Evaluator) Run(ctx context.Context) {
	t := time.NewTicker(e.cfg.Interval)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			_ = e.Tick(ctx)
		}
	}
}

// statKeys are the measurements shown as evidence per target. They are the
// same for every check of a target, so they never reveal a check's logic.
var statKeys = map[string][]string{
	graph.TargetEndpoint: {"count", "rate_per_min", "base_rate_per_min", "error_rate", "base_error_rate", "p50_ms", "p95_ms", "p99_ms",
		"base_p99_ms", "slow_share_1000", "share_5xx", "share_429", "err_avg_ms", "ok_avg_ms", "second_mode_share", "second_mode_slower_x"},
	graph.TargetCall: {"requests", "calls", "calls_per_request", "repeat_share", "fast_retries", "error_rate", "timeout_share",
		"refused", "dns_failures", "share_429", "share_5xx", "share_4xx", "permanent_share", "retries_after_permanent", "p50_ms", "p99_ms", "err_avg_ms", "ok_avg_ms"},
	graph.TargetLog:     {"severity", "count", "per_min", "base_per_min", "peak_per_min", "trace_share"},
	graph.TargetService: {"requests", "rate_per_min", "base_rate_per_min", "error_rate", "logs", "base_logs", "error_log_share", "base_error_log_share"},
	graph.TargetMetric:  {"first", "last", "max", "avg", "growth", "rising_share", "minutes"},
}

func stats(s *graph.Subject) map[string]any {
	out := map[string]any{}
	for _, k := range statKeys[s.Target] {
		v, ok := s.Facts[k]
		if !ok {
			continue
		}
		switch n := v.(type) {
		case float64:
			if n == 0 || math.IsNaN(n) || math.IsInf(n, 0) {
				continue
			}
		case int64:
			if n == 0 {
				continue
			}
		}
		out[k] = v
	}
	return out
}

func findingID(checkID string, s *graph.Subject) string {
	h := sha256.Sum256([]byte(checkID + "|" + s.Service.Label() + "|" + s.Key))
	return "r-" + hex.EncodeToString(h[:6])
}

func anyList(v []string) []any {
	out := make([]any, len(v))
	for i, s := range v {
		out[i] = s
	}
	return out
}

func (e *Evaluator) fire(c *rules.Check, s *graph.Subject, win graph.Window, version string, now time.Time) error {
	db := e.st.DB()
	var status, prev string
	var first int64
	var evals int64
	err := db.QueryRow(`SELECT status, first_seen, evals_true, finding FROM signal_state WHERE check_id=? AND subject=?`, c.ID, s.Key).
		Scan(&status, &first, &evals, &prev)
	switch {
	case err == sql.ErrNoRows || status == "resolved":
		first, evals = now.UnixMilli(), 0
	case err != nil:
		return err
	}
	l, err := e.st.LinkFor(s.Service.ID, s.LinkSubject)
	if err != nil {
		return err
	}
	weight := c.Weight
	if weight == 0 {
		weight = 0.5
	}
	name := firstNonEmpty(c.Name, c.ID)
	ev := finding.Evidence{
		SignalID: c.ID, Summary: name + ": " + s.Label, Service: s.Service.Label(), Version: strings.Join(s.Versions, ", "),
		FirstSeen: time.UnixMilli(first).UTC(), LastSeen: now, Subject: s.Label, Window: win.Describe(), Stats: stats(s), Status: "active",
	}
	if sys, ok := s.Facts["system"].(string); ok {
		ev.Dependency = correlate.SystemKind(sys)
	}
	f := finding.Finding{
		ID: findingID(c.ID, s), CheckID: c.ID, CheckVersion: c.Version, Category: c.Category, Origin: finding.OriginRuntime,
		Risk: firstNonEmpty(c.Prevents, c.Risk), Weight: weight, RulesVersion: version, CreatedAt: time.UnixMilli(first).UTC(),
		Reasoning: finding.Reasoning{
			WhatMatched:  []string{fmt.Sprintf("runtime signal %s fired on %s (%s)", c.ID, s.Label, s.Service.Label())},
			WhyItMatters: firstNonEmpty(c.Prevents, c.Risk),
			WhyThisFix:   c.Remediation.Summary,
			Ranking:      fmt.Sprintf("%s · weight %.2f", finding.OriginRuntime.Label(), weight),
		},
	}
	if l != nil {
		f.Location = finding.Location{Repo: l.Repo, Commit: l.Commit, File: l.File, StartLine: l.Line, EndLine: l.Line, Symbol: l.Symbol}
		ev.LinkMethod, ev.Confidence = finding.LinkMethod(l.Method), l.Confidence
		ev.LinkDetail = l.Detail
		if s.Via != "" {
			ev.LinkDetail = s.Via + "; " + l.Detail
		}
		f.Reasoning.WhatMatched = append(f.Reasoning.WhatMatched,
			fmt.Sprintf("linked to %s by %s (confidence %.0f%%)", firstNonEmpty(l.Symbol, "the service's code"), l.Method, l.Confidence*100))
	}
	// Where else the production data points: exceptions,
	// outbound calls and error logs, the start of the investigation.
	if clues, err := e.st.Clues(*s, win); err == nil && len(clues) > 0 {
		f.Investigation = &finding.Investigation{Clues: clues, Errors: e.st.ErrorTexts(*s, win)}
		if l == nil {
			c := clues[0]
			f.Location = finding.Location{Repo: c.Repo, Commit: c.Commit, File: c.File, StartLine: c.Line, EndLine: c.Line, Symbol: c.Symbol}
			ev.LinkMethod, ev.Confidence, ev.LinkDetail = c.Method(), c.Weight, "from production evidence: "+c.Detail
			l = &graph.LinkRow{}
		}
	}
	if l == nil {
		ev.LinkDetail = "not linked to code: no code index covers this service, or nothing in the data points at a function"
		if e.cfg.Unlinked != nil {
			if why := e.cfg.Unlinked(s.Service.Name, firstNonEmpty(s.Versions...)); why != "" {
				ev.LinkDetail = "not linked to code: " + why
			}
		}
	}
	f.Evidence = []finding.Evidence{ev}
	js, err := json.Marshal(f)
	if err != nil {
		return err
	}
	_, err = db.Exec(`INSERT INTO signal_state(check_id, subject, service_id, status, first_seen, last_seen, last_eval, evals_true, false_streak, finding)
		VALUES(?,?,?,?,?,?,?,?,?,?)
		ON CONFLICT(check_id, subject) DO UPDATE SET status='active', first_seen=excluded.first_seen, last_seen=excluded.last_seen,
		last_eval=excluded.last_eval, evals_true=excluded.evals_true, false_streak=0, finding=excluded.finding`,
		c.ID, s.Key, s.Service.ID, "active", first, now.UnixMilli(), now.UnixMilli(), evals+1, 0, string(js))
	return err
}

// settle ages active findings that did not match this time. Findings of
// checks that are no longer active (retired, disabled by the kill switch,
// removed from the bundle) resolve at once.
func (e *Evaluator) settle(matched map[stateKey]bool, evaluated map[string]bool, now time.Time) (resolved, active int, err error) {
	db := e.st.DB()
	rows, err := db.Query(`SELECT check_id, subject, false_streak FROM signal_state WHERE status='active'`)
	if err != nil {
		return 0, 0, err
	}
	type upd struct {
		k      stateKey
		streak int
	}
	var ups []upd
	for rows.Next() {
		var k stateKey
		var streak int
		rows.Scan(&k.check, &k.subject, &streak)
		if matched[k] {
			active++
			continue
		}
		if !evaluated[k.check] {
			streak = e.cfg.ResolveAfter // check gone or switched off
		} else {
			streak++
		}
		ups = append(ups, upd{k, streak})
	}
	rows.Close()
	for _, u := range ups {
		status := "active"
		if u.streak >= e.cfg.ResolveAfter {
			status = "resolved"
			resolved++
		} else {
			active++
		}
		if _, err := db.Exec(`UPDATE signal_state SET false_streak=?, status=?, last_eval=? WHERE check_id=? AND subject=?`,
			u.streak, status, now.UnixMilli(), u.k.check, u.k.subject); err != nil {
			return resolved, active, err
		}
	}
	return resolved, active, nil
}

// Filter selects findings.
type Filter struct {
	Status    string // "", "active" or "resolved"
	ServiceID int64
}

// Findings returns runtime findings, active first, then by weight and
// recency.
func (e *Evaluator) Findings(f Filter) ([]finding.Finding, error) {
	return Findings(e.st, f)
}

// Findings reads runtime findings from a store.
func Findings(st *graph.Store, f Filter) ([]finding.Finding, error) {
	q := `SELECT status, last_seen, finding FROM signal_state WHERE 1=1`
	var args []any
	if f.Status != "" {
		q += ` AND status=?`
		args = append(args, f.Status)
	}
	if f.ServiceID != 0 {
		q += ` AND service_id=?`
		args = append(args, f.ServiceID)
	}
	rows, err := st.DB().Query(q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []finding.Finding{}
	for rows.Next() {
		var status, js string
		var last int64
		if err := rows.Scan(&status, &last, &js); err != nil {
			return nil, err
		}
		var fd finding.Finding
		if err := json.Unmarshal([]byte(js), &fd); err != nil {
			continue
		}
		if len(fd.Evidence) > 0 {
			fd.Evidence[0].Status = status
			fd.Evidence[0].LastSeen = time.UnixMilli(last).UTC()
		}
		out = append(out, fd)
	}
	sort.SliceStable(out, func(i, j int) bool {
		ai, aj := out[i].Evidence[0].Status == "active", out[j].Evidence[0].Status == "active"
		if ai != aj {
			return ai
		}
		if out[i].Weight != out[j].Weight {
			return out[i].Weight > out[j].Weight
		}
		return out[i].Evidence[0].LastSeen.After(out[j].Evidence[0].LastSeen)
	})
	return out, rows.Err()
}

func firstNonEmpty(v ...string) string {
	for _, s := range v {
		if s != "" {
			return s
		}
	}
	return ""
}
