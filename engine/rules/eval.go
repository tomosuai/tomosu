package rules

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/google/cel-go/cel"
	"github.com/google/cel-go/common/types"
)

// Facts is the input to a check. Pre-merge checks see `site` (the unit being
// examined, e.g. one call or function) and `code` (file/module context).
// Runtime signals see `runtime` (aggregates for one window). `params` holds the
// check's constants. All values are plain data; conditions cannot do I/O.
type Facts struct {
	Site    map[string]any `json:"site,omitempty"`
	Code    map[string]any `json:"code,omitempty"`
	Runtime map[string]any `json:"runtime,omitempty"`
}

// Match is the result of evaluating one check against one set of facts.
type Match struct {
	Matched bool
	// Evidence lists the facts that satisfied the condition (for the reasoning trail).
	Evidence []string
}

// Analyzer is a check implemented in Go for analyses CEL cannot express well
// (e.g. "lock released on every exit path"). Analyzers ship in the engine
// binary; rule bundles can only reference them by name, never add code.
type Analyzer interface {
	Name() string
	Match(ctx context.Context, f Facts, params map[string]any) (Match, error)
}

var (
	analyzersMu sync.RWMutex
	analyzers   = map[string]Analyzer{}
)

// RegisterAnalyzer makes a Go analyzer available as "go:<name>".
func RegisterAnalyzer(a Analyzer) {
	analyzersMu.Lock()
	defer analyzersMu.Unlock()
	if _, dup := analyzers[a.Name()]; dup {
		panic("duplicate analyzer " + a.Name())
	}
	analyzers[a.Name()] = a
}

// LookupAnalyzer returns a registered analyzer.
func LookupAnalyzer(name string) (Analyzer, bool) {
	analyzersMu.RLock()
	defer analyzersMu.RUnlock()
	a, ok := analyzers[name]
	return a, ok
}

// AnalyzerNames lists registered analyzers.
func AnalyzerNames() []string {
	analyzersMu.RLock()
	defer analyzersMu.RUnlock()
	out := make([]string, 0, len(analyzers))
	for n := range analyzers {
		out = append(out, n)
	}
	sort.Strings(out)
	return out
}

// Limits bound the cost of evaluating a single check (CLAUDE.md §13, §14).
type Limits struct {
	// CostLimit caps CEL's runtime cost units per evaluation.
	CostLimit uint64
	// Timeout caps wall-clock time per evaluation.
	Timeout time.Duration
	// MaxConditionLen rejects oversized expressions at compile time.
	MaxConditionLen int
}

// DefaultLimits are conservative; a single check should never be expensive.
var DefaultLimits = Limits{CostLimit: 100_000, Timeout: 50 * time.Millisecond, MaxConditionLen: 4096}

// Evaluator compiles and runs checks. It is safe for concurrent use.
type Evaluator struct {
	env    *cel.Env
	limits Limits
	mu     sync.RWMutex
	progs  map[string]cel.Program // keyed by check id + version
}

var (
	// ErrNotImplemented is returned for checks without detection logic.
	ErrNotImplemented = errors.New("check has no detection logic")
	// ErrBudget is returned when an evaluation exceeds its cost or time budget.
	ErrBudget = errors.New("check exceeded its evaluation budget")
)

// NewEvaluator builds a sandboxed CEL environment: standard library only,
// no custom functions with side effects, no I/O.
func NewEvaluator(l Limits) (*Evaluator, error) {
	env, err := cel.NewEnv(
		cel.Variable("site", cel.MapType(cel.StringType, cel.DynType)),
		cel.Variable("code", cel.MapType(cel.StringType, cel.DynType)),
		cel.Variable("runtime", cel.MapType(cel.StringType, cel.DynType)),
		cel.Variable("params", cel.MapType(cel.StringType, cel.DynType)),
	)
	if err != nil {
		return nil, err
	}
	return &Evaluator{env: env, limits: l, progs: map[string]cel.Program{}}, nil
}

