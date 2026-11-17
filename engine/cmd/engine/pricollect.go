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
	"github.com/tomosuai/tomosu/engine/ghscan"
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
	// and the ones a model suggested (the Tomosu agent) in the same scan.
	byRepo, rulesVersion := groupFindings(items)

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
	names := make([]string, 0, len(repos))
	for r := range repos {
		names = append(names, r)
	}
	sort.Strings(names)

	var out []pri.Measurement
	for _, repo := range names {
		out = append(out, pri.Collect(pri.Input{Kind: pri.KindRepo, Name: repo, Scanned: scanned[repo] || len(byRepo[repo]) > 0,
			Findings: byRepo[repo], Checks: preMerge, Signals: signals, Applicable: applicable(repo), CategoryName: catName, Files: files[repo]}))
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
		out = append(out, pri.Collect(in))
	}
	return cloudclient.Collection{Measurements: out, RulesVersion: rulesVersion}, nil
}

// groupFindings sorts open findings by repository. The same problem can reach
// the list twice, once from the code index and once from a scan of a branch
// (their ids differ), so a finding is told apart by what it is and where, not
// by its id. It also returns the rules version the findings were made with.
func groupFindings(items []book.Item) (map[string][]finding.Finding, string) {
	byRepo := map[string][]finding.Finding{}
	seen := map[string]bool{}
	rulesVersion := ""
	for _, it := range items {
		if rulesVersion == "" {
			rulesVersion = it.RulesVersion
		}
		if repo := it.Location.Repo; repo != "" {
			key := fmt.Sprintf("%s|%s|%s|%d|%s", repo, it.CheckID, it.Location.File, it.Location.StartLine, it.Title)
			if seen[key] {
				continue
			}
			seen[key] = true
			byRepo[repo] = append(byRepo[repo], it.Finding)
		}
	}
	return byRepo, rulesVersion
}
