// Copyright 2026 Tomosu AI Inc and the Tomosu contributors
// SPDX-License-Identifier: AGPL-3.0-only
// Additional terms under AGPL section 7 apply: see ADDITIONAL-TERMS.md.

package main

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// CI side: build packages and push them; engine side: pull them, signed.
func TestIndexPushPullCLI(t *testing.T) {
	_, src := scanFixture(t)
	keys := t.TempDir()
	if _, err := cli(t, "keys", "generate", "--out", keys); err != nil {
		t.Fatal(err)
	}
	pkgDir := filepath.Join(t.TempDir(), "dist")
	if out, err := cli(t, "index", src, "--sign-key", filepath.Join(keys, "signing.json"), "--out", pkgDir, "--commit", "abcdef1234567"); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	bucket := filepath.Join(t.TempDir(), "bucket")
	out, err := cli(t, "index", "push", "--to", "file://"+bucket, pkgDir)
	if err != nil || !strings.Contains(out, "1 uploaded") {
		t.Fatalf("push: %v\n%s", err, out)
	}
	out, err = cli(t, "index", "push", "--to", bucket, pkgDir, "--json")
	if err != nil || !strings.Contains(out, `"unchanged": 1`) {
		t.Fatalf("second push: %v\n%s", err, out)
	}
	engineDir := filepath.Join(t.TempDir(), "indexes")
	out, err = cli(t, "index", "pull", "--from", bucket, "--to", engineDir,
		"--index-key", filepath.Join(keys, "signing.pub.json"), "--require-signed")
	if err != nil || !strings.Contains(out, "1 new") {
		t.Fatalf("pull: %v\n%s", err, out)
	}
	ms, _ := filepath.Glob(filepath.Join(engineDir, "*.manifest.json"))
	if len(ms) != 1 {
		t.Fatalf("pulled %v", ms)
	}
	// A package signed by someone else is rejected with exit code 3.
	other := t.TempDir()
	cli(t, "keys", "generate", "--out", other)
	out, err = cli(t, "index", "pull", "--from", bucket, "--to", t.TempDir(),
		"--index-key", filepath.Join(other, "signing.pub.json"), "--require-signed")
	var ce codeError
	if !errors.As(err, &ce) || ce.code != 3 || !strings.Contains(out, "rejected") {
		t.Fatalf("foreign key pull: %v\n%s", err, out)
	}
	// Missing credentials are reported before anything is sent.
	for _, k := range []string{"AWS_ACCESS_KEY_ID", "AWS_SECRET_ACCESS_KEY", "AWS_WEB_IDENTITY_TOKEN_FILE", "AWS_ROLE_ARN"} {
		t.Setenv(k, "")
	}
	if _, err := cli(t, "index", "push", "--to", "s3://bucket", pkgDir); err == nil || !strings.Contains(err.Error(), "credentials") {
		t.Fatalf("push without credentials: %v", err)
	}
}

// `index push` and `index pull` are subcommands. A config.yaml in the working
// folder, which plain `index` reads, must not turn them into paths or flags:
// they are recognized before any flag is parsed. (This broke once when two
// changes to runIndex were merged.)
func TestIndexSubcommandsAreRecognizedEvenWithAConfigPresent(t *testing.T) {
	_, src := scanFixture(t)
	dir := t.TempDir()
	t.Chdir(dir)
	t.Setenv("TOMOSU_CONFIG", "")
	if err := os.WriteFile("config.yaml", []byte("version: 1\npath: "+src+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	pkgDir := filepath.Join(t.TempDir(), "dist")
	if out, err := cli(t, "index", "--pack", "--out", pkgDir, "--commit", "abcdef1234567"); err != nil {
		t.Fatalf("plain index must still read the config's path: %v\n%s", err, out)
	}
	bucket := filepath.Join(t.TempDir(), "bucket")
	out, err := cli(t, "index", "push", "--to", bucket, pkgDir)
	if err != nil || !strings.Contains(out, "1 uploaded") {
		t.Fatalf("push must be dispatched, not parsed as a path: %v\n%s", err, out)
	}
	engineDir := filepath.Join(t.TempDir(), "indexes")
	out, err = cli(t, "index", "pull", "--from", bucket, "--to", engineDir)
	if err != nil || !strings.Contains(out, "1 new") {
		t.Fatalf("pull must be dispatched too: %v\n%s", err, out)
	}
}
