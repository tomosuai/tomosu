// Package spans records which code runs inside a trace span the code opens
// itself: a `with tracer.start_as_current_span(...)` block, a function
// decorated to be traced (@tracer.start_as_current_span, @observe,
// @traceable, #[instrument]), a callback given to startActiveSpan, or the
// rest of a Go function after tracer.Start. Tracing rules read it to know
// whether a call (a model call, a tool) is recorded in a trace.
//
// Facts: every site except functions gets in_span (bool); function sites get
// traced (the whole function runs in a span it opens or is decorated with).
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
	var covered []rng
	traced := map[int]bool{} // function start lines traced as a whole
	line := func(n *tsnode.Node) int { return int(n.Row()) + 1 }
	end := func(n *tsnode.Node) int { return int(n.EndRow()) + 1 }
	var walk func(n *tsnode.Node)
	walk = func(n *tsnode.Node) {
		switch lang {
		case "python":
			switch n.Kind() {
			case "with_statement":
				for _, c := range n.Kids() {
					if c.Kind() == "with_clause" && spanCall.MatchString(c.Utf8Text(src)) {
						if body := n.ChildByFieldName("body"); body != nil {
							covered = append(covered, rng{line(body), end(body)})
						}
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
	inSpan := func(l int) bool {
		for _, r := range covered {
			if l >= r.from && l <= r.to {
				return true
			}
		}
		return false
	}
	for i := range f.Sites {
		s := &f.Sites[i]
		if s.Kind == indexer.SiteFunction {
			s.Facts["traced"] = traced[s.Line] || decoratedAbove(s.Line, traced)
			continue
		}
		s.Facts["in_span"] = inSpan(s.Line)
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
