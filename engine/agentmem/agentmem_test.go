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

func TestTrimCodeClearsCodeOfMergedFindingsOnly(t *testing.T) {
	m := Open(t.TempDir(), 0)
	if err := m.Append(
		Entry{Kind: KindSuggestion, FindingID: "merged", Pattern: "p", Title: "Unbounded map", Code: "cache = {}", Example: "def f():\n  cache[k] = v", Fixed: "def f():\n  cache.set(k, v)", Reason: "grows forever"},
		Entry{Kind: KindSuggestion, FindingID: "open", Pattern: "p", Code: "x = {}", Example: "ex", Fixed: "fx"},
		Entry{Kind: KindFinding, FindingID: "merged", Verdict: "confirmed"},
	); err != nil {
		t.Fatal(err)
	}
	n, err := m.TrimCode(map[string]bool{"merged": true})
	if err != nil || n != 1 {
		t.Fatalf("one entry held code for the merged finding: %d %v", n, err)
	}
	es, _ := m.Load()
	for _, e := range es {
		switch {
		case e.FindingID == "merged" && e.Kind == KindSuggestion:
			if e.Code != "" || e.Example != "" || e.Fixed != "" || !e.CodeTrimmed || e.Reason != "grows forever" || e.Pattern != "p" || e.Title != "Unbounded map" {
				t.Fatalf("code cleared, words and pattern kept: %+v", e)
			}
		case e.FindingID == "open":
			if e.Code == "" || e.Example == "" || e.Fixed == "" || e.CodeTrimmed {
				t.Fatalf("a finding whose fix did not merge keeps its code: %+v", e)
			}
		case e.Kind == KindFinding:
			if e.Verdict != "confirmed" || e.CodeTrimmed {
				t.Fatalf("an entry with no code is left alone: %+v", e)
			}
		}
	}
	if n, err := m.TrimCode(map[string]bool{"merged": true}); err != nil || n != 0 {
		t.Fatalf("trimming twice changes nothing: %d %v", n, err)
	}
}

func TestDefaultRetentionIs30Days(t *testing.T) {
	m := Open(t.TempDir(), 0)
	now := time.Date(2026, 12, 2, 0, 0, 0, 0, time.UTC)
	m.SetNow(func() time.Time { return now })
	_ = m.Append(Entry{Kind: KindFinding, FindingID: "old", At: now.AddDate(0, 0, -31)}, Entry{Kind: KindFinding, FindingID: "new", At: now.AddDate(0, 0, -29)})
	es, _ := m.Load()
	if DefaultDays != 30 || len(es) != 1 || es[0].FindingID != "new" {
		t.Fatalf("30 days by default: %+v", es)
	}
}

func TestPurgeCountsThenDeletes(t *testing.T) {
	m := Open(t.TempDir(), 0)
	now := time.Now()
	_ = m.Append(Entry{Kind: KindFinding, FindingID: "a", At: now.Add(-48 * time.Hour)}, Entry{Kind: KindFinding, FindingID: "b", At: now})
	if n, err := m.Purge(now.Add(-time.Hour), false); err != nil || n != 1 {
		t.Fatalf("dry run counts the older entry: %d %v", n, err)
	}
	if es, _ := m.Load(); len(es) != 2 {
		t.Fatalf("a dry run deletes nothing: %+v", es)
	}
	if n, err := m.Purge(now.Add(-time.Hour), true); err != nil || n != 1 {
		t.Fatalf("deletes the older entry: %d %v", n, err)
	}
	if n, err := m.Purge(time.Time{}, true); err != nil || n != 1 {
		t.Fatalf("no cutoff deletes everything left: %d %v", n, err)
	}
}
