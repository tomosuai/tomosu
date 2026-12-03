// Copyright 2026 Tomosu AI Inc and the Tomosu contributors
// SPDX-License-Identifier: AGPL-3.0-only
// Additional terms under AGPL section 7 apply: see ADDITIONAL-TERMS.md.

package golang

// Fix templates for Go. The one action, insert-after, adds a
// statement on its own line after the statement holding the site and its
// `if err != nil` check, which is where cleanup such as
// `defer resp.Body.Close()` belongs. It applies only when that is provably
// safe for this exact code; otherwise it returns fixspec.NotApplicable and the
// finding keeps its written guidance.

import (
	"errors"
	"regexp"
	"sort"
	"strings"

	"github.com/tomosuai/tomosu/engine/fixspec"
	"github.com/tomosuai/tomosu/engine/indexer"
	"github.com/tomosuai/tomosu/engine/indexer/fixtext"
	"github.com/tomosuai/tomosu/engine/indexer/tsnode"
)

type goFixer struct {
	src  []byte
	root *node
	site *indexer.Site
	node *node
	buf  *fixtext.Buf
}

// FixEdits implements indexer.Fixer.
func (ix *Indexer) FixEdits(f *indexer.File, src []byte, site *indexer.Site, spec *fixspec.Spec, marker string) ([]fixspec.Edit, error) {
	if len(spec.Imports) > 0 || len(spec.AsyncImports) > 0 {
		return nil, fixspec.NotApplicable{Reason: "the template adds imports, which Go fixes do not support yet"}
	}
	if err := ix.ready(); err != nil {
		return nil, err
	}
	tree := ix.p.Parse(src, nil)
	if tree == nil {
		return nil, errors.New("parser returned no tree")
	}
	root := tsnode.CopyTree(tree, src, ix.kinds)
	tree.Close()
	if root.HasError() {
		return nil, fixspec.NotApplicable{Reason: "the file does not parse cleanly"}
	}
	if site.Kind != indexer.SiteCall {
		return nil, fixspec.NotApplicable{Reason: "Go fixes need a call site"}
	}
	n := findCall(root, src, site)
	if n == nil {
		return nil, fixspec.NotApplicable{Reason: "the code no longer matches the finding"}
	}
	fx := &goFixer{src: src, root: root, site: site, node: n, buf: fixtext.New(src, marker)}
	for _, st := range spec.Steps {
		var err error
		switch st.Action {
		case fixspec.InsertAfter:
			err = fx.insertAfter(st)
		default:
			err = fixspec.NotApplicable{Reason: st.Action + " is not supported for Go"}
		}
		if err != nil {
			return nil, err
		}
	}
	sort.SliceStable(fx.buf.Edits, func(i, j int) bool { return fx.buf.Edits[i].Offset < fx.buf.Edits[j].Offset })
	return fx.buf.Edits, nil
}

// findCall returns the call expression a site was recorded for, telling apart
// calls that start at the same place by the name being called.
func findCall(root *node, src []byte, s *indexer.Site) *node {
	want, _ := s.Facts["name"].(string)
	var found *node
	var walk func(*node)
	walk = func(n *node) {
		if found != nil || int(n.Row())+1 > s.Line {
			return
		}
		if n.Kind() == "call_expression" && int(n.Row())+1 == s.Line && int(n.Col())+1 == s.Col {
			if want == "" || lastSeg(calledText(n, src)) == want {
				found = n
				return
			}
		}
		for _, c := range n.Kids() {
			walk(c)
		}
	}
	walk(root)
	return found
}

func calledText(call *node, src []byte) string {
	if fn := call.ChildByFieldName("function"); fn != nil {
		return fn.Utf8Text(src)
	}
	return ""
}

// statements returns a block's statements, without comments.
func statements(block *node) []*node {
	var out []*node
	for _, c := range block.NamedKids() {
		switch c.Kind() {
		case "comment":
		case "statement_list":
			out = append(out, statements(c)...)
		default:
			out = append(out, c)
		}
	}
	return out
}

