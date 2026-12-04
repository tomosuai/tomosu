// Copyright 2026 Tomosu AI Inc and the Tomosu contributors
// SPDX-License-Identifier: AGPL-3.0-only
// Additional terms under AGPL section 7 apply: see ADDITIONAL-TERMS.md.

package main

import (
	"context"
	"fmt"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/tomosuai/tomosu/engine/book"
	"github.com/tomosuai/tomosu/engine/cloudclient"
	"github.com/tomosuai/tomosu/engine/codestore"
	"github.com/tomosuai/tomosu/engine/finding"
	"github.com/tomosuai/tomosu/engine/fixpr"
	"github.com/tomosuai/tomosu/engine/ghscan"
	"github.com/tomosuai/tomosu/engine/graph"
	"github.com/tomosuai/tomosu/engine/indexer"
	"github.com/tomosuai/tomosu/engine/premerge"
	"github.com/tomosuai/tomosu/engine/pri"
	"github.com/tomosuai/tomosu/engine/rules"
)

// priCollector measures what this engine knows for the Production Reliability
// Index: one target per indexed repository and one per service seen in
// production. It only reads; it never changes a finding, and it is asked for
// by the cloud link after someone signed up (package cloudclient).
type priCollector struct {
	recs *book.Book
	view *runtimeView
	code *codestore.Store
	// ev and branches let it tell which rules had something to check in a
	// repository's code (see premerge.Applicability). Without them every
	// rule counts.
	ev       *rules.Evaluator
	branches interface{ Latest() []ghscan.Scan }
	// prs are the fix pull requests opened from Accept, to tell an accepted
	// fix whose pull request was closed without merging (it counts again).
	// Nil when none can be opened.
	prs interface {
		List() ([]fixpr.Record, error)
	}
	// limit bounds the time one repository's applicability may take (default
	// two minutes). An answer that ran out of time is not kept.
	limit time.Duration

	mu    sync.Mutex
	cache map[string]map[string]bool // repo@commit@rules version -> check id -> applies
}

// appliesTo returns, for a repository, the ids of the rules that have something
// to check in its code, or nil when that is not known (every rule counts). The
// code index and the latest branch scans each know part of the code, so a rule
// applies if either says so. An index's answer is kept per commit.
func (c *priCollector) appliesTo(repo string, idx *indexer.Index, commit, version string, checks []*rules.Check) map[string]bool {
	var out map[string]bool
	if idx != nil && c.ev != nil {
		key := repo + "@" + commit + "@" + version
		c.mu.Lock()
		got, ok := c.cache[key]
		c.mu.Unlock()
		complete := ok
		if !ok {
			limit := c.limit
			if limit <= 0 {
				limit = 2 * time.Minute
			}
			ctx, cancel := context.WithTimeout(context.Background(), limit)
			got = premerge.Applicability(ctx, c.ev, checks, idx, premerge.Options{})
			complete = ctx.Err() == nil
			cancel()
			// A half-finished answer would drop rules that were simply not
			// reached yet, and would be kept for this commit: it is neither used
			// nor remembered, and the next sync tries again.
			if complete {
				c.mu.Lock()
				if c.cache == nil || len(c.cache) > 64 {
					c.cache = map[string]map[string]bool{}
				}
				c.cache[key] = got
				c.mu.Unlock()
			}
		}
		if complete {
			out = map[string]bool{}
			for id, ok := range got {
				if ok {
					out[id] = true
				}
			}
		}
	}
	if c.branches != nil {
		for _, sc := range c.branches.Latest() {
			if !strings.EqualFold(sc.Repo, repo) || !sc.AppliedKnown {
				continue
			}
			if out == nil {
				out = map[string]bool{}
			}
			for _, id := range sc.Applied {
				out[id] = true
			}
		}
	}
	return out
}

