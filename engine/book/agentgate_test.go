// Copyright 2026 Tomosu AI Inc and the Tomosu contributors
// SPDX-License-Identifier: AGPL-3.0-only
// Additional terms under AGPL section 7 apply: see ADDITIONAL-TERMS.md.

package book

import (
	"context"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/tomosuai/tomosu/engine/codestore"
	"github.com/tomosuai/tomosu/engine/finding"
)

// gated is a book whose agent drafts fixes and counts the requests, under
// the schedule g returns, with a clock the test moves.
type gated struct {
	*Book
	mu    sync.Mutex
	calls int
	now   time.Time
	g     AgentGate
}

func newGated(t *testing.T, g AgentGate) *gated {
	t.Helper()
	x := &gated{now: time.Date(2026, 11, 28, 10, 0, 0, 0, time.Local), g: g}
	x.Book = New(Config{Sources: map[string]string{"demo/partners": "/src"}, Code: indexed(t),
		Now:       func() time.Time { x.mu.Lock(); defer x.mu.Unlock(); return x.now },
		AgentGate: func() AgentGate { x.mu.Lock(); defer x.mu.Unlock(); return x.g },
		Draft: func(_ context.Context, _ *codestore.Entry, _ string, fs []finding.Finding) []finding.Finding {
			x.mu.Lock()
			x.calls++
			x.mu.Unlock()
			out := append([]finding.Finding(nil), fs...)
			for i := range out {
				out[i].Fix = &finding.Fix{Kind: finding.FixAIDraft, Patch: "--- a\n+++ b\n", Safety: []string{"parses"}}
			}
			return out
		}})
	return x
}

func (x *gated) count() int { x.mu.Lock(); defer x.mu.Unlock(); return x.calls }

func (x *gated) advance(d time.Duration) { x.mu.Lock(); x.now = x.now.Add(d); x.mu.Unlock() }

// settle runs passes until no draft is in flight.
func (x *gated) settle(t *testing.T, fs ...finding.Finding) []finding.Finding {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for {
		x.agentPass(append([]finding.Finding(nil), fs...))
		x.mu.Lock()
		busy := len(x.Book.inflight) > 0
		x.mu.Unlock()
		if !busy {
			return x.agentPass(append([]finding.Finding(nil), fs...))
		}
		if time.Now().After(deadline) {
			t.Fatal("the agent never finished")
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func cause(id, severityCheck string, signals ...string) finding.Finding {
	return finding.Finding{ID: id, CheckID: severityCheck, Category: strings.SplitN(severityCheck, ".", 2)[0], Origin: finding.OriginBoth, Weight: 0.9,
		Location:      finding.Location{Repo: "demo/partners", Commit: "c1", File: "app.py", StartLine: 20, Symbol: "charge"},
		Fix:           &finding.Fix{Kind: finding.FixGuidance, Guidance: "set a timeout"},
		Investigation: &finding.Investigation{Signals: signals}}
}

func TestManualScheduleWaitsToBeAsked(t *testing.T) {
	x := newGated(t, AgentGate{Mode: GateManual})
	f := cause("p1", "01.http-no-timeout.pre-merge", "R11.dependency-failing")
	out := x.settle(t, f)
	if x.count() != 0 {
		t.Fatalf("manual: the agent ran %d times without being asked", x.count())
	}
	if !strings.Contains(note(out[0]), "works only when asked") {
		t.Errorf("note = %q", note(out[0]))
	}
	x.Book.mu.Lock()
	x.Book.askedFor["p1"] = true
	x.Book.mu.Unlock()
	out = x.settle(t, f)
	if x.count() != 1 || out[0].Fix.Kind != finding.FixAIDraft {
		t.Fatalf("asked: %d request(s), fix %+v", x.count(), out[0].Fix)
	}
}

func TestIntervalScheduleRunsInItsWindow(t *testing.T) {
	x := newGated(t, AgentGate{Mode: GateEvery, Every: time.Hour, Label: "every hour"})
	a := cause("p1", "01.http-no-timeout.pre-merge", "R11.dependency-failing")
	x.settle(t, a) // the first run is due at once
	if x.count() != 1 {
		t.Fatalf("first window: %d request(s), want 1", x.count())
	}
	// A new finding between runs waits for the next window.
	b := cause("p2", "13.n-plus-one.pre-merge", "R08.slow-queries-rising")
	b.Location.Symbol, b.Location.StartLine = "orders", 40
	x.advance(10 * time.Minute)
	out := x.settle(t, a, b)
	if x.count() != 1 {
		t.Fatalf("between windows the agent ran: %d request(s)", x.count())
	}
	if n := note(out[1]); !strings.Contains(n, "Queued for") || !strings.Contains(n, "every hour") || !strings.Contains(n, "11:00") {
		t.Errorf("waiting note = %q", n)
	}
	x.advance(51 * time.Minute)
	out = x.settle(t, a, b)
	if x.count() != 2 || out[1].Fix.Kind != finding.FixAIDraft {
		t.Fatalf("next window: %d request(s), fix %+v", x.count(), out[1].Fix)
	}
}

func TestOnSignalScheduleChoosesBySeverityAndSignal(t *testing.T) {
	// Every finding production points at is at least High, so the floor
	// is tested with Critical.
	x := newGated(t, AgentGate{Mode: GateOnSignal, MinSeverity: finding.SeverityCritical, Signals: []string{"R08"}})
	db := cause("p1", "13.n-plus-one.pre-merge", "R08.slow-queries-rising")
	other := cause("p2", "01.http-no-timeout.pre-merge", "R11.dependency-failing")
	other.Location.Symbol, other.Location.StartLine = "price", 60
	low := cause("p3", "13.n-plus-one.pre-merge", "R08.slow-queries-rising")
	low.Weight, low.Location.Symbol, low.Location.StartLine = 0.1, "list", 80
	if finding.SeverityOf(db) != finding.SeverityCritical || finding.SeverityOf(low) == finding.SeverityCritical {
		t.Fatalf("test findings: severities %s and %s", finding.SeverityOf(db), finding.SeverityOf(low))
	}
	out := x.settle(t, db, other, low)
	if x.count() != 1 || out[0].Fix.Kind != finding.FixAIDraft {
		t.Fatalf("on-signal: %d request(s); the R08 finding should be drafted", x.count())
	}
	if !strings.Contains(note(out[1]), "on-signal") || !strings.Contains(note(out[2]), "on-signal") {
		t.Errorf("notes = %q / %q", note(out[1]), note(out[2]))
	}
}

func TestUsedUpBudgetStartsNothing(t *testing.T) {
	resume := time.Date(2026, 11, 29, 0, 0, 0, 0, time.Local)
	x := newGated(t, AgentGate{Mode: GateContinuous, BudgetOut: true, ResumeAt: resume})
	out := x.settle(t, cause("p1", "01.http-no-timeout.pre-merge", "R11.dependency-failing"))
	if x.count() != 0 {
		t.Fatalf("the agent ran with the budget used up")
	}
	if n := note(out[0]); !strings.Contains(n, "daily model budget is used up") || !strings.Contains(n, "00:00") {
		t.Errorf("note = %q", n)
	}
}

// Without a gate the agent works as it always has.
func TestNoGateIsContinuous(t *testing.T) {
	x := newGated(t, AgentGate{})
	x.Book.cfg.AgentGate = nil
	out := x.settle(t, cause("p1", "01.http-no-timeout.pre-merge", "R11.dependency-failing"))
	if x.count() != 1 || out[0].Fix.Kind != finding.FixAIDraft {
		t.Fatalf("no gate: %d request(s)", x.count())
	}
}
