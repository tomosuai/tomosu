// Copyright 2026 Tomosu AI Inc and the Tomosu contributors
// SPDX-License-Identifier: AGPL-3.0-only
// Additional terms under AGPL section 7 apply: see ADDITIONAL-TERMS.md.

package rules

import (
	"context"
	"errors"
	"testing"
	"time"
)

func check(cond string) *Check {
	return &Check{ID: "t.x", Category: "01", Kind: KindPreMerge, Name: "x", Version: 1,
		Tier: TierUnassigned, Status: StatusActive,
		Detect: &Detect{Analyzer: "cel", Target: "call", Condition: cond, Params: map[string]any{"max": 3}}}
}

func TestEvalMatchesAndMisses(t *testing.T) {
	ev, _ := NewEvaluator(DefaultLimits)
	c := check(`site.kind == "http_call" && !("timeout" in site.kwargs)`)
	m, err := ev.Eval(context.Background(), c, Facts{Site: map[string]any{"kind": "http_call", "kwargs": []any{"json"}}})
	if err != nil || !m.Matched {
		t.Fatalf("want match, got %+v %v", m, err)
	}
	m, err = ev.Eval(context.Background(), c, Facts{Site: map[string]any{"kind": "http_call", "kwargs": []any{"timeout"}}})
	if err != nil || m.Matched {
		t.Fatalf("want no match, got %+v %v", m, err)
	}
}

func TestMissingFactIsNotAMatch(t *testing.T) {
	ev, _ := NewEvaluator(DefaultLimits)
	m, err := ev.Eval(context.Background(), check(`site.retries > params.max`), Facts{})
	if err != nil || m.Matched {
		t.Fatalf("missing facts must not match: %+v %v", m, err)
	}
}

func TestCompileRejectsBadConditions(t *testing.T) {
	ev, _ := NewEvaluator(DefaultLimits)
	for _, cond := range []string{`site.kind ==`, `"not a bool"`, `unknownvar.x == 1`} {
		if err := ev.Compile(check(cond)); err == nil {
			t.Errorf("expected compile error for %q", cond)
		}
	}
}

func TestBudgetIsEnforced(t *testing.T) {
	ev, _ := NewEvaluator(Limits{CostLimit: 1000, TrackCost: true, Timeout: DefaultLimits.Timeout, MaxConditionLen: 4096})
	c := check(`site.items.all(a, site.items.all(b, a + b >= 0))`)
	items := make([]any, 500)
	for i := range items {
		items[i] = i
	}
	_, err := ev.Eval(context.Background(), c, Facts{Site: map[string]any{"items": items}})
	if !errors.Is(err, ErrBudget) {
		t.Fatalf("want ErrBudget, got %v", err)
	}
}

func TestTimeBudgetIsEnforcedWithoutCostTracking(t *testing.T) {
	ev, _ := NewEvaluator(Limits{Timeout: 5 * time.Millisecond, MaxConditionLen: 4096})
	c := check(`site.items.all(a, site.items.all(b, site.items.all(d, a + b + d >= 0)))`)
	items := make([]any, 400)
	for i := range items {
		items[i] = i
	}
	start := time.Now()
	_, err := ev.Eval(context.Background(), c, Facts{Site: map[string]any{"items": items}})
	if !errors.Is(err, ErrBudget) {
		t.Fatalf("want ErrBudget, got %v", err)
	}
	if d := time.Since(start); d > 500*time.Millisecond {
		t.Fatalf("evaluation ran %v past a 5ms budget", d)
	}
}

type fakeAnalyzer struct{}

func (fakeAnalyzer) Name() string { return "fake-lock-release" }
func (fakeAnalyzer) Match(_ context.Context, f Facts, _ map[string]any) (Match, error) {
	return Match{Matched: f.Site["released_on_all_paths"] == false, Evidence: []string{"lock acquired without release on an exit path"}}, nil
}

func TestGoAnalyzer(t *testing.T) {
	RegisterAnalyzer(fakeAnalyzer{})
	ev, _ := NewEvaluator(DefaultLimits)
	c := check("")
	c.Detect = &Detect{Analyzer: "go:fake-lock-release", Target: "function"}
	if err := ev.Compile(c); err != nil {
		t.Fatal(err)
	}
	m, err := ev.Eval(context.Background(), c, Facts{Site: map[string]any{"released_on_all_paths": false}})
	if err != nil || !m.Matched {
		t.Fatalf("got %+v %v", m, err)
	}
	c.Detect.Analyzer = "go:does-not-exist"
	if err := ev.Compile(c); err == nil {
		t.Fatal("unknown analyzer must fail")
	}
}

func TestSameIDDifferentLogicIsNotCached(t *testing.T) {
	ev, _ := NewEvaluator(DefaultLimits)
	a := &Check{ID: "01.same", Version: 1, Detect: &Detect{Analyzer: "cel", Condition: `site.x == 1`}}
	b := &Check{ID: "01.same", Version: 1, Detect: &Detect{Analyzer: "cel", Condition: `site.x == 2`}}
	f := Facts{Site: map[string]any{"x": 2}}
	if m, _ := ev.Eval(context.Background(), a, f); m.Matched {
		t.Fatal("a should not match")
	}
	if m, _ := ev.Eval(context.Background(), b, f); !m.Matched {
		t.Fatal("b must use its own logic, not a's cached program")
	}
}

func TestAppliesToIsTheConstructWithoutTheMistake(t *testing.T) {
	ev, _ := NewEvaluator(DefaultLimits)
	c := check(`!("timeout" in site.kwargs)`)
	c.Detect.Applies = `site.callee.startsWith(params.prefix)`
	c.Detect.Params = map[string]any{"prefix": "requests."}
	ctx := context.Background()

	withTimeout := Facts{Site: map[string]any{"callee": "requests.get", "kwargs": []any{"timeout"}}}
	without := Facts{Site: map[string]any{"callee": "requests.get", "kwargs": []any{}}}
	other := Facts{Site: map[string]any{"callee": "json.loads", "kwargs": []any{}}}
	for name, tc := range map[string]struct {
		f       Facts
		applies bool
		matches bool
	}{
		"call done right applies and passes": {withTimeout, true, false},
		"call done wrong applies and fails":  {without, true, true},
		"something else does not apply":      {other, false, true},
	} {
		got, err := ev.AppliesTo(ctx, c, tc.f)
		if err != nil || got != tc.applies {
			t.Errorf("%s: applies=%v err=%v, want %v", name, got, err, tc.applies)
		}
		if m, _ := ev.Eval(ctx, c, tc.f); m.Matched != tc.matches {
			t.Errorf("%s: matched=%v, want %v", name, m.Matched, tc.matches)
		}
	}
	// A missing fact means it does not hold; no expression means "no opinion".
	if ok, err := ev.AppliesTo(ctx, c, Facts{}); err != nil || ok {
		t.Errorf("missing fact: %v %v", ok, err)
	}
	if ok, err := ev.AppliesTo(ctx, check(`true`), Facts{}); err != nil || !ok {
		t.Errorf("no applies expression must report true: %v %v", ok, err)
	}
}

func TestCompileRejectsBadApplies(t *testing.T) {
	ev, _ := NewEvaluator(DefaultLimits)
	for _, applies := range []string{`site.kind ==`, `"not a bool"`, `unknownvar.x == 1`} {
		c := check(`true`)
		c.Detect.Applies = applies
		if err := ev.Compile(c); err == nil {
			t.Errorf("expected compile error for applies %q", applies)
		}
	}
}
