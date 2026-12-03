// Copyright 2026 Tomosu AI Inc and the Tomosu contributors
// SPDX-License-Identifier: AGPL-3.0-only
// Additional terms under AGPL section 7 apply: see ADDITIONAL-TERMS.md.

package main

import (
	"context"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/tomosuai/tomosu/engine/agentmem"
	"github.com/tomosuai/tomosu/engine/cloudclient"
	"github.com/tomosuai/tomosu/engine/events"
	"github.com/tomosuai/tomosu/engine/finding"
	"github.com/tomosuai/tomosu/engine/fixpr"
	"github.com/tomosuai/tomosu/engine/ghscan"
	"github.com/tomosuai/tomosu/engine/graph"
	"github.com/tomosuai/tomosu/engine/pri"
)

type removalFixture struct {
	dir   string
	scans *ghscan.Store
	gr    *graph.Store
	mem   *agentmem.Memory
	prs   *fixpr.Store
	cs    *cloudclient.Store
	link  *cloudclient.Link
	evlog *events.Store
	b     branchScanner
	syncs int
}

func scanOf(repo, branch string, at time.Time, ids ...string) ghscan.Scan {
	sc := ghscan.Scan{Repo: repo, Branch: branch, At: at}
	for _, id := range ids {
		sc.Findings = append(sc.Findings, finding.Finding{ID: id, Location: finding.Location{Repo: repo}})
	}
	return sc
}

// newRemovalFixture keeps two branches of o/app (main scanned twice, dev
// once; "shared" is a finding both branches show) and one branch of o/other,
// with a decision, agent memory and a fix pull request on every finding, and
// a PRI score and history for both repositories.
func newRemovalFixture(t *testing.T) *removalFixture {
	t.Helper()
	f := &removalFixture{dir: t.TempDir()}
	f.scans = ghscan.OpenStore(f.dir)
	t0 := time.Date(2026, 11, 20, 10, 0, 0, 0, time.UTC)
	for _, sc := range []ghscan.Scan{
		scanOf("o/app", "main", t0, "m-old"),
		scanOf("o/app", "main", t0.Add(time.Hour), "m1", "shared"),
		scanOf("o/app", "dev", t0.Add(2*time.Hour), "d1", "shared"),
		scanOf("o/other", "main", t0.Add(3*time.Hour), "x1"),
	} {
		if err := f.scans.Put(sc); err != nil {
			t.Fatal(err)
		}
	}
	var err error
	if f.gr, err = graph.Open(filepath.Join(f.dir, "graph", "graph.db")); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { f.gr.Close() })
	f.mem = agentmem.Open(f.dir, 180)
	f.prs = fixpr.OpenStore(f.dir)
	ids := map[string]string{"m-old": "o/app", "m1": "o/app", "shared": "o/app", "d1": "o/app", "x1": "o/other"}
	n := 0
	for id, repo := range ids {
		n++
		if err := f.gr.AddReaction(graph.Reaction{FindingID: id, CheckID: "c", Reaction: graph.ReactionAccepted}); err != nil {
			t.Fatal(err)
		}
		if err := f.mem.Append(agentmem.Entry{Kind: "verdict", Repo: repo, FindingID: id, Mode: "scan"}); err != nil {
			t.Fatal(err)
		}
		if _, err := f.prs.Put(fixpr.Record{FindingID: id, Repo: repo, Number: n, URL: "https://example.invalid/" + repo + "/pull/" + id, State: fixpr.StateOpen, OpenedAt: t0}); err != nil {
			t.Fatal(err)
		}
	}
	// A pattern entry of o/app's scans that names no finding, and one from
	// the running engine, which belongs to its sources.
	f.mem.Append(agentmem.Entry{Kind: "suggestion", Repo: "o/app", Mode: "scan", Pattern: "p"},
		agentmem.Entry{Kind: "suggestion", Repo: "o/app", Mode: "run", Pattern: "q"})

	f.cs = cloudclient.OpenStore(f.dir)
	id, err := f.cs.Identity()
	if err != nil {
		t.Fatal(err)
	}
	app, other := pri.Handle(id.Salt, pri.KindRepo, "o/app"), pri.Handle(id.Salt, pri.KindRepo, "o/other")
	f.cs.SaveScores(cloudclient.ScoreCache{Scores: []cloudclient.Score{{Handle: app, Kind: pri.KindRepo, PRI: 70}, {Handle: other, Kind: pri.KindRepo, PRI: 50}}})
	f.cs.AppendHistory([]cloudclient.Score{{Handle: app, PRI: 70}, {Handle: other, PRI: 50}}, t0)
	f.link = cloudclient.New(cloudclient.Config{}, f.cs, nil)

	if f.evlog, err = events.Open(f.dir, 90); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { f.evlog.Close() })
	f.b = branchScanner{store: f.scans, evlog: f.evlog, running: newRunningScans(), changed: func() { f.syncs++ },
		cleanup: scanCleanup{reactions: f.gr, mem: f.mem, prs: f.prs, pri: f.link}}
	return f
}

