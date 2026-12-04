// Copyright 2026 Tomosu AI Inc and the Tomosu contributors
// SPDX-License-Identifier: AGPL-3.0-only
// Additional terms under AGPL section 7 apply: see ADDITIONAL-TERMS.md.

// Package spans records which code runs inside a trace span the code opens
// itself: a `with tracer.start_as_current_span(...)` block, a function
// decorated to be traced (@tracer.start_as_current_span, @observe,
// @traceable, #[instrument]), a callback given to startActiveSpan, or the
// rest of a Go function after tracer.Start. Tracing rules read it to know
// whether a call (a model call, a tool) is recorded in a trace.
//
// The same pass records two other regions:
//
//	in_lock         inside `with lock:` (a thread lock, not `async with`) in
//	                Python, or between mu.Lock() and mu.Unlock() (or after a
//	                deferred Unlock) in Go
//	in_transaction  inside `with transaction.atomic():`, `with conn.transaction():`,
//	                `with session.begin():` and the like (Python)
//
// Facts: every site except functions gets in_span, in_lock and
// in_transaction (bools); function sites get traced (the whole function runs
// in a span it opens or is decorated with).
package spans

import (
	"regexp"

	"github.com/tomosuai/tomosu/engine/indexer"
	"github.com/tomosuai/tomosu/engine/indexer/tsnode"
)

var (
	// Context managers and callbacks that open a span.
	spanCall = regexp.MustCompile(`(?i)(^|[.\s(])(start_as_current_span|start_span|use_span|startActiveSpan|startSpan|withSpan|start_active_span|in_span|span|trace|observe|traceable|wrapTraced|instrument|start_transaction)\s*\(`)
	// Decorators and attributes that trace a whole function.
	spanDecorator = regexp.MustCompile(`(?i)^[@#]!?\[?\s*[\w.:]*(start_as_current_span|traceable|observe|trace|traced|instrument|span)\b`)
	// A thread lock is used as `with lock:` / `with self._lock:` (a name, not
	// a call); a call counts only when it builds a threading primitive.
	// `with cache.lock("key", timeout=10):` is a distributed lock, whose
	// purpose is to guard I/O.
	lockItem     = regexp.MustCompile(`(?i)^\s*[\w.]*(lock|mutex|semaphore)\w*\s*(as\s+\w+\s*)?$`)
	lockCallItem = regexp.MustCompile(`^\s*(threading|multiprocessing)\.(R?Lock|Semaphore|BoundedSemaphore|Condition)\(`)
	txItem       = regexp.MustCompile(`(?i)(^|[\s.])(atomic|transaction|begin|begin_nested|transaction_scope)\s*\(`)
	goLock       = regexp.MustCompile(`^(.+)\.(Lock|RLock)$`)
	goUnlock     = regexp.MustCompile(`^(.+)\.(Unlock|RUnlock)$`)
	// Go: ctx, span := tracer.Start(ctx, "name") traces the rest of the function.
	goStart = regexp.MustCompile(`(^|\.)Start\($`)
)

type rng struct{ from, to int }

