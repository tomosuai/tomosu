// Copyright 2026 Tomosu AI Inc and the Tomosu contributors
// SPDX-License-Identifier: AGPL-3.0-only
// Additional terms under AGPL section 7 apply: see ADDITIONAL-TERMS.md.

package accesskeys

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestCreateCheckRevoke(t *testing.T) {
	dir := t.TempDir()
	s := Open(dir)
	if s.Any() {
		t.Fatal("new store has keys")
	}
	if _, _, err := s.Create("  ", "me"); err != ErrName {
		t.Fatalf("empty name: %v", err)
	}
	sec, k, err := s.Create("CI", "octo")
	if err != nil || !strings.HasPrefix(sec, "ak_") || k.Prefix != sec[:9] || k.CreatedBy != "octo" {
		t.Fatalf("create: %q %+v %v", sec, k, err)
	}
	var stored string
	s.db.QueryRow(`SELECT group_concat(data) FROM access_keys`).Scan(&stored)
	if stored == "" || strings.Contains(stored, sec) {
		t.Fatal("the secret must never be stored")
	}
	if st, _ := os.Stat(s.db.Path()); st.Mode().Perm() != 0o600 {
		t.Fatalf("file mode %v", st.Mode())
	}
	if got, ok := s.Check(sec); !ok || got.Name != "CI" || got.LastUsed == nil {
		t.Fatalf("check: %+v %v", got, ok)
	}
	for _, bad := range []string{"", sec + "x", "ak_nope", strings.TrimPrefix(sec, "ak_")} {
		if _, ok := s.Check(bad); ok {
			t.Fatalf("accepted %q", bad)
		}
	}
	// Another process (the CLI) sees and changes the same file.
	other := Open(dir)
	if l := other.List(); len(l) != 1 || l[0].ID != k.ID {
		t.Fatalf("list: %+v", l)
	}
	if _, ok, err := other.Revoke("ci"); !ok || err != nil {
		t.Fatalf("revoke by name: %v %v", ok, err)
	}
	if _, ok := s.Check(sec); ok {
		t.Fatal("a revoked key still works in the running engine")
	}
	if s.Any() {
		t.Fatal("keys left")
	}
	if _, ok, _ := s.Revoke("missing"); ok {
		t.Fatal("revoked a missing key")
	}
}

func TestRevokeAmbiguousName(t *testing.T) {
	s := Open(t.TempDir())
	_, a, _ := s.Create("ci", "x")
	_, _, _ = s.Create("CI", "x")
	if _, _, err := s.Revoke("ci"); err == nil {
		t.Fatal("ambiguous name revoked")
	}
	if _, ok, _ := s.Revoke(a.ID); !ok {
		t.Fatal("revoke by id")
	}
}

func TestAnOlderKeysFileIsImportedOnce(t *testing.T) {
	dir := t.TempDir()
	os.WriteFile(filepath.Join(dir, FileName), []byte(`[{"id":"abc","name":"CI","prefix":"ak_xxxxxx","hash":"h","created":"2026-11-01T00:00:00Z","created_by":"me"}]`), 0o600)
	s := Open(dir)
	if l := s.List(); len(l) != 1 || l[0].ID != "abc" || l[0].Name != "CI" {
		t.Fatalf("%+v", l)
	}
	if _, err := os.Stat(filepath.Join(dir, FileName+".migrated")); err != nil {
		t.Fatal("the old file must be kept as .migrated")
	}
}

// Review C7: keys have a scope and may expire; keys made before scopes are
// admin keys, so nothing changes for them.
func TestScopesAndExpiry(t *testing.T) {
	st := Open(t.TempDir())
	if _, _, err := st.CreateWith("x", "t", "superuser", nil); err != ErrScope {
		t.Fatalf("unknown scope: %v", err)
	}
	past := time.Now().Add(-time.Hour)
	if _, _, err := st.CreateWith("x", "t", ScopeRead, &past); err == nil {
		t.Fatal("an expiry in the past must be refused")
	}
	sec, k, err := st.CreateWith("ci", "t", ScopeRead, nil)
	if err != nil || k.Scope != ScopeRead {
		t.Fatalf("read key: %+v %v", k, err)
	}
	if p, ok := st.Check(sec); !ok || p.Scope != ScopeRead {
		t.Fatalf("check: %+v %v", p, ok)
	}
	old, legacy, _ := st.Create("legacy", "t")
	if _, ok := st.Check(old); !ok || legacy.Scope != ScopeAdmin {
		t.Fatalf("Create makes admin keys: %+v", legacy)
	}
	soon := time.Now().Add(50 * time.Millisecond)
	sec2, k2, _ := st.CreateWith("temp", "t", ScopeWrite, &soon)
	time.Sleep(80 * time.Millisecond)
	if _, ok := st.Check(sec2); ok || st.Has(k2.ID) {
		t.Fatal("an expired key must stop working")
	}
	for _, c := range []struct {
		have, need string
		ok         bool
	}{{ScopeRead, ScopeRead, true}, {ScopeRead, ScopeWrite, false}, {ScopeWrite, ScopeWrite, true}, {ScopeWrite, ScopeAdmin, false}, {ScopeAdmin, ScopeAdmin, true}, {"", ScopeAdmin, true}} {
		if Allows(c.have, c.need) != c.ok {
			t.Errorf("Allows(%q, %q) != %v", c.have, c.need, c.ok)
		}
	}
	if e, err := ParseExpiry("30d", time.Date(2027, 1, 1, 0, 0, 0, 0, time.UTC)); err != nil || !e.Equal(time.Date(2027, 1, 31, 0, 0, 0, 0, time.UTC)) {
		t.Errorf("30d = %v %v", e, err)
	}
	if e, _ := ParseExpiry("never", time.Now()); e != nil {
		t.Error("never must not expire")
	}
	if _, err := ParseExpiry("soonish", time.Now()); err == nil {
		t.Error("nonsense expiry accepted")
	}
}