func (c *priCollector) Collect(ctx context.Context) (cloudclient.Collection, error) {
	items, err := c.recs.List(ctx, book.Filter{View: "open"})
	if err != nil {
		return cloudclient.Collection{}, err
	}

	// The rules this engine checks against: scored pre-merge checks are the
	// rules of the code side, scored runtime signals those of production.
	var preMerge, signals []*rules.Check
	for _, ch := range c.recs.Checks() {
		switch {
		case ch.Kind == rules.KindPreMerge && ch.Scored():
			preMerge = append(preMerge, ch)
		case ch.Kind == rules.KindRuntime && ch.Scored():
			signals = append(signals, ch)
		}
	}
	catName := func(id string) string {
		if src := c.view.rules.p.Load(); src != nil {
			if cat := src.category(id); cat != nil {
				return cat.Name
			}
		}
		return ""
	}

	// Every open finding of a repository goes in together: the rule findings
	// and the ones a model suggested (the Tomosu agent) in the same scan. An
	// accepted fix counts as fixed at once, before its pull request merges,
	// so the score shows what accepting it does.
	byRepo, accepted, rulesVersion := groupFindings(items, c.prStates())

	// Every indexed repository is a target, even with no open finding.
	files := map[string]int{}
	scanned := map[string]bool{}
	indexOf := map[string]*indexer.Index{}
	commitOf := map[string]string{}
	for _, e := range c.code.Latest() {
		if e.Repo != "" {
			scanned[e.Repo] = true
			files[e.Repo] = e.Files
			indexOf[e.Repo] = e.Index
			commitOf[e.Repo] = e.Commit
		}
	}
	// A rule with nothing to check in a repository's code is not one of its
	// rules: left out, not passed.
	version := ""
	if src := c.view.rules.p.Load(); src != nil {
		version = src.version
	}
	applicable := func(repo string) func(*rules.Check) bool {
		set := c.appliesTo(repo, indexOf[repo], commitOf[repo], version, preMerge)
		if set == nil {
			return nil
		}
		return func(ch *rules.Check) bool { return set[ch.ID] }
	}
	repos := map[string]bool{}
	for r := range byRepo {
		repos[r] = true
	}
	for r := range scanned {
		repos[r] = true
	}
	for r := range accepted {
		repos[r] = true
	}
	names := make([]string, 0, len(repos))
	for r := range repos {
		names = append(names, r)
	}
	sort.Strings(names)

	var out []pri.Measurement
	for _, repo := range names {
		m := pri.Collect(pri.Input{Kind: pri.KindRepo, Name: repo, Scanned: scanned[repo] || len(byRepo[repo]) > 0 || accepted[repo] > 0,
			Findings: byRepo[repo], Checks: preMerge, Signals: signals, Applicable: applicable(repo), CategoryName: catName, Files: files[repo]})
		m.Accepted = accepted[repo]
		out = append(out, m)
	}

	// Every service seen in production, with what it did and what code it runs.
	svcs, err := c.view.Services()
	if err != nil {
		return cloudclient.Collection{}, err
	}
	for _, s := range svcs {
		active, _ := c.view.Findings("active", s.ID)
		firing := map[string]bool{}
		for _, f := range active {
			firing[f.CheckID] = true
		}
		in := pri.Input{Kind: pri.KindService, Name: s.ServiceKeyString(), Checks: preMerge, Signals: signals, CategoryName: catName,
			Runtime: &pri.Runtime{Requests: s.Requests, P95Ms: s.P95Ms, LogInfo: s.LogInfo, LogWarn: s.LogWarn, LogError: s.LogError,
				LogTemplates: s.LogTemplates, LogsWithTrace: s.LogsWithTrace, Firing: firing}}
		if s.Code.Indexed {
			in.Scanned = true
			in.Findings = byRepo[s.Code.Repo]
			in.Files = files[s.Code.Repo]
			in.Applicable = applicable(s.Code.Repo)
		}
		m := pri.Collect(in)
		if s.Code.Indexed {
			m.Accepted = accepted[s.Code.Repo]
		}
		out = append(out, m)
	}
	return cloudclient.Collection{Measurements: out, RulesVersion: rulesVersion}, nil
}

// prStates returns the state of the latest fix pull request per finding.
func (c *priCollector) prStates() map[string]string {
	if c.prs == nil {
		return nil
	}
	rs, err := c.prs.List()
	if err != nil {
		return nil
	}
	latest := map[string]fixpr.Record{}
	for _, r := range rs {
		if cur, ok := latest[r.FindingID]; !ok || !r.OpenedAt.Before(cur.OpenedAt) {
			latest[r.FindingID] = r
		}
	}
	out := make(map[string]string, len(latest))
	for id, r := range latest {
		out[id] = r.State
	}
	return out
}

