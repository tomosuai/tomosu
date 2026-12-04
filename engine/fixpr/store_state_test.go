// Copyright 2026 Tomosu AI Inc and the Tomosu contributors
// SPDX-License-Identifier: AGPL-3.0-only
// Additional terms under AGPL section 7 apply: see ADDITIONAL-TERMS.md.

package fixpr

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestAnOlderJSONFileIsImportedOnceAndKept(t *testing.T) {
	dir := t.TempDir()
	old := filepath.Join(dir, "github", "fix-prs.json")
	os.MkdirAll(filepath.Dir(old), 0o700)
	at := time.Date(2026, 11, 1, 10, 0, 0, 0, time.UTC)
	b, _ := json.Marshal([]Record{{FindingID: "f1", Repo: "o/r", Number: 7, State: StateOpen, OpenedAt: at, FixSource: "template"}})
	os.WriteFile(old, b, 0o600)

	s := OpenStore(dir)
	rs, err := s.List()
	if err != nil || len(rs) != 1 || rs[0].Number != 7 || !rs[0].OpenedAt.Equal(at) || rs[0].FixSource != "template" {
		t.Fatalf("%+v %v", rs, err)
	}
	if _, err := os.Stat(old + ".migrated"); err != nil {
		t.Fatal("the old file must be kept as .migrated")
	}
	// A second open does not import again.
	s = OpenStore(dir)
	if rs, _ := s.List(); len(rs) != 1 {
		t.Fatalf("%d records after reopening", len(rs))
	}
}

func TestAPullRequestSharedByFindingsStaysOneRowPerFinding(t *testing.T) {
	s := OpenStore(t.TempDir())
	at := time.Now().UTC()
	s.Put(Record{FindingID: "a", Repo: "o/r", Number: 1, State: StateOpen, OpenedAt: at})
	if isNew, _ := s.Put(Record{FindingID: "b", Repo: "o/r", Number: 1, State: StateOpen, OpenedAt: at}); !isNew {
		t.Fatal("a second finding in the same pull request is a new record")
	}
	if isNew, _ := s.Put(Record{FindingID: "a", Repo: "o/r", Number: 1, State: StateMerged, OpenedAt: at.Add(time.Hour)}); isNew {
		t.Fatal("the same finding updates its record")
	}
	rs, _ := s.List()
	if len(rs) != 2 {
		t.Fatalf("%d records", len(rs))
	}
	if got := s.ForFinding("a"); got == nil || got.State != StateMerged || !got.OpenedAt.Equal(at) {
		t.Fatalf("%+v: the first opened time must be kept", got)
	}
}
