// Copyright 2026 Tomosu AI Inc and the Tomosu contributors
// SPDX-License-Identifier: AGPL-3.0-only
// Additional terms under AGPL section 7 apply: see ADDITIONAL-TERMS.md.

package rules

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/google/cel-go/cel"
	"github.com/google/cel-go/common/types"
	"github.com/google/cel-go/interpreter"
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
	// Evidence lists facts that satisfied the condition, for the reasoning
	// trail. It never contains the condition itself, so detection logic of
	// protected (Pro) checks cannot leak into any output.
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

// Limits bound the cost of evaluating a single check.
type Limits struct {
	// CostLimit caps CEL's runtime cost units per evaluation, when TrackCost
	// is on.
	CostLimit uint64
	// TrackCost counts cost units on every evaluation and stops at
	// CostLimit. It is off by default: cel-go rebuilds the whole program for
	// each cost-tracked evaluation (regular expressions included), which made
	// rule checking several times slower. Without it, the Timeout still bounds
	// every evaluation: comprehensions are interrupted when it passes, and Go
	// regular expressions run in linear time.
	TrackCost bool
	// Timeout caps wall-clock time per evaluation.
	Timeout time.Duration
	// MaxConditionLen rejects oversized expressions at compile time.
	MaxConditionLen int
	// MaxParamsBytes rejects a check whose params are larger than this, as
	// JSON (review R4). 0 means DefaultMaxParamsBytes.
	MaxParamsBytes int
}

// DefaultMaxParamsBytes bounds one check's params; real ones are a few
// hundred bytes.
const DefaultMaxParamsBytes = 64 << 10

// MaxChecks is the most checks one rule set may hold (review R4); the
// community rules have about a thousand catalogue entries.
const MaxChecks = 10_000

// maxNesting bounds how deeply a condition may nest, so a hostile one
// cannot make compiling it expensive.
const maxNesting = 64

// DefaultLimits are conservative; a single check should never be expensive.
var DefaultLimits = Limits{CostLimit: 100_000, Timeout: 50 * time.Millisecond, MaxConditionLen: 4096}

// Evaluator compiles and runs checks. It is safe for concurrent use.
type Evaluator struct {
	env    *cel.Env
	limits Limits
	mu     sync.RWMutex
	progs  map[string]cel.Program // keyed by check id + version
	// keys caches each check's program keys: computing one marshals the
	// params and hashes the condition, too slow to repeat on every site.
	keys sync.Map // *Check -> cachedKey
}

type cachedKey struct{ cond, applies, prog, app string }

