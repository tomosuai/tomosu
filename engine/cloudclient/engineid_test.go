// Copyright 2026 Tomosu AI Inc and the Tomosu contributors
// SPDX-License-Identifier: AGPL-3.0-only
// Additional terms under AGPL section 7 apply: see ADDITIONAL-TERMS.md.

package cloudclient

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

func TestEngineIDSameFolderSameID(t *testing.T) {
	dir := t.TempDir()
	a, b := EngineID("sys-1", dir), EngineID("sys-1", dir)
	if a == "" || a != b {
		t.Fatalf("one folder on one computer must give one id: %q %q", a, b)
	}
	if !regexp.MustCompile(`^[0-9a-f]{32}$`).MatchString(a) {
		t.Fatalf("engine id is 32 hex characters: %q", a)
	}
}

func TestEngineIDAnotherFolderAnotherID(t *testing.T) {
	a, b := EngineID("sys-1", t.TempDir()), EngineID("sys-1", t.TempDir())
	if a == b {
		t.Fatalf("two folders on one computer must differ: %q", a)
	}
}

func TestEngineIDAnotherComputerAnotherID(t *testing.T) {
	dir := t.TempDir()
	if EngineID("sys-1", dir) == EngineID("sys-2", dir) {
		t.Fatal("the same folder path on another computer must give another id")
	}
}

func TestEngineIDFollowsSymlinksAndSpelling(t *testing.T) {
	dir := t.TempDir()
	link := filepath.Join(t.TempDir(), "link")
	if err := os.Symlink(dir, link); err != nil {
		t.Skip("no symlinks here:", err)
	}
	want := EngineID("sys-1", dir)
	if got := EngineID("sys-1", link); got != want {
		t.Fatalf("a symlink to the folder is the same folder: %q vs %q", got, want)
	}
	if got := EngineID("sys-1", filepath.Join(dir, "sub", "..")); got != want {
		t.Fatalf("an unclean path is the same folder: %q vs %q", got, want)
	}
}

func TestEngineIDCaseOnlyWhereTheFileSystemIgnoresIt(t *testing.T) {
	if engineIDFor("darwin", "k", "/Tmp/Repo") != engineIDFor("darwin", "k", "/tmp/repo") {
		t.Fatal("macOS ignores case in file names")
	}
	if engineIDFor("linux", "k", "/Tmp/Repo") == engineIDFor("linux", "k", "/tmp/repo") {
		t.Fatal("Linux keeps case")
	}
}

func TestEngineIDNeverContainsThePath(t *testing.T) {
	// A folder name a hex id can never contain by chance (t.TempDir's own "001" sometimes appeared in the hash).
	dir := filepath.Join(t.TempDir(), "engine-data-folder")
	if id := EngineID("sys-1", dir); strings.Contains(id, filepath.Base(dir)) || EngineID("", dir) != "" || EngineID("sys-1", "") != "" {
		t.Fatalf("the id must not carry the path, and empty inputs name nothing: %q", id)
	}
}
