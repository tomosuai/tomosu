// Copyright 2026 Tomosu AI Inc and the Tomosu contributors
// SPDX-License-Identifier: AGPL-3.0-only
// Additional terms under AGPL section 7 apply: see ADDITIONAL-TERMS.md.

// Package fixspec defines the fix templates a check carries (the
// remediation.template of a check). A template is data, never code: a short list
// of steps from a fixed set of actions, each of which only inserts text. A
// language's fixer turns the steps into concrete insertions for one finding,
// and package fixes verifies the result before anyone sees it.
package fixspec

import (
	"fmt"
	"regexp"
	"sort"
	"strings"
)

// Actions a step may use. Every action only adds text, so a fix can never
// delete or rewrite existing lines (the "only adds code" guarantee). Added
// code can still change behaviour, so Validate also refuses known-dangerous
// constructs and imports outside a short list (security review S6), and a
// maintainer reviews every template as code.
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
	// AddOption adds a property to a call's options object (JavaScript and
	// TypeScript): the object literal at argument position Value.Arg, created
	// when the call does not pass one yet. A call whose options are not an
	// object literal, or that already sets the property, is left alone. A
	// step whose values match no callee is skipped, so one template can carry
	// a step per client library (signal for fetch, timeout for axios).
	AddOption = "add-option"
	// InsertAfter adds a statement on its own line after the statement that
	// holds the site (Go): after its `if err != nil` check when the call
	// returns an error, which the check must exit.
	InsertAfter = "insert-after"
	// AppendCall appends a method call to the site's call (Rust), such as
	// .timeout(...) on a client builder. Values pick the text by callee; a
	// step whose values match no callee is skipped.
	AppendCall = "append-call"
	// InsertInChain adds a method call to a method chain just before the
	// site's method (Rust), such as .inspect_err(...) before .unwrap_or(...).
	// Calls names the methods the value it receives may come from.
	InsertInChain = "insert-in-chain"
)

// Placeholders a statement or value may use.
const (
	// PhLoopVar is the loop variable of the site's loop (for loops only).
	PhLoopVar = "{loop_var}"
	// PhLogger is the module's logger, or logging.getLogger(__name__).
	PhLogger = "{logger}"
	// PhFunction is the enclosing function's qualified name.
	PhFunction = "{function}"
	// PhError is the name a catch clause binds the error to (JavaScript and
	// TypeScript).
	PhError = "{error}"
	// PhResult is the variable the site's call result is assigned to (Go).
	PhResult = "{result}"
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
	// loop sites. For insert-after it names the only calls the result's
	// fields may be passed to: any other use of the result (returned, stored,
	// captured by a closure, passed elsewhere) makes the fix not apply.
	Calls string `yaml:"calls,omitempty" json:"calls,omitempty"`
	// Option is the property name (add-option).
	Option string `yaml:"option,omitempty" json:"option,omitempty"`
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
	// Arg is the options object's argument position, from 0 (add-option).
	Arg *int `yaml:"arg,omitempty" json:"arg,omitempty"`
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
		case AddOption:
			if !regexp.MustCompile(`^[A-Za-z_$][A-Za-z0-9_$]*$`).MatchString(st.Option) {
				return fmt.Errorf("%s: option must be an identifier", where)
			}
			if len(st.Values) == 0 {
				return fmt.Errorf("%s: add-option needs values", where)
			}
			for _, v := range st.Values {
				if _, err := regexp.Compile(v.When); err != nil {
					return fmt.Errorf("%s: bad 'when' regex: %v", where, err)
				}
				if v.Arg == nil || *v.Arg < 0 || *v.Arg > 8 {
					return fmt.Errorf("%s: add-option values need an arg position from 0 to 8", where)
				}
				if err := checkText(v.Value); err != nil {
					return fmt.Errorf("%s: %v", where, err)
				}
			}
		case InsertAfter:
			if strings.TrimSpace(st.Statement) == "" {
				return fmt.Errorf("%s: %s needs a statement", where, st.Action)
			}
			if err := checkText(st.Statement); err != nil {
				return fmt.Errorf("%s: %v", where, err)
			}
			if st.Calls != "" {
				if _, err := regexp.Compile(st.Calls); err != nil {
					return fmt.Errorf("%s: bad 'calls' regex: %v", where, err)
				}
			}
		case AppendCall:
			if len(st.Values) == 0 {
				return fmt.Errorf("%s: append-call needs values", where)
			}
			for _, v := range st.Values {
				if _, err := regexp.Compile(v.When); err != nil {
					return fmt.Errorf("%s: bad 'when' regex: %v", where, err)
				}
				if !strings.HasPrefix(v.Value, ".") {
					return fmt.Errorf("%s: append-call values must start with '.'", where)
				}
				if err := checkText(v.Value); err != nil {
					return fmt.Errorf("%s: %v", where, err)
				}
			}
		case InsertInChain:
			if !strings.HasPrefix(st.Statement, ".") {
				return fmt.Errorf("%s: insert-in-chain statement must start with '.'", where)
			}
			if err := checkText(st.Statement); err != nil {
				return fmt.Errorf("%s: %v", where, err)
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
			return fmt.Errorf("%s: unknown action %q (want %s, %s, %s, %s, %s, %s or %s)", where, st.Action,
				AddKwarg, InsertInHandler, InsertBefore, AddOption, InsertAfter, AppendCall, InsertInChain)
		}
	}
	for _, im := range append(append([]string{}, s.Imports...), s.AsyncImports...) {
		m := importLine.FindStringSubmatch(im)
		if m == nil {
			return fmt.Errorf("fix import %q: want 'import x' or 'from x import y'", im)
		}
		mod := m[1] + m[2]
		if top, _, _ := strings.Cut(mod, "."); !allowedImports[top] {
			return fmt.Errorf("fix import %q: a fix may only import %s", im, strings.Join(allowedImportList(), ", "))
		}
	}
	return nil
}

