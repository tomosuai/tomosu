package accesskeys

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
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
	b, _ := os.ReadFile(filepath.Join(dir, FileName))
	if strings.Contains(string(b), sec) {
		t.Fatal("the secret must never be stored")
	}
	if st, _ := os.Stat(filepath.Join(dir, FileName)); st.Mode().Perm() != 0o600 {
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