// Compile validates a check's condition. It returns an error the rule author can act on.
func (e *Evaluator) Compile(c *Check) error {
	if c.Detect == nil {
		return ErrNotImplemented
	}
	d := c.Detect
	switch {
	case d.Analyzer == "cel":
		if strings.TrimSpace(d.Condition) == "" {
			return fmt.Errorf("detect.condition is empty")
		}
		if len(d.Condition) > e.limits.MaxConditionLen {
			return fmt.Errorf("detect.condition is %d chars; limit is %d", len(d.Condition), e.limits.MaxConditionLen)
		}
		ast, iss := e.env.Compile(d.Condition)
		if iss != nil && iss.Err() != nil {
			return fmt.Errorf("detect.condition: %w", iss.Err())
		}
		if t := ast.OutputType(); t != cel.BoolType && t != cel.DynType {
			return fmt.Errorf("detect.condition must return bool, got %s", t)
		}
		prg, err := e.env.Program(ast,
			cel.CostLimit(e.limits.CostLimit),
			cel.InterruptCheckFrequency(100),
		)
		if err != nil {
			return fmt.Errorf("detect.condition: %w", err)
		}
		e.mu.Lock()
		e.progs[progKey(c)] = prg
		e.mu.Unlock()
		return nil
	case strings.HasPrefix(d.Analyzer, "go:"):
		if d.Condition != "" {
			return fmt.Errorf("detect.condition must be empty for Go analyzers")
		}
		if _, ok := LookupAnalyzer(strings.TrimPrefix(d.Analyzer, "go:")); !ok {
			return fmt.Errorf("unknown analyzer %q (registered: %v)", d.Analyzer, AnalyzerNames())
		}
		return nil
	default:
		return fmt.Errorf("detect.analyzer must be \"cel\" or \"go:<name>\", got %q", d.Analyzer)
	}
}

// Eval runs one check against one set of facts within the configured budget.
func (e *Evaluator) Eval(ctx context.Context, c *Check, f Facts) (Match, error) {
	if c.Detect == nil {
		return Match{}, ErrNotImplemented
	}
	ctx, cancel := context.WithTimeout(ctx, e.limits.Timeout)
	defer cancel()
	params := c.Detect.Params
	if params == nil {
		params = map[string]any{}
	}
	if a, ok := strings.CutPrefix(c.Detect.Analyzer, "go:"); ok {
		an, found := LookupAnalyzer(a)
		if !found {
			return Match{}, fmt.Errorf("unknown analyzer %q", a)
		}
		m, err := an.Match(ctx, f, params)
		if ctx.Err() != nil {
			return Match{}, ErrBudget
		}
		return m, err
	}
	e.mu.RLock()
	prg, ok := e.progs[progKey(c)]
	e.mu.RUnlock()
	if !ok {
		if err := e.Compile(c); err != nil {
			return Match{}, err
		}
		e.mu.RLock()
		prg = e.progs[progKey(c)]
		e.mu.RUnlock()
	}
	vars := map[string]any{
		"site": orEmpty(f.Site), "code": orEmpty(f.Code),
		"runtime": orEmpty(f.Runtime), "params": params,
	}
	out, _, err := prg.ContextEval(ctx, vars)
	if err != nil {
		if ctx.Err() != nil || strings.Contains(err.Error(), "cost limit") || strings.Contains(err.Error(), "interrupted") {
			return Match{}, fmt.Errorf("%w: %v", ErrBudget, err)
		}
		// A missing fact means the condition does not apply; it is not a match.
		if strings.Contains(err.Error(), "no such key") {
			return Match{}, nil
		}
		return Match{}, err
	}
	b, isBool := out.Value().(bool)
	if !isBool {
		if out.Type() == types.BoolType {
			b = out == types.True
		} else {
			return Match{}, fmt.Errorf("condition returned %s, want bool", out.Type())
		}
	}
	m := Match{Matched: b}
	if b {
		m.Evidence = []string{"condition: " + c.Detect.Condition}
	}
	return m, nil
}

func progKey(c *Check) string { return fmt.Sprintf("%s@%d", c.ID, c.Version) }

func orEmpty(m map[string]any) map[string]any {
	if m == nil {
		return map[string]any{}
	}
	return m
}
