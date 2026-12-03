// Copyright 2026 Tomosu AI Inc and the Tomosu contributors
// SPDX-License-Identifier: AGPL-3.0-only
// Additional terms under AGPL section 7 apply: see ADDITIONAL-TERMS.md.

package main

// Writing the operations log (engine/events) from the commands. Every write
// is best effort: a log that cannot be opened or written never stops a
// command.

import (
	"strings"
	"time"

	"github.com/tomosuai/tomosu/engine/agentmem"
	"github.com/tomosuai/tomosu/engine/config"
	"github.com/tomosuai/tomosu/engine/events"
	"github.com/tomosuai/tomosu/engine/finding"
	"github.com/tomosuai/tomosu/engine/graph"
	"github.com/tomosuai/tomosu/engine/indexer"
	"github.com/tomosuai/tomosu/engine/report"
)

func eventsDays(cfg *config.Config) int {
	if cfg != nil && cfg.EventsDays > 0 {
		return cfg.EventsDays
	}
	return events.DefaultDays
}

// openEvents opens the log, or returns nil.
func openEvents(dataDir string, cfg *config.Config) *events.Store {
	st, err := events.Open(dataDir, eventsDays(cfg))
	if err != nil {
		return nil
	}
	return st
}

// logEvents writes events to the log in the data folder.
func logEvents(dataDir string, cfg *config.Config, es ...events.Event) {
	st := openEvents(dataDir, cfg)
	if st == nil {
		return
	}
	defer st.Close()
	_ = st.Add(es...)
}

// snapshotOf counts findings by label, category, service, check and
// severity, for the dashboard.
func snapshotOf(fs []finding.Finding) map[string]any {
	l, c, s := findingCounts(fs)
	d := events.Snapshot(l, c, s)
	byCheck, bySev := map[string]int{}, map[string]int{}
	// How each finding was produced, so the dashboard can show the three
	// cases without re-reading the findings themselves.
	byRoute := map[string]int{}
	for _, f := range fs {
		byCheck[f.CheckID]++
		bySev[finding.SeverityOf(f)]++
		byRoute[finding.RouteOf(f).Key]++
	}
	d["by_check"], d["by_severity"], d["by_route"] = byCheck, bySev, byRoute
	return d
}

// findingCounts counts findings by label, category and service.
func findingCounts(fs []finding.Finding) (byLabel, byCategory, byService map[string]int) {
	byLabel, byCategory, byService = map[string]int{}, map[string]int{}, map[string]int{}
	for _, f := range fs {
		byLabel[f.Origin.Label()]++
		byCategory[f.Category]++
		for _, e := range f.Evidence {
			if e.Service != "" {
				byService[e.Service]++
				break
			}
		}
	}
	return
}

func categoryOf(checkID string) string {
	if strings.HasPrefix(checkID, finding.AICheckPrefix) {
		return strings.TrimPrefix(checkID, finding.AICheckPrefix)
	}
	c, _, _ := strings.Cut(checkID, ".")
	return c
}

// scanMeta is how a scan ran, for the learning signals: how long it took,
// how many files, the report format, the CI system (if any) and the
// repository's main language and known frameworks (closed lists only).
type scanMeta struct {
	Duration   time.Duration
	Files      int
	Format     string
	PDF        bool
	CI         string
	Visibility string // public or private, for a scan of a GitHub repository
	Language   string
	Frameworks []string
	// Actor is who ran the scan (the CI's user, or the person signed in
	// with `login github`) and ActorHost their code host.
	Actor, ActorHost string
}

// scanEvent records one scan and, when the model ran, its run.
func scanEvent(rep *report.Report, m scanMeta) []events.Event {
	d := snapshotOf(rep.Findings)
	if d == nil {
		d = map[string]any{}
	}
	d["duration_ms"], d["files"], d["format"] = float64(m.Duration.Milliseconds()), float64(m.Files), m.Format
	if m.PDF {
		d["pdf"] = true
	}
	if m.CI != "" {
		d["ci"] = m.CI
	}
	if m.Visibility != "" {
		d["visibility"] = m.Visibility
	}
	if m.Language != "" {
		d["language"] = m.Language
	}
	if len(m.Frameworks) > 0 {
		fw := make([]any, len(m.Frameworks))
		for i, f := range m.Frameworks {
			fw[i] = f
		}
		d["frameworks"] = fw
	}
	if m.ActorHost != "" {
		d["actor_host"] = m.ActorHost
	}
	es := []events.Event{{Kind: events.KindScan, Repo: rep.Repo, Source: "cli", Actor: m.Actor, Count: len(rep.Findings), Data: d}}
	if rep.Model != nil {
		es = append(es, modelRunEvent(rep.Repo, "scan", rep.Model))
	}
	return es
}

