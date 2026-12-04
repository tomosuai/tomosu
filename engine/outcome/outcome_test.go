// Copyright 2026 Tomosu AI Inc and the Tomosu contributors
// SPDX-License-Identifier: AGPL-3.0-only
// Additional terms under AGPL section 7 apply: see ADDITIONAL-TERMS.md.

package outcome

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/tomosuai/tomosu/engine/fixpr"
)

func at(h int) time.Time {
	return time.Date(2026, 11, 1, 0, 0, 0, 0, time.UTC).Add(time.Duration(h) * time.Hour)
}

func TestTimelineFollowsAFixToProduction(t *testing.T) {
	merged := at(2)
	rec := fixpr.Record{FindingID: "f-1", CheckID: "01.timeout", Repo: "acme/shop", Number: 7, State: fixpr.StateMerged, OpenedAt: at(0), MergedAt: &merged}
	withFix := map[string][]string{"app.py": {"01.timeout"}}
	idx := []Index{
		{Repo: "acme/shop", Commit: "c0", At: at(-5)},                  // before the merge
		{Repo: "acme/shop", Commit: "c1", At: at(3), Markers: withFix}, // the merge
	}
	now := at(4)
	src := Sources{
		PRs:     func() ([]fixpr.Record, error) { return []fixpr.Record{rec}, nil },
		File:    func(string) string { return "app.py" },
		Indexes: func() []Index { return idx },
		Running: func() []Running { return []Running{{Service: "prod / shop-api", Repo: "acme/shop", Commit: "c0"}} },
	}
	dir := t.TempDir()
	tr := Open(dir, src)
	tr.now = func() time.Time { return now }

	tl := tr.Get("f-1")
	if tl == nil || tl.Stage != StagePresent || tl.PresentCommit != "c1" {
		t.Fatalf("present: %+v", tl)
	}
	// The service moves to the commit with the fix.
	src.Running = func() []Running {
		return []Running{{Service: "prod / shop-api", Repo: "acme/shop", Commit: "c1abcdef"}}
	}
	tr.src = src
	tl = tr.Get("f-1")
	if tl.Stage != StageDeployed || len(tl.Services) != 1 || tl.DeployedAt == nil || !tl.DeployedAt.Equal(now) {
		t.Fatalf("deployed: %+v", tl)
	}
	// The first-seen time survives a restart.
	tr2 := Open(dir, src)
	tr2.now = func() time.Time { return at(30) }
	if d := tr2.Get("f-1").DeployedAt; d == nil || !d.Equal(now) {
		t.Fatalf("deployed time kept: %v", d)
	}
	// 14 days after the merge it is kept.
	tr2.now = func() time.Time { return merged.Add(KeptAfter + time.Hour) }
	if tl := tr2.Get("f-1"); tl.Stage != StageKept || tl.KeptAt == nil {
		t.Fatalf("kept: %+v", tl)
	}
}

func TestTimelineSeesARevert(t *testing.T) {
	merged := at(2)
	rec := fixpr.Record{FindingID: "f-2", CheckID: "01.timeout", Repo: "acme/shop", State: fixpr.StateMerged, OpenedAt: at(0), MergedAt: &merged}
	src := Sources{
		PRs:  func() ([]fixpr.Record, error) { return []fixpr.Record{rec}, nil },
		File: func(string) string { return "app.py" },
		Indexes: func() []Index {
			return []Index{
				{Repo: "acme/shop", Commit: "c1", At: at(3), Markers: map[string][]string{"app.py": {"01.timeout"}}},
				{Repo: "acme/shop", Commit: "c2", At: at(5)},
			}
		},
	}
	tr := Open(t.TempDir(), src)
	tl := tr.Get("f-2")
	if tl.Stage != StageReverted || tl.RevertedCommit != "c2" {
		t.Fatalf("reverted: %+v", tl)
	}
}

func TestOpenAndClosedPullRequests(t *testing.T) {
	recs := []fixpr.Record{
		{FindingID: "a", Repo: "r/x", State: fixpr.StateOpen, OpenedAt: at(1)},
		{FindingID: "b", Repo: "r/x", State: fixpr.StateClosed, OpenedAt: at(2)},
		{FindingID: "c", Repo: "r/x", State: fixpr.StateMerged, OpenedAt: at(3)},
	}
	tr := Open(t.TempDir(), Sources{PRs: func() ([]fixpr.Record, error) { return recs, nil }})
	all := tr.All()
	if len(all) != 3 || all[0].FindingID != "c" {
		t.Fatalf("newest first: %+v", all)
	}
	c := Count(all)
	if c.Open != 1 || c.Closed != 1 || c.Merged != 1 || c.InFlight() != 2 {
		t.Fatalf("counts: %+v", c)
	}
	if tr.Get("zzz") != nil {
		t.Fatal("no timeline without a pull request")
	}
	var nilT *Tracker
	if nilT.All() != nil {
		t.Fatal("a nil tracker has nothing")
	}
}

func TestAnOlderOutcomesFileIsImported(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "outcomes.json"), []byte(`{"f-9":{"present_commit":"abc"}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	tr := Open(dir, Sources{})
	if sn := tr.seen["f-9"]; sn == nil || sn.PresentCommit != "abc" {
		t.Fatalf("%+v", tr.seen)
	}
	if _, err := os.Stat(filepath.Join(dir, "outcomes.json.migrated")); err != nil {
		t.Fatal("the old file must be kept as .migrated")
	}
}
