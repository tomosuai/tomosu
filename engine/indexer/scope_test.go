// Copyright 2026 Tomosu AI Inc and the Tomosu contributors
// SPDX-License-Identifier: AGPL-3.0-only
// Additional terms under AGPL section 7 apply: see ADDITIONAL-TERMS.md.

package indexer

import "testing"

func TestScopeLookup(t *testing.T) {
	mod, fn := NewScope(), NewScope()
	mod.BindLiteral("TIMEOUT", int64(30))
	mod.BindLiteral("RETRIES", int64(3))
	mod.BindLiteral("RETRIES", int64(4))
	fn.Bind("TIMEOUT") // a parameter shadows the module constant
	fn.BindLiteral("n", int64(7))
	if v, ok := Lookup([]*Scope{mod}, "TIMEOUT"); !ok || v != int64(30) {
		t.Errorf("module TIMEOUT = %v %v", v, ok)
	}
	if _, ok := Lookup([]*Scope{mod, fn}, "TIMEOUT"); ok {
		t.Error("shadowed name resolved to the outer constant")
	}
	if _, ok := Lookup([]*Scope{mod}, "RETRIES"); ok {
		t.Error("name assigned twice resolved")
	}
	if v, ok := Lookup([]*Scope{mod, fn}, "n"); !ok || v != int64(7) {
		t.Errorf("n = %v %v", v, ok)
	}
	if _, ok := Lookup([]*Scope{mod, fn}, "missing"); ok {
		t.Error("unbound name resolved")
	}
}
