// Copyright 2026 Tomosu AI Inc and the Tomosu contributors
// SPDX-License-Identifier: AGPL-3.0-only
// Additional terms under AGPL section 7 apply: see ADDITIONAL-TERMS.md.

package main

import (
	"testing"
	"time"

	"github.com/tomosuai/tomosu/engine/ghscan"
)

// A scan must not be tied to the request that started it: it used to run on
// the request's context, so navigating away cancelled it and a long scan
// died with nothing to show. These are the bookkeeping rules that make a
// background scan safe to start from a page that may be left at once.
func TestRunningScansAreClaimedOncePerBranch(t *testing.T) {
	r := newRunningScans()
	now := time.Now()
	if !r.start(ghscan.Running{Repo: "o/a", Branch: "main", At: now}) {
		t.Fatal("the first scan of a branch must be allowed")
	}
	if r.start(ghscan.Running{Repo: "o/a", Branch: "main", At: now}) {
		t.Error("a second scan of the same branch must be refused, not queued")
	}
	if !r.start(ghscan.Running{Repo: "o/a", Branch: "dev", At: now.Add(time.Second)}) {
		t.Error("another branch of the same repository is a different scan")
	}
	if !r.start(ghscan.Running{Repo: "o/b", Branch: "main", At: now.Add(2 * time.Second)}) {
		t.Error("another repository is a different scan")
	}

	// Oldest first, so the page reads as a queue.
	list := r.list()
	if len(list) != 3 {
		t.Fatalf("running = %d, want 3", len(list))
	}
	for i := 1; i < len(list); i++ {
		if list[i].At.Before(list[i-1].At) {
			t.Error("the list must be oldest first")
		}
	}

	r.done("o/a", "main")
	if len(r.list()) != 2 {
		t.Error("a finished scan must leave the list")
	}
	if !r.start(ghscan.Running{Repo: "o/a", Branch: "main", At: now}) {
		t.Error("a branch can be scanned again once the last one finished")
	}
	// Finishing something that is not running is harmless.
	r.done("o/zzz", "main")
}

// Removing a scanned branch changes what the PRI is measured from, so the
// cloud sync is asked to refresh.
func TestRemovingAScanAsksForAPRISync(t *testing.T) {
	store := ghscan.OpenStore(t.TempDir())
	if err := store.Put(ghscan.Scan{ID: "s1", Repo: "o/a", Branch: "main", At: time.Now()}); err != nil {
		t.Fatal(err)
	}
	calls := 0
	b := branchScanner{store: store, running: newRunningScans(), changed: func() { calls++ }}
	if err := b.Remove("s1"); err != nil || calls != 1 {
		t.Fatalf("remove: err=%v, sync requests=%d", err, calls)
	}
}
