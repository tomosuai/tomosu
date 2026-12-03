// Copyright 2026 Tomosu AI Inc and the Tomosu contributors
// SPDX-License-Identifier: AGPL-3.0-only
// Additional terms under AGPL section 7 apply: see ADDITIONAL-TERMS.md.

package transfer

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestWriteSetRoundTrip(t *testing.T) {
	dir := t.TempDir()
	data, sig := []byte(`{"bundle":1}`), []byte(`{"sig":1}`)
	m := New("rules.json", data, sig, BundleInfo{Channel: "community", Version: "v1", Digest: Sum(data)}, time.Now())
	mp, err := WriteSet(dir, "rules.json", data, sig, m)
	if err != nil {
		t.Fatal(err)
	}
	got, err := Read(mp)
	if err != nil {
		t.Fatal(err)
	}
	if err := got.CheckData(RoleBundle, data); err != nil {
		t.Fatal(err)
	}
	if err := got.CheckData(RoleSignature, sig); err != nil {
		t.Fatal(err)
	}
	if err := got.CheckData(RoleBundle, []byte(`{"bundle":2}`)); !errors.Is(err, ErrChecksum) {
		t.Fatalf("want checksum error, got %v", err)
	}
	if err := got.CheckData(RoleBundle, data[:3]); !errors.Is(err, ErrIncomplete) {
		t.Fatalf("want incomplete error, got %v", err)
	}
	// No temporary files are left behind.
	ents, _ := os.ReadDir(dir)
	if len(ents) != 3 {
		t.Fatalf("want 3 files, got %d", len(ents))
	}
}

func TestManifestRejectsUnsafeNames(t *testing.T) {
	for _, name := range []string{"../evil.json", "/etc/passwd", ".hidden", "a/b.json"} {
		m := New("ok.json", []byte("x"), []byte("y"), BundleInfo{}, time.Now())
		m.Files[0].Name = name
		b, _ := m.Encode()
		if _, err := Parse(b); !errors.Is(err, ErrManifest) {
			t.Errorf("%q: want manifest error, got %v", name, err)
		}
	}
	if _, err := WriteSet(t.TempDir(), filepath.Join("x", "y.json"), nil, nil, &Manifest{}); err == nil {
		t.Error("WriteSet must refuse a path as a bundle name")
	}
}

func TestParseRejectsUnknownFieldsAndSchema(t *testing.T) {
	if _, err := Parse([]byte(`{"schema_version":1,"surprise":true}`)); err == nil {
		t.Error("unknown field accepted")
	}
	m := New("a.json", []byte("x"), []byte("y"), BundleInfo{}, time.Now())
	m.SchemaVersion = 99
	b, _ := m.Encode()
	if _, err := Parse(b); err == nil {
		t.Error("unknown schema accepted")
	}
}