// groupFindings sorts open findings by repository. The same problem can reach
// the list twice, once from the code index and once from a scan of a branch
// (their ids differ), so a finding is told apart by what it is and where, not
// by its id. It also returns the rules version the findings were made with.
//
// An accepted finding is left out, as fixed, unless its fix pull request was
// closed without merging; accepting either copy of a problem fixes both.
// accepted counts, per repository, the problems left out this way whose
// pull request has not merged yet (or was never opened).
func groupFindings(items []book.Item, prState map[string]string) (byRepo map[string][]finding.Finding, accepted map[string]int, rulesVersion string) {
	key := func(it book.Item) string {
		return fmt.Sprintf("%s|%s|%s|%d|%s", it.Location.Repo, it.CheckID, it.Location.File, it.Location.StartLine, it.Title)
	}
	fixed := map[string]bool{}   // problem key -> accepted
	pending := map[string]bool{} // problem key -> accepted, not merged
	for _, it := range items {
		if it.Location.Repo == "" || it.Reaction == nil || it.Reaction.Reaction != graph.ReactionAccepted {
			continue
		}
		switch prState[it.ID] {
		case fixpr.StateClosed:
			continue // the fix was turned down on the code host: not fixed
		case fixpr.StateMerged:
			fixed[key(it)] = true
		default:
			fixed[key(it)] = true
			pending[key(it)] = true
		}
	}
	byRepo = map[string][]finding.Finding{}
	accepted = map[string]int{}
	seen := map[string]bool{}
	for _, it := range items {
		if rulesVersion == "" {
			rulesVersion = it.RulesVersion
		}
		repo := it.Location.Repo
		if repo == "" {
			continue
		}
		k := key(it)
		if seen[k] {
			continue
		}
		seen[k] = true
		if fixed[k] {
			if pending[k] {
				accepted[repo]++
			}
			continue
		}
		byRepo[repo] = append(byRepo[repo], it.Finding)
	}
	return byRepo, accepted, rulesVersion
}

// History measures the saved scans of a repository, one per day (the newest
// of that day), at most 30, so a repository scanned before anyone signed up
// can be given a PRI history (cloudclient.Link.Backfill). Only branch scans
// keep their findings, so only those can be measured again.
func (c *priCollector) History(ctx context.Context, repo string) ([]cloudclient.Dated, error) {
	lister, ok := c.branches.(interface{ List() []ghscan.Scan })
	if !ok || repo == "" {
		return nil, nil
	}
	var preMerge, signals []*rules.Check
	for _, ch := range c.recs.Checks() {
		switch {
		case ch.Kind == rules.KindPreMerge && ch.Scored():
			preMerge = append(preMerge, ch)
		case ch.Kind == rules.KindRuntime && ch.Scored():
			signals = append(signals, ch)
		}
	}
	catName := func(id string) string {
		if src := c.view.rules.p.Load(); src != nil {
			if cat := src.category(id); cat != nil {
				return cat.Name
			}
		}
		return ""
	}
	var out []cloudclient.Dated
	day := map[string]bool{}
	for _, sc := range lister.List() { // newest first
		if err := ctx.Err(); err != nil {
			return out, err
		}
		if !strings.EqualFold(sc.Repo, repo) || sc.At.IsZero() {
			continue
		}
		d := sc.At.UTC().Format("2006-01-02")
		if day[d] {
			continue
		}
		day[d] = true
		var applies func(*rules.Check) bool
		if sc.AppliedKnown {
			set := map[string]bool{}
			for _, id := range sc.Applied {
				set[id] = true
			}
			applies = func(ch *rules.Check) bool { return set[ch.ID] }
		}
		m := pri.Collect(pri.Input{Kind: pri.KindRepo, Name: repo, Scanned: true, Findings: sc.Findings, Checks: preMerge, Signals: signals,
			Applicable: applies, CategoryName: catName, Files: sc.Files})
		out = append(out, cloudclient.Dated{At: sc.At, RulesVersion: sc.Rules, Measurement: m})
		if len(out) == 30 {
			break
		}
	}
	return out, nil
}
