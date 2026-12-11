// Copyright 2026 Tomosu AI Inc and the Tomosu contributors
// SPDX-License-Identifier: AGPL-3.0-only
// Additional terms under AGPL section 7 apply: see ADDITIONAL-TERMS.md.

package ghscan_test

import (
	"testing"
	"time"

	"github.com/tomosuai/tomosu/engine/finding"
	"github.com/tomosuai/tomosu/engine/ghscan"
)

func scanAt(repo, branch string, at time.Time, ids ...string) ghscan.Scan {
	sc := ghscan.Scan{Repo: repo, Branch: branch, At: at}
	for _, id := range ids {
		sc.Findings = append(sc.Findings, finding.Finding{ID: id})
	}
	return sc
}

// Scanning a branch again adds a row; only the newest scan of a branch counts
// as findings, and removing it brings the older one back.
func TestStoreKeepsEveryScanAsARow(t *testing.T) {
	st := ghscan.OpenStore(t.TempDir())
	t0 := time.Date(2026, 11, 16, 10, 0, 0, 0, time.UTC)
	for i, sc := range []ghscan.Scan{
		scanAt("acme/shop", "main", t0, "old"),
		scanAt("acme/shop", "main", t0.Add(time.Minute), "new1", "new2"),
		scanAt("acme/shop", "dev", t0.Add(2*time.Minute), "dev1"),
	} {
		if err := st.Put(sc); err != nil {
			t.Fatal(i, err)
		}
	}
	all := st.List()
	if len(all) != 3 || all[0].Branch != "dev" || all[2].Findings[0].ID != "old" {
		t.Fatalf("rows, newest first: %+v", all)
	}
	for _, sc := range all {
		if sc.ID == "" {
			t.Fatal("every row has an id")
		}
	}
	if len(st.Latest()) != 2 || len(st.Findings()) != 3 {
		t.Fatalf("latest per branch only: %d scans, %d findings", len(st.Latest()), len(st.Findings()))
	}
	// Putting the very same scan again does not add a row.
	if err := st.Put(all[1]); err != nil || len(st.List()) != 3 {
		t.Fatalf("a retry of one scan is one row: %v %d", err, len(st.List()))
	}
	// Removing the newest scan of main promotes the older one.
	if err := st.Remove(all[1].ID); err != nil {
		t.Fatal(err)
	}
	if len(st.List()) != 2 || len(st.Findings()) != 2 {
		t.Fatalf("after remove: %d rows, %d findings", len(st.List()), len(st.Findings()))
	}
}

func TestStoreKeepsTheNewestMaxScans(t *testing.T) {
	st := ghscan.OpenStore(t.TempDir())
	t0 := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	for i := 0; i < ghscan.MaxScans+5; i++ {
		if err := st.Put(scanAt("a/b", "main", t0.Add(time.Duration(i)*time.Minute))); err != nil {
			t.Fatal(err)
		}
	}
	l := st.List()
	if len(l) != ghscan.MaxScans || !l[0].At.Equal(t0.Add(time.Duration(ghscan.MaxScans+4)*time.Minute)) {
		t.Fatalf("kept %d, newest %v", len(l), l[0].At)
	}
}

// Scanning many feature branches never pushes out the only scan of main
// (its findings and the PRI measured from them stay), but a branch not
// scanned for KeepLatestFor is no longer protected.
func TestStoreKeepsEachBranchesNewestScan(t *testing.T) {
	st := ghscan.OpenStore(t.TempDir())
	now := time.Now().UTC()
	if err := st.Put(scanAt("acme/shop", "main", now.Add(-2*time.Hour), "main-finding")); err != nil {
		t.Fatal(err)
	}
	if err := st.Put(scanAt("acme/shop", "stale", now.Add(-ghscan.KeepLatestFor-24*time.Hour), "stale-finding")); err != nil {
		t.Fatal(err)
	}
	// More scans of one feature branch than MaxScans, all newer.
	for i := 0; i < ghscan.MaxScans+10; i++ {
		if err := st.Put(scanAt("acme/shop", "feature", now.Add(-time.Hour+time.Duration(i)*time.Second))); err != nil {
			t.Fatal(err)
		}
	}
	branches := map[string]int{}
	for _, sc := range st.List() {
		branches[sc.Branch]++
	}
	if branches["main"] != 1 {
		t.Fatalf("main's only scan was evicted: %v", branches)
	}
	if branches["stale"] != 0 {
		t.Fatalf("a branch not scanned for %v is still kept: %v", ghscan.KeepLatestFor, branches)
	}
	// The cap still holds for the rest: the MaxScans newest, plus main's
	// protected scan on top.
	if branches["feature"] != ghscan.MaxScans {
		t.Fatalf("feature scans kept %d, want %d", branches["feature"], ghscan.MaxScans)
	}
	found := false
	for _, f := range st.Findings() {
		found = found || f.ID == "main-finding"
	}
	if !found {
		t.Fatal("main's findings are gone")
	}
}