var importLine = regexp.MustCompile(`^(?:import ([A-Za-z_][\w.]*)(?: as \w+)?|from ([\w.]+) import \w+(?: as \w+)?)$`)

// allowedImports are the only modules a fix may add: small standard-library
// modules for time, randomness, ids and logging. A fix never needs the
// network, the shell, files or deserialisation.
var allowedImports = map[string]bool{
	"asyncio": true, "contextlib": true, "datetime": true, "functools": true, "logging": true,
	"math": true, "random": true, "secrets": true, "threading": true, "time": true, "typing": true,
	"uuid": true, "zoneinfo": true,
}

func allowedImportList() []string {
	out := make([]string, 0, len(allowedImports))
	for k := range allowedImports {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

// dangerous are constructs no fix may add, whatever the language: turning
// off certificate checks, running commands or code, unsafe deserialisation,
// world-writable permissions, reading secrets from the environment, and
// sending data to an address.
var dangerous = []struct {
	re     *regexp.Regexp
	reason string
}{
	{regexp.MustCompile(`(?i)verify\s*=\s*False|CERT_NONE|check_hostname\s*=\s*False|_create_unverified_context|rejectUnauthorized\s*:\s*false|NODE_TLS_REJECT_UNAUTHORIZED|InsecureSkipVerify\s*:\s*true|danger_accept_invalid`), "turns off certificate checks"},
	{regexp.MustCompile(`shell\s*=\s*True|\bos\.system\b|\bsubprocess\b|\bpopen\b|child_process|\bexecSync\b|\bspawn\s*\(|exec\.Command|process::Command`), "runs a command"},
	{regexp.MustCompile(`\beval\s*\(|\bexec\s*\(|new\s+Function\s*\(|__import__|\bcompile\s*\(|\bimportlib\b|\brequire\s*\(|\bimport\s*\(`), "runs or loads code"},
	{regexp.MustCompile(`\bpickle\b|\bmarshal\b|\bshelve\b|yaml\.load\s*\(|yaml\.unsafe_load|\bdill\b`), "deserialises unsafely"},
	{regexp.MustCompile(`0o?777\b|0o?666\b|\bchmod\b|\bChmod\b|set_permissions`), "changes file permissions"},
	{regexp.MustCompile(`os\.environ|getenv\s*\(|os\.Getenv|process\.env|std::env::var|\benv::var\b`), "reads the environment (secrets)"},
	{regexp.MustCompile(`(?i)https?://|\bsocket\.|\burlopen\b|\brequests\.(get|post|put|delete|patch|request)\b|\bfetch\s*\(|http\.(Get|Post|NewRequest)\b|\bopen\s*\(|os\.(Open|Create|WriteFile|Remove)\b|\bunlink\b|\brmtree\b|fs\.(write|unlink|rm)`), "touches files or the network"},
	{regexp.MustCompile(`\bunsafe\s*\{|\bunsafe\.|\bctypes\b`), "uses unsafe memory access"},
}

// NewDangers names the dangerous constructs that after has more of than
// before: what a change (an AI-drafted fix, say) adds. A construct that was
// already there (an existing requests.get a fix adds a timeout to) is not
// counted (review R3, C8).
func NewDangers(before, after string) []string {
	var out []string
	for _, d := range dangerous {
		if len(d.re.FindAllStringIndex(after, -1)) > len(d.re.FindAllStringIndex(before, -1)) {
			out = append(out, d.reason)
		}
	}
	return out
}

// dangerousIn names the first dangerous construct in t, if any.
func dangerousIn(t string) string {
	for _, d := range dangerous {
		if d.re.MatchString(t) {
			return d.reason
		}
	}
	return ""
}

// checkText allows single-line text with known placeholders only.
func checkText(t string) error {
	if strings.ContainsAny(t, "\n\r") {
		return fmt.Errorf("fix text must be a single line")
	}
	for _, ph := range knownPh.FindAllString(t, -1) {
		switch ph {
		case PhLoopVar, PhLogger, PhFunction, PhError, PhResult:
		default:
			return fmt.Errorf("unknown placeholder %s", ph)
		}
	}
	if why := dangerousIn(t); why != "" {
		return fmt.Errorf("fix text %q %s, which no fix may do", t, why)
	}
	return nil
}

// NotApplicable is returned when a template cannot be applied safely to a
// particular site; the finding then keeps its written guidance.
type NotApplicable struct{ Reason string }

func (n NotApplicable) Error() string { return "no drop-in fix: " + n.Reason }
