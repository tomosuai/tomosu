// Copyright 2026 Tomosu AI Inc and the Tomosu contributors
// SPDX-License-Identifier: AGPL-3.0-only
// Additional terms under AGPL section 7 apply: see ADDITIONAL-TERMS.md.

package agentmem

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestAppendLoadRetentionAndReset(t *testing.T) {
	m := Open(t.TempDir(), 10)
	now := time.Date(2026, 11, 20, 0, 0, 0, 0, time.UTC)
	m.SetNow(func() time.Time { return now })
	if es, err := m.Load(); err != nil || len(es) != 0 {
		t.Fatalf("empty: %v %v", es, err)
	}
	if err := m.Append(
		Entry{Kind: KindFinding, FindingID: "f1", Verdict: "confirmed", At: now.AddDate(0, 0, -30)},
		Entry{Kind: KindFinding, FindingID: "f2", Verdict: "doubtful", Reason: "r", At: now.AddDate(0, 0, -1)},
		Entry{Kind: KindRun, Run: &RunCounts{Provider: "p", Confirmed: 2}},
	); err != nil {
		t.Fatal(err)
	}
	es, _ := m.Load()
	if len(es) != 2 || es[0].FindingID != "f2" || es[1].Kind != KindRun || !es[1].At.Equal(now) || es[1].Run.Confirmed != 2 {
		t.Fatalf("only entries inside the retention, in the order they were added: %+v", es)
	}
	if err := m.Prune(); err != nil {
		t.Fatal(err)
	}
	m.SetNow(func() time.Time { return now.AddDate(0, 0, 100) })
	if es, _ := m.Load(); len(es) != 0 {
		t.Fatalf("everything is older than the retention: %+v", es)
	}
	m.SetNow(func() time.Time { return now })
	if m.Size() == 0 {
		t.Fatal("size")
	}
	if err := m.Reset(); err != nil {
		t.Fatal(err)
	}
	if es, _ := m.Load(); len(es) != 0 {
		t.Fatalf("reset: %+v", es)
	}
}

func TestAnOlderMemoryFileIsImportedOnce(t *testing.T) {
	dir := t.TempDir()
	os.MkdirAll(filepath.Join(dir, "agent"), 0o700)
	at := time.Now().UTC().Format(time.RFC3339)
	os.WriteFile(filepath.Join(dir, "agent", "memory.jsonl"), []byte(
		`{"kind":"finding","at":"`+at+`","finding_id":"f1","verdict":"confirmed"}`+"\n"+
			"not json\n"+
			`{"kind":"run","at":"`+at+`"}`+"\n"), 0o600)
	m := Open(dir, 0)
	es, err := m.Load()
	if err != nil || len(es) != 2 || es[0].FindingID != "f1" {
		t.Fatalf("%+v %v", es, err)
	}
	if _, err := os.Stat(filepath.Join(dir, "agent", "memory.jsonl.migrated")); err != nil {
		t.Fatal("the old file must be kept as .migrated")
	}
	if es, _ := Open(dir, 0).Load(); len(es) != 2 {
		t.Fatalf("a second open must not import again: %d", len(es))
	}
}
