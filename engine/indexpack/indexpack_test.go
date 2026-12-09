// Copyright 2026 Tomosu AI Inc and the Tomosu contributors
// SPDX-License-Identifier: AGPL-3.0-only
// Additional terms under AGPL section 7 apply: see ADDITIONAL-TERMS.md.

package indexpack

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/tomosuai/tomosu/engine/bundle"
	"github.com/tomosuai/tomosu/engine/indexer"
)

func sample() *indexer.Index {
	return &indexer.Index{SchemaVersion: indexer.SchemaVersion, Repo: "https://github.com/acme/shop.git", Commit: "0123456789abcdef0123",
		Services: []string{"shop"}, Files: []indexer.File{{Path: "a.py", Language: "python", Facts: map[string]any{},
			Sites: []indexer.Site{{Kind: "call", Line: 1, EndLine: 1, Facts: map[string]any{"callee": "requests.get"}}}}}}
}

func keys(t *testing.T) (bundle.Signer, bundle.Keyring) {
	t.Helper()
	dir := t.TempDir()
	k, err := bundle.GenerateKey()
	if err != nil {
		t.Fatal(err)
	}
	priv := filepath.Join(dir, "priv.json")
	if err := bundle.WriteJSON(priv, k, 0o600); err != nil {
		t.Fatal(err)
	}
	pub := *k
	pub.PrivateKey = ""
	pubPath := filepath.Join(dir, "pub.json")
	if err := bundle.WriteJSON(pubPath, pub, 0o644); err != nil {
		t.Fatal(err)
	}
	s, err := bundle.LoadSigner(priv)
	if err != nil {
		t.Fatal(err)
	}
	kr, err := bundle.LoadKeyring(pubPath)
	if err != nil {
		t.Fatal(err)
	}
	return s, kr
}

func TestStem(t *testing.T) {
	for repo, want := range map[string]string{
		"https://github.com/acme/shop.git": "acme-shop@0123456789ab",
		"git@github.com:acme/shop.git":     "acme-shop@0123456789ab",
		"shop":                             "shop@0123456789ab",
		"":                                 "index@0123456789ab",
	} {
		idx := sample()
		idx.Repo = repo
		if got := Stem(idx); got != want {
			t.Errorf("Stem(%q) = %q, want %q", repo, got, want)
		}
	}
}

func TestRoundTripAndStableBytes(t *testing.T) {
	dir := t.TempDir()
	mp, m, err := Write(dir, sample(), nil, "test", time.Unix(0, 0))
	if err != nil {
		t.Fatal(err)
	}
	if filepath.Base(mp) != "acme-shop@0123456789ab.manifest.json" || m.Files != 1 || m.Sites != 1 || m.Languages[0] != "python" {
		t.Fatalf("manifest %s = %+v", mp, m)
	}
	idx, _, err := Load(mp, Options{})
	if err != nil || idx.Commit != sample().Commit {
		t.Fatalf("Load = %v, %v", idx, err)
	}
	// The data file alone loads through its manifest.
	if _, got, err := Load(filepath.Join(dir, m.Data.Name), Options{}); err != nil || got == nil {
		t.Fatalf("Load(data) = %v, %v", got, err)
	}
	// Same index, same bytes: pushing a commit twice is idempotent.
	d1, _, _ := Pack(sample(), nil, "test", time.Unix(0, 0))
	d2, _, _ := Pack(sample(), nil, "test", time.Unix(99, 0))
	if string(d1) != string(d2) {
		t.Error("packed bytes depend on the time")
	}
}

func TestTamperedDataRejected(t *testing.T) {
	dir := t.TempDir()
	_, m, err := Write(dir, sample(), nil, "test", time.Now())
	if err != nil {
		t.Fatal(err)
	}
	dp := filepath.Join(dir, m.Data.Name)
	b, _ := os.ReadFile(dp)
	b[len(b)-5] ^= 0xff
	os.WriteFile(dp, b, 0o644)
	if _, _, err := Load(dp, Options{}); !errors.Is(err, ErrDigest) {
		t.Fatalf("tampered data: %v", err)
	}
	os.WriteFile(dp, b[:len(b)/2], 0o644)
	if _, _, err := Load(dp, Options{}); !errors.Is(err, ErrDigest) {
		t.Fatalf("truncated data: %v", err)
	}
}

