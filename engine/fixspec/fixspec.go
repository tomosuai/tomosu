// Package fixspec defines the fix templates a check carries (CLAUDE.md §6.1
// remediation.template, §6.4). A template is data, never code: a short list
// of steps from a fixed set of actions, each of which only inserts text. A
// language's fixer turns the steps into concrete insertions for one finding,
// and package fixes verifies the result before anyone sees it.
package fixspec

import (
	"fmt"
	"regexp"
	"strings"
)

// Actions a step may use. Every action only adds text, so a fix can never
// delete or rewrite existing logic (the "no logic changes" guarantee).
const (
	// AddKwarg adds a keyword argument to calls. On a call site it targets
	// that call; on a loop site it targets the calls inside the loop's try
	// blocks whose callee matches Calls.
	AddKwarg = "add-kwarg"
	// InsertInHandler adds a statement to error handlers: the handler itself
	// on an except site, or the loop's handlers that keep looping (no raise,
	// return or break) on a loop site.
	InsertInHandler = "insert-in-handler"
	// InsertBefore adds a statement on its own line just before the site.
	InsertBefore = "insert-before"
)

// Placeholders a statement or value may use.
const (
	// PhLoopVar is the loop variable of the site's loop (for loops only).
	PhLoopVar = "{loop_var}"
	// PhLogger is the module's logger, or logging.getLogger(__name__).
	PhLogger = "{logger}"
	// PhFunction is the enclosing function's qualified name.
	PhFunction = "{function}"
)

var knownPh = regexp.MustCompile(`\{[a-z_]+\}`)

// Spec is a check's fix template.
type Spec struct {
	Steps []Step `yaml:"steps" json:"steps"`
	// Imports are added at the top of the file when not already imported,
	// e.g. "import time".
	Imports []string `yaml:"imports,omitempty" json:"imports,omitempty"`
	// AsyncImports replace Imports inside async functions.
	AsyncImports []string `yaml:"async_imports,omitempty" json:"async_imports,omitempty"`
	// RequiresUnused names that must not already be used in the enclosing
	// function, because the fix introduces them.
	RequiresUnused []string `yaml:"requires_unused,omitempty" json:"requires_unused,omitempty"`
}

// Step is one insertion.
type Step struct {
	Action string `yaml:"action" json:"action"`
	// Kwarg is the keyword argument name (add-kwarg).
	Kwarg string `yaml:"kwarg,omitempty" json:"kwarg,omitempty"`
	// Values chooses the value by callee; the first match wins. With no
	// match the fix does not apply (the finding keeps its written guidance).
	Values []Value `yaml:"values,omitempty" json:"values,omitempty"`
	// Calls selects calls inside a loop by callee (regex), for add-kwarg on
	// loop sites.
	Calls string `yaml:"calls,omitempty" json:"calls,omitempty"`
	// Statement is the line to insert (insert-*).
	Statement string `yaml:"statement,omitempty" json:"statement,omitempty"`
	// AsyncStatement replaces Statement inside async functions. Without it
	// the fix does not apply in async code.
	AsyncStatement string `yaml:"async_statement,omitempty" json:"async_statement,omitempty"`
}

// Value is a keyword argument value for callees matching When.
type Value struct {
	When  string `yaml:"when" json:"when"`
	Value string `yaml:"value" json:"value"`
}

// Edit is one insertion into the original source, at a byte offset.
type Edit struct {
	Offset int    `json:"offset"`
	Text   string `json:"text"`
}

// Validate reports problems with a spec.
func (s *Spec) Validate() error {
	if len(s.Steps) == 0 {
		return fmt.Errorf("fix has no steps")
	}
	for i, st := range s.Steps {
		where := fmt.Sprintf("fix step %d", i+1)
		switch st.Action {
		case AddKwarg:
			if !regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`).MatchString(st.Kwarg) {
				return fmt.Errorf("%s: kwarg must be an identifier", where)
			}
			if len(st.Values) == 0 {
				return fmt.Errorf("%s: add-kwarg needs values", where)
			}
			for _, v := range st.Values {
				if _, err := regexp.Compile(v.When); err != nil {
					return fmt.Errorf("%s: bad 'when' regex: %v", where, err)
				}
				if err := checkText(v.Value); err != nil {
					return fmt.Errorf("%s: %v", where, err)
				}
			}
			if st.Calls != "" {
				if _, err := regexp.Compile(st.Calls); err != nil {
					return fmt.Errorf("%s: bad 'calls' regex: %v", where, err)
				}
			}
		case InsertInHandler, InsertBefore:
			if strings.TrimSpace(st.Statement) == "" {
				return fmt.Errorf("%s: %s needs a statement", where, st.Action)
			}
			for _, t := range []string{st.Statement, st.AsyncStatement} {
				if err := checkText(t); err != nil {
					return fmt.Errorf("%s: %v", where, err)
				}
			}
		default:
			return fmt.Errorf("%s: unknown action %q (want %s, %s or %s)", where, st.Action, AddKwarg, InsertInHandler, InsertBefore)
		}
	}
	for _, im := range append(append([]string{}, s.Imports...), s.AsyncImports...) {
		if !regexp.MustCompile(`^(import [A-Za-z_][\w.]*( as \w+)?|from [\w.]+ import \w+( as \w+)?)$`).MatchString(im) {
			return fmt.Errorf("fix import %q: want 'import x' or 'from x import y'", im)
		}
	}
	return nil
}

// checkText allows single-line text with known placeholders only.
func checkText(t string) error {
	if strings.ContainsAny(t, "\n\r") {
		return fmt.Errorf("fix text must be a single line")
	}
	for _, ph := range knownPh.FindAllString(t, -1) {
		switch ph {
		case PhLoopVar, PhLogger, PhFunction:
		default:
			return fmt.Errorf("unknown placeholder %s", ph)
		}
	}
	return nil
}

// NotApplicable is returned when a template cannot be applied safely to a
// particular site; the finding then keeps its written guidance.
type NotApplicable struct{ Reason string }

func (n NotApplicable) Error() string { return "no drop-in fix: " + n.Reason }
