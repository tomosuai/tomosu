// Copyright 2026 Tomosu AI Inc and the Tomosu contributors
// SPDX-License-Identifier: AGPL-3.0-only
// Additional terms under AGPL section 7 apply: see ADDITIONAL-TERMS.md.

package install

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/tomosuai/tomosu/engine/bundle"
	"github.com/tomosuai/tomosu/engine/transfer"
)

func (e *env) drop(t *testing.T, inbox, name, ver string, created time.Time) {
	t.Helper()
	data, sig := e.make(t, ver, created)
	m := transfer.New(name, data, sig, transfer.BundleInfo{Channel: "community", Version: ver, CreatedAt: created, Digest: bundle.Digest(data)}, t0)
	if _, err := transfer.WriteSet(inbox, name, data, sig, m); err != nil {
		t.Fatal(err)
	}
}

func listDir(t *testing.T, dir string) []string {
	ents, _ := os.ReadDir(dir)
	var n []string
	for _, e := range ents {
		n = append(n, e.Name())
	}
	return n
}

func TestInboxBacklogEndsWithNewestActive(t *testing.T) {
	e := newEnv(t)
	inbox := t.TempDir()
	// Three daily bundles arrive at once, in no particular name order.
	e.drop(t, inbox, "c.json", "day3", t0.Add(-1*time.Hour))
	e.drop(t, inbox, "a.json", "day1", t0.Add(-49*time.Hour))
	e.drop(t, inbox, "b.json", "day2", t0.Add(-25*time.Hour))
	rs, err := e.inst.Process(Inbox{Dir: inbox})
	if err != nil {
		t.Fatal(err)
	}
	if len(rs) != 3 {
		t.Fatalf("results %+v", rs)
	}
	for _, r := range rs {
		if r.Outcome != Installed {
			t.Fatalf("%+v", r)
		}
	}
	st, _ := e.inst.Status()
	if st.Active.Version != "day3" || st.Active.Source != "inbox" {
		t.Fatalf("active %+v", st.Active)
	}
	if got := len(listDir(t, filepath.Join(inbox, "processed"))); got != 9 {
		t.Fatalf("processed has %d files, want 9", got)
	}
	// A second pass finds nothing.
	rs, _ = e.inst.Process(Inbox{Dir: inbox})
	if len(rs) != 0 {
		t.Fatalf("second pass %+v", rs)
	}
}

func TestInboxWaitsForSlowTransfersThenRejects(t *testing.T) {
	e := newEnv(t)
	inbox := t.TempDir()
	e.drop(t, inbox, "r.json", "v1", t0.Add(-time.Hour))
	// Simulate a copy that delivered the manifest first and the bundle is
	// still being written.
	full, _ := os.ReadFile(filepath.Join(inbox, "r.json"))
	os.WriteFile(filepath.Join(inbox, "r.json"), full[:10], 0o644)

	now := time.Now()
	ib := Inbox{Dir: inbox, Grace: time.Minute, Now: func() time.Time { return now }}
	rs, err := e.inst.Process(ib)
	if err != nil || len(rs) != 1 || rs[0].Outcome != Pending {
		t.Fatalf("want pending, got %+v %v", rs, err)
	}
	// It finishes arriving: installed on the next pass.
	os.WriteFile(filepath.Join(inbox, "r.json"), full, 0o644)
	rs, _ = e.inst.Process(ib)
	if len(rs) != 1 || rs[0].Outcome != Installed {
		t.Fatalf("want installed, got %+v", rs)
	}

	// One that never finishes is rejected after the grace period.
	e.drop(t, inbox, "s.json", "v2", t0)
	os.Remove(filepath.Join(inbox, "s.json"))
	later := Inbox{Dir: inbox, Grace: time.Minute, Now: func() time.Time { return now.Add(2 * time.Minute) }}
	rs, _ = e.inst.Process(later)
	if len(rs) != 1 || rs[0].Outcome != Rejected || !strings.Contains(rs[0].Reason, "never completed") {
		t.Fatalf("want rejected, got %+v", rs)
	}
}

func TestInboxRejectsCorruptSetsWithReasonFile(t *testing.T) {
	e := newEnv(t)
	inbox := t.TempDir()
	e.drop(t, inbox, "bad.json", "v1", t0)
	p := filepath.Join(inbox, "bad.json")
	data, _ := os.ReadFile(p)
	data[len(data)/2] ^= 0x20 // same size, different content
	os.WriteFile(p, data, 0o644)

	rs, err := e.inst.Process(Inbox{Dir: inbox, Grace: time.Nanosecond})
	if err != nil || len(rs) != 1 || rs[0].Outcome != Rejected {
		t.Fatalf("%+v %v", rs, err)
	}
	rej := listDir(t, filepath.Join(inbox, "rejected"))
	var reason string
	for _, n := range rej {
		if strings.HasSuffix(n, ".reason.txt") {
			b, _ := os.ReadFile(filepath.Join(inbox, "rejected", n))
			reason = string(b)
		}
	}
	if !strings.Contains(reason, "checksum") || len(rej) != 4 {
		t.Fatalf("rejected dir %v, reason %q", rej, reason)
	}
	if st, _ := e.inst.Status(); st.Active != nil {
		t.Fatal("corrupt set must not install")
	}
	// Garbage that is not even a manifest is also moved aside.
	os.WriteFile(filepath.Join(inbox, "junk"+transfer.ManifestSuffix), []byte("{"), 0o644)
	rs, _ = e.inst.Process(Inbox{Dir: inbox, Grace: time.Nanosecond})
	if len(rs) != 1 || rs[0].Outcome != Rejected {
		t.Fatalf("%+v", rs)
	}
}