// Annotate adds in_span and traced to the sites of f.
func Annotate(f *indexer.File, root *tsnode.Node, src []byte, lang string) {
	if root == nil {
		return
	}
	fnEnd := map[int]int{} // function start line -> end line
	var fnSpans []rng
	for _, s := range f.Sites {
		if s.Kind == indexer.SiteFunction {
			end := s.EndLine
			if end < s.Line {
				end = s.Line
			}
			fnSpans = append(fnSpans, rng{s.Line, end})
			fnEnd[s.Line] = end
		}
	}
	enclosing := func(line int) (rng, bool) {
		best, ok := rng{}, false
		for _, r := range fnSpans {
			if line >= r.from && line <= r.to && (!ok || r.to-r.from < best.to-best.from) {
				best, ok = r, true
			}
		}
		return best, ok
	}
	var covered, locked, inTx []rng
	type goLockAt struct {
		recv     string
		line     int
		deferred bool
		unlock   bool
	}
	var goLocks []goLockAt
	traced := map[int]bool{} // function start lines traced as a whole
	line := func(n *tsnode.Node) int { return int(n.Row()) + 1 }
	end := func(n *tsnode.Node) int { return int(n.EndRow()) + 1 }
	var walk func(n *tsnode.Node)
	walk = func(n *tsnode.Node) {
		switch lang {
		case "python":
			switch n.Kind() {
			case "with_statement":
				async := false
				for _, c := range n.Kids() {
					if c.Kind() == "async" {
						async = true
					}
				}
				for _, c := range n.Kids() {
					if c.Kind() != "with_clause" {
						continue
					}
					body := n.ChildByFieldName("body")
					if body == nil {
						continue
					}
					t := c.Utf8Text(src)
					if spanCall.MatchString(t) {
						covered = append(covered, rng{line(body), end(body)})
					}
					if !async && (lockItem.MatchString(t) || lockCallItem.MatchString(t)) {
						locked = append(locked, rng{line(body), end(body)})
					}
					if txItem.MatchString(t) {
						inTx = append(inTx, rng{line(body), end(body)})
					}
				}
			case "decorated_definition":
				def := n.ChildByFieldName("definition")
				for _, c := range n.Kids() {
					if def != nil && c.Kind() == "decorator" && spanDecorator.MatchString(c.Utf8Text(src)) {
						covered = append(covered, rng{line(def), end(def)})
						traced[line(def)] = true
					}
				}
			}
		case "javascript", "typescript":
			if n.Kind() == "call_expression" {
				if fn := n.ChildByFieldName("function"); fn != nil && spanCall.MatchString(fn.Utf8Text(src)+"(") {
					if args := n.ChildByFieldName("arguments"); args != nil {
						covered = append(covered, rng{line(args), end(args)})
					}
				}
			}
		case "go":
			if n.Kind() == "call_expression" {
				if fn := n.ChildByFieldName("function"); fn != nil {
					t := fn.Utf8Text(src)
					deferred := n.Parent() != nil && n.Parent().Kind() == "defer_statement"
					if m := goLock.FindStringSubmatch(t); m != nil {
						goLocks = append(goLocks, goLockAt{recv: m[1], line: line(n)})
					} else if m := goUnlock.FindStringSubmatch(t); m != nil {
						goLocks = append(goLocks, goLockAt{recv: m[1], line: line(n), deferred: deferred, unlock: true})
					}
				}
			}
			if n.Kind() == "call_expression" {
				if fn := n.ChildByFieldName("function"); fn != nil && goStart.MatchString(fn.Utf8Text(src)+"(") && isTracer(fn.Utf8Text(src)) {
					if r, ok := enclosing(line(n)); ok {
						covered = append(covered, rng{line(n), r.to})
					}
				}
			}
		case "rust":
			switch n.Kind() {
			case "attribute_item":
				if spanDecorator.MatchString(n.Utf8Text(src)) {
					// The attribute's function is the next named sibling.
					if next := nextNamed(n); next != nil && next.Kind() == "function_item" {
						covered = append(covered, rng{line(next), end(next)})
						traced[line(next)] = true
					}
				}
			case "call_expression":
				if fn := n.ChildByFieldName("function"); fn != nil && spanCall.MatchString(fn.Utf8Text(src)+"(") {
					covered = append(covered, rng{line(n), end(n)})
				}
			}
		}
		for _, c := range n.Kids() {
			walk(c)
		}
	}
	walk(root)
	// Go locks: from Lock() to the next Unlock() of the same receiver in the
	// same function, or to the function's end when that Unlock is deferred
	// (or missing).
	for i, l := range goLocks {
		if l.unlock {
			continue
		}
		fn, ok := enclosing(l.line)
		if !ok {
			continue
		}
		to := fn.to
		for _, u := range goLocks[i+1:] {
			if u.unlock && u.recv == l.recv && u.line >= l.line && u.line <= fn.to {
				if !u.deferred {
					to = u.line
				}
				break
			}
		}
		locked = append(locked, rng{l.line + 1, to})
	}
	within := func(rs []rng, l int) bool {
		for _, r := range rs {
			if l >= r.from && l <= r.to {
				return true
			}
		}
		return false
	}
	inSpan := func(l int) bool { return within(covered, l) }
	for i := range f.Sites {
		s := &f.Sites[i]
		if s.Kind == indexer.SiteFunction {
			s.Facts["traced"] = traced[s.Line] || decoratedAbove(s.Line, traced)
			continue
		}
		s.Facts["in_span"] = inSpan(s.Line)
		s.Facts["in_lock"] = within(locked, s.Line)
		s.Facts["in_transaction"] = within(inTx, s.Line)
	}
}

// decoratedAbove: Python function sites may start at their decorator line.
func decoratedAbove(line int, traced map[int]bool) bool {
	for l := line; l <= line+3; l++ {
		if traced[l] {
			return true
		}
	}
	return false
}

var tracerRecv = regexp.MustCompile(`(?i)(tracer|otel\.Tracer\([^)]*\)|trace\.\w+\([^)]*\))\.Start$`)

func isTracer(callee string) bool { return tracerRecv.MatchString(callee) }

func nextNamed(n *tsnode.Node) *tsnode.Node {
	p := n.Parent()
	if p == nil {
		return nil
	}
	kids := p.NamedKids()
	for i, k := range kids {
		if k == n {
			for _, nx := range kids[i+1:] {
				if nx.Kind() != "attribute_item" && nx.Kind() != "line_comment" {
					return nx
				}
			}
		}
	}
	return nil
}
