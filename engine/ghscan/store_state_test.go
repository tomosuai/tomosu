// Copyright 2026 Tomosu AI Inc and the Tomosu contributors
// SPDX-License-Identifier: AGPL-3.0-only
// Additional terms under AGPL section 7 apply: see ADDITIONAL-TERMS.md.

package ghscan

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestStoreKeepsHistoryNewestFirstAndCapsIt(t *testing.T) {
	s := OpenStore(t.TempDir())
	base := time.Date(2026, 11, 1, 0, 0, 0, 0, time.UTC)
	for i := 0; i < MaxScans+5; i++ {
		if err := s.Put(Scan{Repo: "o/r", Branch: "main", At: base.Add(time.Duration(i) * time.Minute), Files: i}); err != nil {
			t.Fatal(err)
		}
	}
	all := s.List()
	if len(all) != MaxScans || all[0].Files != MaxScans+4 || all[len(all)-1].Files != 5 {
		t.Fatalf("%d kept, newest %d, oldest %d", len(all), all[0].Files, all[len(all)-1].Files)
	}
	if l := s.Latest(); len(l) != 1 || l[0].Files != MaxScans+4 {
		t.Fatalf("latest: %+v", l)
	}
}

func TestARetryOfTheSameScanReplacesItselfAndRemoveWorks(t *testing.T) {
	s := OpenStore(t.TempDir())
	at := time.Now().UTC()
	s.Put(Scan{ID: "a", Repo: "o/r", Branch: "b", At: at, Files: 1})
	s.Put(Scan{ID: "a", Repo: "o/r", Branch: "b", At: at, Files: 2})
	s.Put(Scan{ID: "b", Repo: "o/r", Branch: "b", At: at.Add(time.Hour), Files: 3})
	if l := s.List(); len(l) != 2 || l[1].Files != 2 {
		t.Fatalf("%+v", l)
	}
	if err := s.Remove("b"); err != nil {
		t.Fatal(err)
	}
	if l := s.Latest(); len(l) != 1 || l[0].ID != "a" {
		t.Fatalf("the next older scan counts again: %+v", l)
	}
}

func TestAnOlderBranchScansFileIsImportedOnce(t *testing.T) {
	dir := t.TempDir()
	old := filepath.Join(dir, "github", "branch-scans.json")
	os.MkdirAll(filepath.Dir(old), 0o700)
	at := time.Date(2026, 11, 2, 0, 0, 0, 0, time.UTC)
	b, _ := json.Marshal([]Scan{
		{Repo: "o/r", Branch: "main", At: at, Files: 9, Applied: []string{"01.x"}, AppliedKnown: true},
		{Repo: "o/r", Branch: "main", At: at.Add(-time.Hour), Files: 8},
	})
	os.WriteFile(old, b, 0o600)
	s := OpenStore(dir)
	l := s.List()
	if len(l) != 2 || l[0].Files != 9 || !l[0].AppliedKnown || l[0].Applied[0] != "01.x" || l[0].ID == "" || l[0].ID == l[1].ID {
		t.Fatalf("%+v", l)
	}
	if _, err := os.Stat(old + ".migrated"); err != nil {
		t.Fatal("the old file must be kept as .migrated")
	}
	if l2 := OpenStore(dir).List(); len(l2) != 2 || fmt.Sprint(l2[0].ID) != l[0].ID {
		t.Fatal("ids must be stable across opens")
	}
}
