// Copyright 2026 Tomosu AI Inc and the Tomosu contributors
// SPDX-License-Identifier: AGPL-3.0-only
// Additional terms under AGPL section 7 apply: see ADDITIONAL-TERMS.md.

package graph

import (
	"fmt"
	"testing"
	"time"
)

// A database operation called from two endpoints has one stored link, from
// whichever caller linked it; the clue for one endpoint's failing calls must
// point at that endpoint, not at the other caller's code.
func TestCallCluesSharedCallee(t *testing.T) {
	st, _, _ := setup(t)
	minute := time.Now().Unix() / 60
	exec := func(q string, args ...any) {
		t.Helper()
		if _, err := st.db.Exec(q, args...); err != nil {
			t.Fatal(err)
		}
	}
	exec(`INSERT INTO operations(id, service_id, kind, system, name, peer) VALUES (1, 1, 'server', '', 'POST /orders', ''),
		(2, 1, 'server', '', 'POST /signup', ''), (3, 1, 'client', 'postgresql', 'INSERT', 'postgresql'), (4, 1, 'client', 'redis', 'GET', 'redis')`)
	edge := func(caller, callee, calls, errs int) {
		exec(`INSERT INTO edge_minutes(caller_op, callee_op, minute, parents, calls, errors, timeouts, refused, dns, c429, c5xx, sum_ms, err_sum_ms, max_ms,
			buckets, repeat_parents, fast_retries, max_per_request) VALUES (?, ?, ?, 1, ?, ?, 0, 0, 0, 0, 0, 10, 0, 1, '', 0, 0, 1)`, caller, callee, minute, calls, errs)
	}
	edge(1, 3, 10, 6) // /orders -> INSERT, failing
	edge(2, 3, 10, 5) // /signup -> the same INSERT
	edge(1, 4, 10, 1) // /orders -> a cache only it calls
	var got []string
	add := func(kind, subject string, weight float64, detail string) error {
		got = append(got, subject)
		return nil
	}
	if err := st.callClues(1, minute-1, add); err != nil {
		t.Fatal(err)
	}
	want := []string{"op:1", "op:4"} // the shared INSERT points at /orders itself; the cache call keeps its own link
	if fmt.Sprint(got) != fmt.Sprint(want) {
		t.Errorf("clue subjects %v, want %v", got, want)
	}
}
