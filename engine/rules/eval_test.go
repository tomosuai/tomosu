package rules

import (
	"context"
	"errors"
	"testing"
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
	ev, _ := NewEvaluator(Limits{CostLimit: 1000, Timeout: DefaultLimits.Timeout, MaxConditionLen: 4096})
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