// key is progKey or appliesKey for c, cached while the check's condition and
// applies expression are unchanged.
func (e *Evaluator) key(c *Check, applies bool) string {
	if v, ok := e.keys.Load(c); ok {
		k := v.(cachedKey)
		if k.cond == c.Detect.Condition && k.applies == c.Detect.Applies {
			if applies {
				return k.app
			}
			return k.prog
		}
	}
	k := cachedKey{cond: c.Detect.Condition, applies: c.Detect.Applies, prog: progKey(c)}
	if strings.TrimSpace(c.Detect.Applies) != "" {
		k.app = appliesKey(c)
	}
	e.keys.Store(c, k)
	if applies {
		return k.app
	}
	return k.prog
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
		// Facts may arrive as ints (fresh index) or floats (index read from
		// JSON); compare numbers by value either way.
		cel.CrossTypeNumericComparisons(true),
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
		maxParams := e.limits.MaxParamsBytes
		if maxParams <= 0 {
			maxParams = DefaultMaxParamsBytes
		}
		if pb, err := json.Marshal(d.Params); err != nil || len(pb) > maxParams {
			return fmt.Errorf("detect.params are larger than %d bytes", maxParams)
		}
		// Each check gets its own environment in which `params` is a
		// constant, so the optimizer can fold params.x into literals and
		// regular expressions are compiled once instead of on every match.
		env, err := checkEnv(d.Params)
		if err != nil {
			return fmt.Errorf("detect.params: %w", err)
		}
		ast, iss := env.Compile(d.Condition)
		if iss != nil && iss.Err() != nil {
			return fmt.Errorf("detect.condition: %w", iss.Err())
		}
		if t := ast.OutputType(); t != cel.BoolType && t != cel.DynType {
			return fmt.Errorf("detect.condition must return bool, got %s", t)
		}
		ast = optimize(env, ast, d.Params)
		prg, err := env.Program(ast,
			e.programOptions()...,
		)
		if err != nil {
			return fmt.Errorf("detect.condition: %w", err)
		}
		e.mu.Lock()
		e.progs[progKey(c)] = prg
		e.mu.Unlock()
		if strings.TrimSpace(d.Applies) != "" {
			if len(d.Applies) > e.limits.MaxConditionLen {
				return fmt.Errorf("detect.applies is %d chars; limit is %d", len(d.Applies), e.limits.MaxConditionLen)
			}
			aast, iss := env.Compile(d.Applies)
			if iss != nil && iss.Err() != nil {
				return fmt.Errorf("detect.applies: %w", iss.Err())
			}
			aast = optimize(env, aast, d.Params)
			if t := aast.OutputType(); t != cel.BoolType && t != cel.DynType {
				return fmt.Errorf("detect.applies must return bool, got %s", t)
			}
			aprg, err := env.Program(aast,
				e.programOptions()...,
			)
			if err != nil {
				return fmt.Errorf("detect.applies: %w", err)
			}
			e.mu.Lock()
			e.progs[appliesKey(c)] = aprg
			e.mu.Unlock()
		}
		return nil
	case strings.HasPrefix(d.Analyzer, "go:"):
		if d.Condition != "" {
			return fmt.Errorf("detect.condition must be empty for Go analyzers")
		}
		if d.Applies != "" {
			return fmt.Errorf("detect.applies is only for CEL checks")
		}
		if _, ok := LookupAnalyzer(strings.TrimPrefix(d.Analyzer, "go:")); !ok {
			return fmt.Errorf("unknown analyzer %q (registered: %v)", d.Analyzer, AnalyzerNames())
		}
		return nil
	default:
		return fmt.Errorf("detect.analyzer must be \"cel\" or \"go:<name>\", got %q", d.Analyzer)
	}
}

// optimize inlines params and folds constants. A step that fails leaves the
// expression as it was: it still evaluates, only more slowly.
func optimize(env *cel.Env, a *cel.Ast, params map[string]any) *cel.Ast {
	if opt, iss := cel.NewStaticOptimizer(paramInliner{params}).Optimize(env, a); iss == nil || iss.Err() == nil {
		a = opt
	}
	if folder, err := cel.NewConstantFoldingOptimizer(); err == nil {
		if opt, iss := cel.NewStaticOptimizer(folder).Optimize(env, a); iss == nil || iss.Err() == nil {
			a = opt
		}
	}
	return a
}

// programOptions are the CEL program options for every compiled condition.
func (e *Evaluator) programOptions() []cel.ProgramOption {
	opts := []cel.ProgramOption{
		// Check for an expired budget on every comprehension step: with a
		// sparser check, a nested comprehension can miss the signal in its
		// outer loop and run to the end (a non-blocking channel read is cheap).
		cel.InterruptCheckFrequency(1),
		cel.OptimizeRegex(interpreter.MatchesRegexOptimization),
	}
	if e.limits.TrackCost {
		opts = append(opts, cel.CostLimit(e.limits.CostLimit))
	}
	return opts
}

