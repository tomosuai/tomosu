// Copyright 2026 Tomosu AI Inc and the Tomosu contributors
// SPDX-License-Identifier: AGPL-3.0-only
// Additional terms under AGPL section 7 apply: see ADDITIONAL-TERMS.md.

package indexer

import (
	"reflect"
	"testing"

	"github.com/tomosuai/tomosu/engine/internal/brand"
)

func TestFixMarkers(t *testing.T) {
	p := brand.ProductName
	src := "x = get(u, timeout=10)  # " + p + ": 01.timeout\nretry()  # " + p + ": 17.backoff\ny = 1  # " + p + ": 01.timeout\nz := f() // " + p + ": 22.retry-without-idempotency\n# a comment about " + p + " in general\n"
	got := FixMarkers([]byte(src))
	want := []string{"01.timeout", "17.backoff", "22.retry-without-idempotency"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %v want %v", got, want)
	}
	if FixMarkers([]byte("print('hi')\n")) != nil {
		t.Fatal("no markers, nil")
	}
}
