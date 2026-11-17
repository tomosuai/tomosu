package main

import (
	"context"
	"sort"

	"github.com/tomosuai/tomosu/engine/book"
	"github.com/tomosuai/tomosu/engine/cloudclient"
	"github.com/tomosuai/tomosu/engine/codestore"
	"github.com/tomosuai/tomosu/engine/finding"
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
	byRepo := map[string][]finding.Finding{}
	rulesVersion := ""
	for _, it := range items {
		if rulesVersion == "" {
			rulesVersion = it.RulesVersion
		}
		if repo := it.Location.Repo; repo != "" {
			byRepo[repo] = append(byRepo[repo], it.Finding)
		}
	}

	// Every indexed repository is a target, even with no open finding.
	files := map[string]int{}
	scanned := map[string]bool{}
	for _, e := range c.code.Latest() {
		if e.Repo != "" {
			scanned[e.Repo] = true
			files[e.Repo] = e.Files
		}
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
			Findings: byRepo[repo], Checks: preMerge, Signals: signals, CategoryName: catName, Files: files[repo]}))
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
		}
		out = append(out, pri.Collect(in))
	}
	return cloudclient.Collection{Measurements: out, RulesVersion: rulesVersion}, nil
}