// Eval runs one check against one set of facts within the configured budget.
func (e *Evaluator) Eval(ctx context.Context, c *Check, f Facts) (Match, error) {
	if c.Detect == nil {
		return Match{}, ErrNotImplemented
	}
	// Callers evaluating many sites pass one deadline for the batch; a
	// timer per evaluation would cost more than most evaluations.
	if _, has := ctx.Deadline(); !has {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, e.limits.Timeout)
		defer cancel()
	}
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
	prg, ok := e.progs[e.key(c, false)]
	e.mu.RUnlock()
	if !ok {
		if err := e.Compile(c); err != nil {
			return Match{}, err
		}
		e.mu.RLock()
		prg = e.progs[e.key(c, false)]
		e.mu.RUnlock()
	}
	vars := map[string]any{
		"site": orEmpty(f.Site), "code": orEmpty(f.Code),
		"runtime": orEmpty(f.Runtime),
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
	return Match{Matched: b}, nil
}

// AppliesTo reports whether the code at these facts is something the check is
// about, by its detect.applies expression. A check without one returns true:
// callers decide what that means (the target kind being present). A missing
// fact means the expression does not hold.
func (e *Evaluator) AppliesTo(ctx context.Context, c *Check, f Facts) (bool, error) {
	if c.Detect == nil {
		return false, ErrNotImplemented
	}
	if strings.TrimSpace(c.Detect.Applies) == "" {
		return true, nil
	}
	if _, has := ctx.Deadline(); !has {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, e.limits.Timeout)
		defer cancel()
	}
	e.mu.RLock()
	prg, ok := e.progs[e.key(c, true)]
	e.mu.RUnlock()
	if !ok {
		if err := e.Compile(c); err != nil {
			return false, err
		}
		e.mu.RLock()
		prg = e.progs[e.key(c, true)]
		e.mu.RUnlock()
		if prg == nil {
			return false, fmt.Errorf("detect.applies did not compile")
		}
	}
	out, _, err := prg.ContextEval(ctx, map[string]any{"site": orEmpty(f.Site), "code": orEmpty(f.Code), "runtime": orEmpty(f.Runtime)})
	if err != nil {
		if ctx.Err() != nil || strings.Contains(err.Error(), "cost limit") || strings.Contains(err.Error(), "interrupted") {
			return false, fmt.Errorf("%w: %v", ErrBudget, err)
		}
		if strings.Contains(err.Error(), "no such key") {
			return false, nil
		}
		return false, err
	}
	if b, isBool := out.Value().(bool); isBool {
		return b, nil
	}
	return out == types.True, nil
}

func checkEnv(params map[string]any) (*cel.Env, error) {
	if params == nil {
		params = map[string]any{}
	}
	return cel.NewEnv(
		cel.Variable("site", cel.MapType(cel.StringType, cel.DynType)),
		cel.Variable("code", cel.MapType(cel.StringType, cel.DynType)),
		cel.Variable("runtime", cel.MapType(cel.StringType, cel.DynType)),
		cel.Constant("params", cel.MapType(cel.StringType, cel.DynType), types.DefaultTypeAdapter.NativeToValue(params)),
		cel.CrossTypeNumericComparisons(true),
		cel.ParserRecursionLimit(maxNesting),
		cel.ParserExpressionSizeLimit(DefaultLimits.MaxConditionLen),
	)
}

// progKey identifies a compiled program by the check and its exact logic, so
// two definitions sharing an id (a fixture and the real check, or a check
// edited in place) never reuse each other's program.
// appliesKey names the program of a check's detect.applies expression.
func appliesKey(c *Check) string {
	h := sha256.Sum256([]byte(c.Detect.Applies))
	return progKey(c) + "|applies#" + fmt.Sprintf("%x", h[:8])
}

func progKey(c *Check) string {
	p, _ := json.Marshal(c.Detect.Params)
	h := sha256.Sum256([]byte(c.Detect.Condition + "\x00" + string(p)))
	return fmt.Sprintf("%s@%d#%x", c.ID, c.Version, h[:8])
}

func orEmpty(m map[string]any) map[string]any {
	if m == nil {
		return map[string]any{}
	}
	return m
}
