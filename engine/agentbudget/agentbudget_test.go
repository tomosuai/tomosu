// Copyright 2026 Tomosu AI Inc and the Tomosu contributors
// SPDX-License-Identifier: AGPL-3.0-only
// Additional terms under AGPL section 7 apply: see ADDITIONAL-TERMS.md.

package agentbudget

import (
	"testing"
	"time"
)

func TestTakeStopsAtTheCapsAndResetsAtMidnight(t *testing.T) {
	now := time.Date(2026, 11, 28, 23, 50, 0, 0, time.Local)
	b := New(func() time.Time { return now })
	l := Limits{Calls: 2}
	if !b.Take(100, l) || !b.Take(100, l) {
		t.Fatal("the first two requests fit")
	}
	if b.Take(100, l) {
		t.Fatal("a third request went over llm.max_daily_calls")
	}
	st := b.Status(l)
	if !st.Exhausted || st.Calls != 2 || st.Tokens != 200 {
		t.Fatalf("status = %+v", st)
	}
	if want := time.Date(2026, 11, 29, 0, 0, 0, 0, time.Local); !st.ResumeAt.Equal(want) {
		t.Errorf("resumes at %v, want %v", st.ResumeAt, want)
	}
	now = now.Add(15 * time.Minute) // past midnight
	if !b.Take(100, l) {
		t.Fatal("the budget did not start again on a new day")
	}
}

func TestTokenCapAndNoCap(t *testing.T) {
	b := New(nil)
	if !b.Take(900, Limits{Tokens: 1000}) || b.Take(200, Limits{Tokens: 1000}) {
		t.Fatal("llm.max_daily_tokens not applied")
	}
	for i := 0; i < 500; i++ {
		if !b.Take(1000, Limits{}) {
			t.Fatal("0 means no cap")
		}
	}
	var none *Budget
	if !none.Take(1, Limits{Calls: 1}) {
		t.Fatal("a nil budget allows everything")
	}
}

// The count lives in the data folder, so a restart (a new Budget on the same
// folder) does not reset it.
func TestCountSurvivesARestart(t *testing.T) {
	dir := t.TempDir()
	l := Limits{Calls: 3}
	a := Open(dir)
	a.Take(10, l)
	a.Take(10, l)
	opensMu.Lock()
	delete(opens, dir) // as if the process had restarted
	opensMu.Unlock()
	b := Open(dir)
	if st := b.Status(l); st.Calls != 2 {
		t.Fatalf("after a restart calls = %d, want 2", st.Calls)
	}
	if !b.Take(10, l) || b.Take(10, l) {
		t.Fatal("the cap should allow exactly one more")
	}
}
