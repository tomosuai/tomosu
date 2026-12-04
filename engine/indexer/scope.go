// Copyright 2026 Tomosu AI Inc and the Tomosu contributors
// SPDX-License-Identifier: AGPL-3.0-only
// Additional terms under AGPL section 7 apply: see ADDITIONAL-TERMS.md.

package indexer

// Scope records the literal values of names that are assigned exactly once
// in a function or module, so an argument written as a variable can still
// be compared by a check: `timeout = 30; requests.get(u, timeout=timeout)`
// gives kwarg_values.timeout == 30.
//
// The tracking is deliberately conservative. A name assigned more than once,
// bound as a parameter or loop variable, or assigned anything but a literal
// is "unknown" in that scope, and an unknown name hides the same name in an
// outer scope. So a value is only reported when the code can have no other.
type Scope struct {
	count map[string]int
	value map[string]any
}

// NewScope returns an empty scope.
func NewScope() *Scope { return &Scope{count: map[string]int{}, value: map[string]any{}} }

// Bind records a binding whose value is not a known literal (a parameter, a
// loop variable, an assignment from a call).
func (s *Scope) Bind(name string) {
	if name == "" || name == "_" {
		return
	}
	s.count[name]++
}

// BindLiteral records an assignment of a literal value.
func (s *Scope) BindLiteral(name string, v any) {
	if name == "" || name == "_" {
		return
	}
	s.count[name]++
	s.value[name] = v
}

// Count is how many times the scope binds name.
func (s *Scope) Count(name string) int {
	if s == nil {
		return 0
	}
	return s.count[name]
}

// Has reports whether the scope binds name at all.
func (s *Scope) Has(name string) bool { return s != nil && s.count[name] > 0 }

// Value returns name's literal value when it is bound exactly once to one.
func (s *Scope) Value(name string) (any, bool) {
	if s == nil || s.count[name] != 1 {
		return nil, false
	}
	v, ok := s.value[name]
	return v, ok
}

// Lookup resolves name from the innermost scope outwards. The innermost
// scope that binds the name decides, even when its value is unknown.
func Lookup(scopes []*Scope, name string) (any, bool) {
	for i := len(scopes) - 1; i >= 0; i-- {
		if scopes[i].Has(name) {
			return scopes[i].Value(name)
		}
	}
	return nil, false
}
