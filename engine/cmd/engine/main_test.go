// Copyright 2026 Tomosu AI Inc and the Tomosu contributors
// SPDX-License-Identifier: AGPL-3.0-only
// Additional terms under AGPL section 7 apply: see ADDITIONAL-TERMS.md.

package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func cli(t *testing.T, args ...string) (string, error) {
	t.Helper()
	var out, errw bytes.Buffer
	err := run(args, &out, &errw)
	return out.String() + errw.String(), err
}

// End to end: generate a dev key, validate the catalogue, bundle, verify, then
// detect tampering.
func TestBundleWorkflow(t *testing.T) {
	dir := t.TempDir()
	keys := filepath.Join(dir, "keys")
	rulesDir := filepath.Join("..", "..", "..", "rules")
	if _, err := cli(t, "keys", "generate", "--out", keys); err != nil {
		t.Fatal(err)
	}
	if out, err := cli(t, "rules", "validate", rulesDir); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	b := filepath.Join(dir, "rules-dev.json")
	if out, err := cli(t, "rules", "bundle", "--rules", rulesDir, "--version", "dev-1",
		"--key", filepath.Join(keys, "signing.json"), "--out", b); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	out, err := cli(t, "rules", "verify", "--pubkey", filepath.Join(keys, "signing.pub.json"), b)
	if err != nil || !strings.Contains(out, "OK") {
		t.Fatalf("verify: %v %s", err, out)
	}
	data, _ := os.ReadFile(b)
	os.WriteFile(b, bytes.Replace(data, []byte("candidate"), []byte("active   "), 1), 0o644)
	if _, err := cli(t, "rules", "verify", "--pubkey", filepath.Join(keys, "signing.pub.json"), b); err == nil {
		t.Fatal("tampered bundle must fail verification")
	}
}

func TestRulesNewScaffoldsAPassingSkeletonShape(t *testing.T) {
	dir := t.TempDir()
	if _, err := cli(t, "rules", "new", "99.example", "--dir", dir); err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{"check.yaml", "tests/positive", "tests/negative"} {
		if _, err := os.Stat(filepath.Join(dir, "99.example", p)); err != nil {
			t.Error(err)
		}
	}
	// Without examples the harness must fail the new check.
	if _, err := cli(t, "rules", "test", dir); err == nil {
		t.Fatal("a check without examples must not pass")
	}
}