func (fx *goFixer) text(n *node) string { return n.Utf8Text(fx.src) }

func (fx *goFixer) insertAfter(st fixspec.Step) error {
	// The call must be the whole right side of `res, err := call(...)`.
	list := fx.node.Parent()
	if list == nil || list.Kind() != "expression_list" || len(list.NamedKids()) != 1 {
		return fixspec.NotApplicable{Reason: "the call's result is not assigned on its own"}
	}
	stmt := list.Parent()
	if stmt == nil || (stmt.Kind() != "short_var_declaration" && stmt.Kind() != "assignment_statement") || list.Field() != "right" {
		return fixspec.NotApplicable{Reason: "the call's result is not assigned on its own"}
	}
	left := stmt.ChildByFieldName("left")
	if left == nil || len(left.NamedKids()) != 2 {
		return fixspec.NotApplicable{Reason: "the call's result and error are not assigned to two names"}
	}
	resN, errN := left.NamedKids()[0], left.NamedKids()[1]
	if resN.Kind() != "identifier" || errN.Kind() != "identifier" || fx.text(resN) == "_" {
		return fixspec.NotApplicable{Reason: "the result is not kept in a variable"}
	}
	if fx.text(errN) == "_" {
		return fixspec.NotApplicable{Reason: "the error is discarded, so the result may be nil"}
	}
	res, errName := fx.text(resN), fx.text(errN)

	// Not in a loop or a closure: a defer there runs at the wrong time.
	var fn *node
	for p := stmt.Parent(); p != nil; p = p.Parent() {
		switch p.Kind() {
		case "for_statement":
			return fixspec.NotApplicable{Reason: "the call is inside a loop, where a defer would hold every result until the function returns"}
		case "func_literal":
			return fixspec.NotApplicable{Reason: "the call is inside a function literal"}
		case "function_declaration", "method_declaration":
			fn = p
		}
		if fn != nil {
			break
		}
	}
	if fn == nil {
		return fixspec.NotApplicable{Reason: "the call is not inside a function"}
	}

	// The next statement must be `if err != nil { ...; return }`, so the
	// inserted line only runs when the result is valid.
	block := stmt.Parent()
	if block == nil {
		return fixspec.NotApplicable{Reason: "unexpected statement layout"}
	}
	sibs := statements(block)
	var check *node
	for i, s := range sibs {
		if s == stmt && i+1 < len(sibs) {
			check = sibs[i+1]
		}
	}
	if check == nil || check.Kind() != "if_statement" || check.ChildByFieldName("initializer") != nil ||
		check.ChildByFieldName("alternative") != nil {
		return fixspec.NotApplicable{Reason: "the error is not checked right after the call"}
	}
	cond := check.ChildByFieldName("condition")
	if cond == nil || strings.Join(strings.Fields(fx.text(cond)), " ") != errName+" != nil" {
		return fixspec.NotApplicable{Reason: "the error is not checked right after the call"}
	}
	body := check.ChildByFieldName("consequence")
	if body == nil {
		return fixspec.NotApplicable{Reason: "the error check has no body"}
	}
	stmts := statements(body)
	if len(stmts) == 0 || !exitsFunction(stmts[len(stmts)-1], fx.src) {
		return fixspec.NotApplicable{Reason: "the error check does not leave the function"}
	}
	if check.EndRow() == stmt.EndRow() {
		return fixspec.NotApplicable{Reason: "the error check shares a line with the call"}
	}

	// The result must not escape: only its fields are read, and a field passed
	// to a call only goes to the reader calls the template allows.
	var allowed *regexp.Regexp
	if st.Calls != "" {
		var err error
		if allowed, err = regexp.Compile(st.Calls); err != nil {
			return err
		}
	}
	// The field the statement releases (Body in {result}.Body.Close()) is the
	// one that must stay with allowed readers; other fields are plain values.
	closed := ""
	if m := regexp.MustCompile(`\{result\}\.([A-Za-z_]\w*)\.`).FindStringSubmatch(st.Statement); m != nil {
		closed = m[1]
	}
	if reason := fx.escapes(fn, resN, res, closed, allowed); reason != "" {
		return fixspec.NotApplicable{Reason: reason}
	}

	text := strings.ReplaceAll(st.Statement, fixspec.PhResult, res)
	text = strings.ReplaceAll(text, fixspec.PhFunction, fx.site.Symbol)
	if regexp.MustCompile(`\{[a-z_]+\}`).MatchString(text) {
		return fixspec.NotApplicable{Reason: "the template uses a placeholder Go fixes do not support"}
	}
	indent := fx.buf.IndentOf(int(stmt.StartByte()))
	fx.buf.Insert(fx.buf.LineEnd(int(check.EndByte())), "\n"+indent+text+fx.buf.Marker)
	return nil
}

