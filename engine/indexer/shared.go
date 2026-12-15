// Copyright 2026 Tomosu AI Inc and the Tomosu contributors
// SPDX-License-Identifier: AGPL-3.0-only
// Additional terms under AGPL section 7 apply: see ADDITIONAL-TERMS.md.

package indexer

import "regexp"

// Shared state and concurrency (catalogue category 18). Language indexers
// record:
//
//	file fact  shared_state: [{name, kind, scope, line}]  module/package/class/static
//	           mutable state (dict, list, set, map, slice, counter, object)
//	site       shared_write: a write to that state from inside a function —
//	           var, scope, op (subscript, method, assign, augmented, append,
//	           delete), under_lock, and the usual function context
//	site       spawn (Go): a `go` statement — func_literal, in_loop,
//	           captures_loop_var, fn_has_waitgroup, fn_has_context, recovers
//
// Concurrency context comes from the function: in_route (concurrent
// requests), in_async, and for Go in_goroutine.
const (
	SiteSharedWrite = "shared_write"
	SiteSpawn       = "spawn"
)

// LockText matches the text of a lock-like expression: `with self._lock:`,
// `mu.Lock()`, `async with sem:`.
var LockText = regexp.MustCompile(`(?i)(lock|mutex|_mu\b|^mu\b|\bmu$|semaphore|\bsem\b|rwlock|guard)`)

// MutatingMethod names container methods that change the container.
var MutatingMethod = regexp.MustCompile(`^(append|extend|insert|update|setdefault|pop|popitem|clear|add|remove|discard|push|unshift|shift|splice|set|delete|Store|LoadOrStore|Delete|Swap|incr|incrby)$`)

var (
	mapInit  = regexp.MustCompile(`^(\{|dict\(|defaultdict\(|OrderedDict\(|Counter\(|collections\.(defaultdict|OrderedDict|Counter)\(|new (Map|WeakMap)(<[^(]*>)?\(|Object\.create|map\[|make\(map|HashMap::new|BTreeMap::new)`)
	listInit = regexp.MustCompile(`^(\[|list\(|deque\(|collections\.deque\(|new Array(<[^(]*>)?\(|make\(\[\]|Vec::new|vec!)`)
	setInit  = regexp.MustCompile(`^(set\(|frozenset\(|new (Set|WeakSet)(<[^(]*>)?\(|HashSet::new|BTreeSet::new)`)
)

// MutableKind classifies the value a shared name is initialised with, or
// returns "" when it is not a container.
func MutableKind(text string) string {
	switch {
	case setInit.MatchString(text):
		return "set"
	case mapInit.MatchString(text):
		return "map"
	case listInit.MatchString(text):
		return "list"
	}
	return ""
}

// MarkSharedWrites adds `written` to each file-level shared_state entry: true
// when a function in the file changes it (a shared_write site names it). A
// module-level list that functions only read is configuration; one they
// append to is state that every caller shares.
func MarkSharedWrites(f *File) {
	state, ok := f.Facts["shared_state"].([]any)
	if !ok {
		return
	}
	written := map[string]bool{}
	for _, s := range f.Sites {
		if s.Kind != SiteSharedWrite {
			continue
		}
		if v, ok := s.Facts["var"].(string); ok {
			written[v] = true
		}
	}
	for _, e := range state {
		if m, ok := e.(map[string]any); ok {
			name, _ := m["name"].(string)
			m["written"] = written[name]
		}
	}
}