func (f *removalFixture) reacted(t *testing.T) map[string]bool {
	t.Helper()
	rs, err := f.gr.LatestReactions()
	if err != nil {
		t.Fatal(err)
	}
	out := map[string]bool{}
	for id := range rs {
		out[id] = true
	}
	return out
}

func (f *removalFixture) remembered(t *testing.T) (ids map[string]bool, patterns []string) {
	t.Helper()
	es, err := f.mem.Load()
	if err != nil {
		t.Fatal(err)
	}
	ids = map[string]bool{}
	for _, e := range es {
		if e.FindingID != "" {
			ids[e.FindingID] = true
		} else {
			patterns = append(patterns, e.Pattern)
		}
	}
	return ids, patterns
}

func (f *removalFixture) priHandles(t *testing.T) (scores, history int) {
	t.Helper()
	return len(f.cs.Scores().Scores), len(f.cs.History())
}

// Removing one branch clears its scans, including earlier ones, and what the
// app kept about findings only it showed; a finding another branch still
// shows keeps its decision, and the repository keeps its PRI.
func TestRemovingABranchClearsWhatOnlyItShowed(t *testing.T) {
	f := newRemovalFixture(t)
	res, err := f.b.RemoveScans(context.Background(), "O/App", "main", "", "alice")
	if err != nil {
		t.Fatal(err)
	}
	if res.Scans != 2 || len(f.scans.List()) != 2 {
		t.Fatalf("both scans of main must go: removed %d, left %d", res.Scans, len(f.scans.List()))
	}
	r := f.reacted(t)
	if r["m1"] || r["m-old"] || !r["shared"] || !r["d1"] || !r["x1"] || res.Decisions != 2 {
		t.Fatalf("decisions left %v (cleared %d)", r, res.Decisions)
	}
	ids, patterns := f.remembered(t)
	if ids["m1"] || ids["m-old"] || !ids["shared"] || len(patterns) != 2 {
		t.Fatalf("memory left %v %v", ids, patterns)
	}
	if len(res.OpenPulls) != 2 || f.prs.ForFinding("m1") != nil || f.prs.ForFinding("shared") == nil {
		t.Fatalf("pull request records: open reported %v", res.OpenPulls)
	}
	if s, h := f.priHandles(t); res.PRI || s != 2 || h != 2 {
		t.Fatalf("o/app still has a branch, its PRI stays: pri=%v scores=%d history=%d", res.PRI, s, h)
	}
	if f.syncs != 1 {
		t.Errorf("the PRI sync must be asked to refresh, got %d", f.syncs)
	}
	if msg := res.Message("o/app at main"); !strings.Contains(msg, "2 scans") || !strings.Contains(msg, "still open on the code host") {
		t.Errorf("message: %s", msg)
	}
}

// Removing the repository clears every branch, the agent's patterns from its
// scans and its PRI, and leaves other repositories and the running engine's
// memory alone. The removal is in the audit log.
func TestRemovingARepositoryClearsEverything(t *testing.T) {
	f := newRemovalFixture(t)
	res, err := f.b.RemoveScans(context.Background(), "o/app", "", "", "alice")
	if err != nil {
		t.Fatal(err)
	}
	if res.Scans != 3 || len(f.scans.List()) != 1 || f.scans.List()[0].Repo != "o/other" {
		t.Fatalf("every scan of o/app must go: %+v", f.scans.List())
	}
	if r := f.reacted(t); len(r) != 1 || !r["x1"] {
		t.Fatalf("decisions left %v", r)
	}
	ids, patterns := f.remembered(t)
	if len(ids) != 1 || !ids["x1"] || len(patterns) != 1 || patterns[0] != "q" {
		t.Fatalf("memory left %v %v (the running engine's pattern stays)", ids, patterns)
	}
	if s, h := f.priHandles(t); !res.PRI || s != 1 || h != 1 {
		t.Fatalf("o/app's PRI must go, o/other's stay: pri=%v scores=%d history=%d", res.PRI, s, h)
	}
	es, _ := f.evlog.Query(events.Filter{})
	found := false
	for _, e := range es {
		if e.Kind == events.KindSetting && e.Repo == "o/app" && e.Actor == "alice" && e.Detail == "every branch" {
			found = true
		}
	}
	if !found {
		t.Fatalf("the removal must be audited: %+v", es)
	}
}