// exitsFunction reports whether a statement leaves the function: a return, a
// panic, or a call to log.Fatal*/os.Exit.
func exitsFunction(s *node, src []byte) bool {
	switch s.Kind() {
	case "return_statement":
		return true
	case "expression_statement":
		if c := s.NamedChild(0); c != nil && c.Kind() == "call_expression" {
			fn := strings.TrimSpace(calledText(c, src))
			return fn == "panic" || fn == "os.Exit" || strings.HasPrefix(fn, "log.Fatal") || strings.HasPrefix(fn, "log.Panic")
		}
	}
	return false
}

// escapes returns why res (declared at decl) may outlive the function or be
// handed elsewhere, or "" when every use only reads one of its fields.
func (fx *goFixer) escapes(fn, decl *node, res, closed string, allowed *regexp.Regexp) string {
	reason := ""
	var walk func(n *node, inClosure bool)
	walk = func(n *node, inClosure bool) {
		if reason != "" {
			return
		}
		if n.Kind() == "func_literal" {
			inClosure = true
		}
		if n.Kind() == "identifier" && n != decl && fx.text(n) == res {
			reason = fx.useProblem(n, inClosure, closed, allowed)
			if reason != "" {
				return
			}
		}
		for _, c := range n.Kids() {
			walk(c, inClosure)
		}
	}
	walk(fn, false)
	return reason
}

func (fx *goFixer) useProblem(id *node, inClosure bool, closed string, allowed *regexp.Regexp) string {
	if inClosure {
		return "the result is used inside a function literal"
	}
	sel := id.Parent()
	if sel == nil || sel.Kind() != "selector_expression" || id.Field() != "operand" {
		return "the result is used as a whole (returned, stored, passed on or reassigned)"
	}
	p := sel.Parent()
	if p != nil && p.Kind() == "unary_expression" && strings.HasPrefix(fx.text(p), "&") {
		return "the address of a field of the result is taken"
	}
	if p != nil && p.Kind() == "expression_list" && p.Field() == "left" {
		return "a field of the result is assigned"
	}
	field := sel.ChildByFieldName("field")
	if closed != "" && (field == nil || fx.text(field) != closed) {
		return "" // a plain field such as StatusCode or Header
	}
	// The released field passed to a call must go to an allowed reader.
	if p != nil && p.Kind() == "argument_list" {
		call := p.Parent()
		if allowed == nil || call == nil || !allowed.MatchString(strings.TrimSpace(calledText(call, fx.src))) {
			return "a field of the result is passed to " + strings.TrimSpace(calledText(call, fx.src))
		}
		// A wrapper such as json.NewDecoder must be used in the same
		// expression, not kept for later.
		name := lastSeg(calledText(call, fx.src))
		if strings.HasPrefix(name, "New") {
			if up := call.Parent(); up == nil || up.Kind() != "selector_expression" || up.Parent() == nil || up.Parent().Kind() != "call_expression" {
				return "a reader wrapping the result is kept for later"
			}
		}
		return ""
	}
	// Anything else done with the released field directly (returned, stored,
	// sent) hands it on; calling its own methods (Body.Close) is fine.
	if p != nil && p.Kind() == "selector_expression" {
		return ""
	}
	return "the result's " + closed + " is handed on"
}