func TestSignatures(t *testing.T) {
	signer, kr := keys(t)
	_, otherKR := keys(t)
	dir := t.TempDir()
	mp, m, err := Write(dir, sample(), signer, "test", time.Now())
	if err != nil {
		t.Fatal(err)
	}
	if m.Signature == nil {
		t.Fatal("not signed")
	}
	if _, _, err := Load(mp, Options{Keyring: kr, RequireSigned: true}); err != nil {
		t.Fatalf("signed load: %v", err)
	}
	if _, _, err := Load(mp, Options{Keyring: otherKR, RequireSigned: true}); !errors.Is(err, bundle.ErrUntrustedKey) {
		t.Fatalf("wrong key: %v", err)
	}
	// A swapped manifest (an attacker's data with the old signature) fails.
	evil := sample()
	evil.Commit = "ffffffffffffffffffff"
	data, em, _ := Pack(evil, nil, "x", time.Now())
	em.Signature = m.Signature
	em.Data.Name = m.Data.Name
	if _, err := Open(data, em, Options{Keyring: kr, RequireSigned: true}); err == nil {
		t.Fatal("swapped data accepted")
	}
	// Unsigned packages and plain JSON are refused when signatures are required.
	udir := t.TempDir()
	ump, _, _ := Write(udir, sample(), nil, "test", time.Now())
	if _, _, err := Load(ump, Options{Keyring: kr, RequireSigned: true}); !errors.Is(err, ErrUnsigned) {
		t.Fatalf("unsigned: %v", err)
	}
	jp := filepath.Join(udir, "plain.json")
	b, _ := json.Marshal(sample())
	os.WriteFile(jp, b, 0o644)
	if _, _, err := Load(jp, Options{RequireSigned: true}); !errors.Is(err, ErrUnsigned) {
		t.Fatalf("plain json with signatures required: %v", err)
	}
}

func TestLegacyJSONStillLoads(t *testing.T) {
	jp := filepath.Join(t.TempDir(), "code-index.json")
	b, _ := json.Marshal(sample())
	os.WriteFile(jp, b, 0o644)
	idx, m, err := Load(jp, Options{})
	if err != nil || m != nil || idx.Repo != sample().Repo {
		t.Fatalf("legacy load = %v %v %v", idx, m, err)
	}
	bad := sample()
	bad.SchemaVersion = 999
	b, _ = json.Marshal(bad)
	os.WriteFile(jp, b, 0o644)
	if _, _, err := Load(jp, Options{}); !errors.Is(err, ErrSchema) {
		t.Fatalf("schema: %v", err)
	}
}

func TestManifestRejectsUnsafeDataName(t *testing.T) {
	_, m, _ := Pack(sample(), nil, "x", time.Now())
	m.Data.Name = "../../etc/passwd.json.gz"
	b, _ := m.Encode()
	if _, err := ParseManifest(b); err == nil {
		t.Fatal("unsafe data name accepted")
	}
}

// Review C2 and C3: the size limit is configurable, and an index whose file
// paths could leave the repository is refused.
func TestLimitsAndUnsafePaths(t *testing.T) {
	defer SetMaxBytes(0)
	if MaxBytes() != DefaultMaxBytes {
		t.Fatalf("default limit = %d", MaxBytes())
	}
	SetMaxBytes(1 << 40)
	if MaxBytes() != MaxIndexBytes {
		t.Fatalf("limit must be capped at MaxIndexBytes, got %d", MaxBytes())
	}
	SetMaxBytes(0)
	for _, p := range []string{"../etc/passwd", "/abs/path.py", `a\b.py`, "a/../../b.py", "C:/x.py"} {
		idx := &indexer.Index{SchemaVersion: indexer.SchemaVersion, Files: []indexer.File{{Path: p}}}
		if err := Check(idx); err == nil {
			t.Errorf("path %q accepted", p)
		}
	}
	if err := Check(&indexer.Index{Files: []indexer.File{{Path: "src/app.py"}}, Skipped: []indexer.Skip{{Path: "../x"}}}); err == nil {
		t.Error("unsafe skipped path accepted")
	}
	if err := Check(&indexer.Index{Files: []indexer.File{{Path: "src/app.py"}}}); err != nil {
		t.Errorf("safe index refused: %v", err)
	}
}

func TestOversizedIndexRefused(t *testing.T) {
	defer SetMaxBytes(0)
	idx := &indexer.Index{SchemaVersion: indexer.SchemaVersion, Repo: "r", Commit: "1111111", Files: []indexer.File{{Path: "a.py", Language: "python"}}}
	data, m, err := Pack(idx, nil, "t", time.Now())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := Open(data, m, Options{}); err != nil {
		t.Fatalf("small index: %v", err)
	}
	SetMaxBytes(10) // bytes
	if _, err := Open(data, m, Options{}); err == nil || !strings.Contains(err.Error(), "run.index_max_mb") {
		t.Fatalf("want a size refusal naming the setting, got %v", err)
	}
}
