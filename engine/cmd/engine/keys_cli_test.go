// Copyright 2026 Tomosu AI Inc and the Tomosu contributors
// SPDX-License-Identifier: AGPL-3.0-only
// Additional terms under AGPL section 7 apply: see ADDITIONAL-TERMS.md.

package main

import (
	"bytes"
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"

	"github.com/tomosuai/tomosu/engine/state"
)

func TestAccessKeysFromTheCLI(t *testing.T) {
	data := filepath.Join(t.TempDir(), "data")
	var out, errw bytes.Buffer
	if err := run([]string{"keys", "create", "--data-dir", data, "--name", "CI", "--json"}, &out, &errw); err != nil {
		t.Fatalf("create: %v %s", err, errw.String())
	}
	var made struct{ Key, ID, Name string }
	if err := json.Unmarshal(out.Bytes(), &made); err != nil || !strings.HasPrefix(made.Key, "ak_") || made.Name != "CI" {
		t.Fatalf("create output: %s", out.String())
	}
	db, err := state.Open(data)
	if err != nil {
		t.Fatal(err)
	}
	var stored string
	db.QueryRow(`SELECT group_concat(data) FROM access_keys`).Scan(&stored)
	if stored == "" || strings.Contains(stored, made.Key) {
		t.Fatal("the key must be stored as a hash only")
	}
	out.Reset()
	if err := run([]string{"keys", "list", "--data-dir", data}, &out, &errw); err != nil || !strings.Contains(out.String(), made.ID) || strings.Contains(out.String(), made.Key) {
		t.Fatalf("list: %v %s", err, out.String())
	}
	out.Reset()
	if err := run([]string{"keys", "revoke", "--data-dir", data, made.ID}, &out, &errw); err != nil || !strings.Contains(out.String(), "Revoked") {
		t.Fatalf("revoke: %v %s", err, out.String())
	}
	if err := run([]string{"keys", "revoke", "--data-dir", data, made.ID}, &out, &errw); err == nil {
		t.Fatal("revoking twice must fail")
	}
	if err := run([]string{"keys", "create", "--data-dir", data}, &out, &errw); err == nil {
		t.Fatal("a key needs a name")
	}
}