// failedScanEvent records a terminal or CI scan that failed: no findings,
// and not the error itself.
func failedScanEvent(repo, actor, host string, m scanMeta) events.Event {
	d := map[string]any{"failed": true, "duration_ms": float64(m.Duration.Milliseconds())}
	if m.CI != "" {
		d["ci"] = m.CI
	}
	if m.Visibility != "" {
		d["visibility"] = m.Visibility
	}
	if host != "" {
		d["actor_host"] = host
	}
	return events.Event{Kind: events.KindScan, Repo: repo, Source: "cli", Actor: actor, Detail: "scan failed", Data: d}
}

func modelRunEvent(repo, mode string, m *report.ModelSummary) events.Event {
	return events.Event{Kind: events.KindModelRun, Repo: repo, Source: mode, Label: m.Provider, Count: m.Requests, Data: map[string]any{
		"requests": m.Requests, "request_budget": m.RequestBudget, "tokens_estimate": m.TokensEstimate,
		"confirmed": m.Confirmed, "doubted": m.Doubted, "fix_unsuitable": m.FixUnsuitable, "fixes_drafted": m.FixesDrafted,
		"drafts_failed": m.DraftsFailed, "new_patterns": m.NewPatterns, "shadow": m.Shadow, "ungrounded": m.Ungrounded, "reused": m.Reused,
		"stopped": m.Stopped,
	}}
}

// reactionEvent records an Accept or Reject. Free-text notes stay out.
func reactionEvent(r graph.Reaction, f *finding.Finding, source string) events.Event {
	e := events.Event{At: r.At, Kind: events.KindReaction, CheckID: r.CheckID, Category: categoryOf(r.CheckID), Label: r.Reaction, Detail: r.Reason, Source: source, Data: map[string]any{}}
	if f != nil {
		e.Repo, e.Category = f.Location.Repo, firstNonEmpty(f.Category, e.Category)
		for _, ev := range f.Evidence {
			if ev.Service != "" {
				e.Service = ev.Service
				break
			}
		}
		if f.Fix != nil {
			e.Data["fix_source"] = f.Fix.Kind
		}
		// How the finding was produced, recorded at the moment of the
		// decision: a model's draft is attached to a finding only while the
		// run that made it is in memory, so without this the fact that a
		// person accepted the model's work is lost at the next restart.
		rt := finding.RouteOf(*f)
		e.Data["route"], e.Data["finding_id"] = rt.Key, f.ID
		if f.Location.File != "" {
			e.Data["file"], e.Data["line"] = f.Location.File, f.Location.StartLine
		}
		if f.Title != "" {
			e.Data["title"] = f.Title
		}
		if !f.CreatedAt.IsZero() && r.Reaction == graph.ReactionAccepted {
			e.Data["time_to_fix_hours"] = r.At.Sub(f.CreatedAt).Hours()
		}
	}
	return e
}

// seedEvents fills a new log from data that existed before it: reactions
// and the model runs in agent memory. It runs once per log.
func seedEvents(st *events.Store, reactions []agentmem.Reaction, mem []agentmem.Entry) {
	if st == nil {
		return
	}
	if done, err := st.Seeded("history"); err != nil || done {
		return
	}
	var es []events.Event
	for _, r := range reactions {
		es = append(es, events.Event{At: r.At, Kind: events.KindReaction, CheckID: r.CheckID, Category: categoryOf(r.CheckID), Label: r.Reaction, Detail: r.Reason, Source: "seed"})
	}
	for _, m := range mem {
		if m.Kind != agentmem.KindRun || m.Run == nil {
			continue
		}
		r := m.Run
		es = append(es, events.Event{At: m.At, Kind: events.KindModelRun, Repo: m.Repo, Source: "seed", Label: r.Provider, Count: r.Requests, Data: map[string]any{
			"requests": r.Requests, "tokens_estimate": r.Tokens, "confirmed": r.Confirmed, "doubted": r.Doubted,
			"fixes_drafted": r.FixesDrafted, "drafts_failed": r.DraftsFailed, "new_patterns": r.NewPatterns, "shadow": r.Shadow, "ungrounded": r.Ungrounded,
		}})
	}
	_ = st.Add(es...)
}

// mainLanguage is the language most of the index's files are in.
func mainLanguage(idx *indexer.Index) string {
	if idx == nil {
		return ""
	}
	n := map[string]int{}
	best := ""
	for _, f := range idx.Files {
		if f.Language == "" {
			continue
		}
		n[f.Language]++
		if n[f.Language] > n[best] || (n[f.Language] == n[best] && f.Language < best) {
			best = f.Language
		}
	}
	return best
}

// dependencyNames are the libraries the index's projects depend on.
func dependencyNames(idx *indexer.Index) []string {
	if idx == nil {
		return nil
	}
	var out []string
	for _, p := range idx.Projects {
		for name := range p.Dependencies {
			out = append(out, name)
		}
	}
	return out
}
