// Copyright 2026 Tomosu AI Inc and the Tomosu contributors
// SPDX-License-Identifier: AGPL-3.0-only
// Additional terms under AGPL section 7 apply: see ADDITIONAL-TERMS.md.

package javascript

// Fix templates for JavaScript and TypeScript. Every action
// only inserts text: a statement in a catch handler, or a property in a call's
// options object. Anything the template cannot do safely for this exact code
// returns fixspec.NotApplicable, and the finding keeps its written guidance.

import (
	"errors"
	"fmt"
	"regexp"
	"sort"
	"strings"

	"github.com/tomosuai/tomosu/engine/fixspec"
	"github.com/tomosuai/tomosu/engine/indexer"
	"github.com/tomosuai/tomosu/engine/indexer/fixtext"
	"github.com/tomosuai/tomosu/engine/indexer/tsnode"
)

var fixSiteKinds = map[string][]string{
	indexer.SiteCall:   {"call_expression"},
	indexer.SiteExcept: {"catch_clause"},
	indexer.SiteLoop:   {"for_statement", "for_in_statement", "while_statement", "do_statement"},
}

type jsFixer struct {
	src   []byte
	root  *node
	site  *indexer.Site
	node  *node
	buf   *fixtext.Buf
	semi  bool
	async bool
}

// FixEdits implements indexer.Fixer.
func (ix *Indexer) FixEdits(f *indexer.File, src []byte, site *indexer.Site, spec *fixspec.Spec, marker string) ([]fixspec.Edit, error) {
	if len(spec.Imports) > 0 || len(spec.AsyncImports) > 0 {
		return nil, fixspec.NotApplicable{Reason: "the template adds imports, which JavaScript and TypeScript fixes do not support yet"}
	}
	pr, err := ix.parserFor(ix.grammar(f.Path))
	if err != nil {
		return nil, err
	}
	tree := pr.p.Parse(src, nil)
	if tree == nil {
		return nil, errors.New("parser returned no tree")
	}
	root := tsnode.CopyTree(tree, src, pr.kinds)
	tree.Close()
	if root.HasError() {
		return nil, fixspec.NotApplicable{Reason: "the file does not parse cleanly"}
	}
	n := findFixSite(root, src, site)
	if n == nil {
		return nil, fixspec.NotApplicable{Reason: "the code no longer matches the finding"}
	}
	fx := &jsFixer{src: src, root: root, site: site, node: n, buf: fixtext.New(src, marker), semi: usesSemicolons(root, src)}
	fx.buf.NoMark = fx.noMark
	fx.async, _ = site.Facts["in_async"].(bool)
	if len(spec.RequiresUnused) > 0 {
		used := map[string]bool{}
		collectIdentifiers(enclosingFunction(n), src, used)
		for _, name := range spec.RequiresUnused {
			if used[name] {
				return nil, fixspec.NotApplicable{Reason: fmt.Sprintf("the name %q is already used in this function", name)}
			}
		}
	}
	for _, st := range spec.Steps {
		var err error
		switch st.Action {
		case fixspec.InsertInHandler:
			err = fx.insertInHandlers(st)
		case fixspec.AddOption:
			err = fx.addOption(st)
		default:
			err = fixspec.NotApplicable{Reason: st.Action + " is not supported for JavaScript and TypeScript"}
		}
		if err != nil {
			return nil, err
		}
	}
	sort.SliceStable(fx.buf.Edits, func(i, j int) bool { return fx.buf.Edits[i].Offset < fx.buf.Edits[j].Offset })
	return fx.buf.Edits, nil
}

// findFixSite returns the node a site was recorded for. A chained call such
// as fetch(u).then(...) starts where fetch(u) does, so calls are told apart
// by the name being called.
func findFixSite(root *node, src []byte, s *indexer.Site) *node {
	kinds := fixSiteKinds[s.Kind]
	want := ""
	if s.Kind == indexer.SiteCall {
		want, _ = s.Facts["name"].(string)
	}
	var found *node
	var walk func(*node)
	walk = func(n *node) {
		if found != nil || int(n.Row())+1 > s.Line {
			return
		}
		if int(n.Row())+1 == s.Line && int(n.Col())+1 == s.Col {
			for _, k := range kinds {
				if n.Kind() == k && (want == "" || calledName(n, src) == want) {
					found = n
					return
				}
			}
		}
		for _, c := range n.Kids() {
			walk(c)
		}
	}
	walk(root)
	return found
}

// calledName is the last name in a call's function expression.
func calledName(call *node, src []byte) string {
	fn := call.ChildByFieldName("function")
	if fn == nil {
		return ""
	}
	switch fn.Kind() {
	case "identifier":
		return fn.Utf8Text(src)
	case "member_expression":
		if p := fn.ChildByFieldName("property"); p != nil {
			return p.Utf8Text(src)
		}
	}
	return ""
}

func enclosingFunction(n *node) *node {
	for p := n.Parent(); p != nil; p = p.Parent() {
		switch p.Kind() {
		case "function_declaration", "function_expression", "arrow_function", "method_definition", "generator_function_declaration":
			return p
		}
	}
	for p := n; p != nil; p = p.Parent() {
		if p.Parent() == nil {
			return p
		}
	}
	return n
}

func collectIdentifiers(n *node, src []byte, out map[string]bool) {
	if n == nil {
		return
	}
	switch n.Kind() {
	case "identifier", "shorthand_property_identifier", "shorthand_property_identifier_pattern":
		out[n.Utf8Text(src)] = true
	}
	for _, c := range n.Kids() {
		collectIdentifiers(c, src, out)
	}
}

// usesSemicolons reports whether the file ends its statements with
// semicolons, so an inserted statement follows the same style.
func usesSemicolons(root *node, src []byte) bool {
	with, without := 0, 0
	var walk func(*node)
	walk = func(n *node) {
		switch n.Kind() {
		case "expression_statement", "lexical_declaration", "variable_declaration", "return_statement", "throw_statement":
			if strings.HasSuffix(strings.TrimSpace(n.Utf8Text(src)), ";") {
				with++
			} else {
				without++
			}
		}
		for _, c := range n.NamedKids() {
			walk(c)
		}
	}
	walk(root)
	return with >= without
}

// noMark reports whether a line end lies where a // comment would change
// the program: inside a string, template, regular expression or comment, or
// inside JSX, where it would be rendered as text.
func (fx *jsFixer) noMark(off int) bool {
	hit := false
	var walk func(*node)
	walk = func(n *node) {
		if hit || int(n.StartByte()) >= off || int(n.EndByte()) <= off {
			return
		}
		k := n.Kind()
		if k == "string" || k == "template_string" || k == "regex" || k == "comment" || strings.HasPrefix(k, "jsx_") {
			hit = true
			return
		}
		for _, c := range n.Kids() {
			walk(c)
		}
	}
	walk(fx.root)
	return hit
}

func (fx *jsFixer) end(text string) string {
	if fx.semi {
		return text + ";"
	}
	return text
}

var simpleName = regexp.MustCompile(`^[A-Za-z_$][A-Za-z0-9_$]*$`)

// fill replaces placeholders. errName is the catch binding ("" outside a
// handler).
func (fx *jsFixer) fill(text, errName string) (string, error) {
	if strings.Contains(text, fixspec.PhLoopVar) || strings.Contains(text, fixspec.PhResult) {
		return "", fixspec.NotApplicable{Reason: "the template uses a placeholder JavaScript fixes do not support"}
	}
	if strings.Contains(text, fixspec.PhError) {
		if errName == "" {
			return "", fixspec.NotApplicable{Reason: "the handler does not bind the error"}
		}
		text = strings.ReplaceAll(text, fixspec.PhError, errName)
	}
	fn := fx.site.Symbol
	if fn == "" {
		fn = "(module)"
	}
	text = strings.ReplaceAll(text, fixspec.PhFunction, strings.NewReplacer(`"`, "", `\`, "").Replace(fn))
	text = strings.ReplaceAll(text, fixspec.PhLogger, "console")
	if strings.Contains(text, "await ") && !fx.async {
		return "", fixspec.NotApplicable{Reason: "the template waits with await, and this code is not async"}
	}
	return text, nil
}

// --- insert-in-handler ---

func (fx *jsFixer) insertInHandlers(st fixspec.Step) error {
	var handlers []*node
	switch fx.site.Kind {
	case indexer.SiteExcept:
		handlers = []*node{fx.node}
	case indexer.SiteLoop:
		handlers = loopCatches(fx.node)
		if len(handlers) == 0 {
			return fixspec.NotApplicable{Reason: "no error handler in the loop keeps retrying"}
		}
	default:
		return fixspec.NotApplicable{Reason: "insert-in-handler needs a catch or loop site"}
	}
	for _, h := range handlers {
		if err := fx.insertInCatch(h, st); err != nil {
			return err
		}
	}
	return nil
}

func (fx *jsFixer) insertInCatch(h *node, st fixspec.Step) error {
	body := h.ChildByFieldName("body")
	if body == nil || body.Kind() != "statement_block" {
		return fixspec.NotApplicable{Reason: "the handler has no block"}
	}
	errName := ""
	if p := h.ChildByFieldName("parameter"); p != nil {
		if p.Kind() != "identifier" || !simpleName.MatchString(p.Utf8Text(fx.src)) {
			return fixspec.NotApplicable{Reason: "the handler destructures the error"}
		}
		errName = p.Utf8Text(fx.src)
	} else if strings.Contains(st.Statement, fixspec.PhError) {
		// Bind the error as `err` (optional catch binding is ES2019), unless
		// the handler already uses that name for something else.
		used := map[string]bool{}
		collectIdentifiers(body, fx.src, used)
		if used["err"] {
			return fixspec.NotApplicable{Reason: "the handler binds no error and already uses the name err"}
		}
		kw := h.Child(0)
		if kw == nil || kw.Kind() != "catch" {
			return fixspec.NotApplicable{Reason: "unexpected catch clause shape"}
		}
		errName = "err"
		fx.buf.Insert(int(kw.EndByte()), " (err)")
	}
	text, err := fx.fill(st.Statement, errName)
	if err != nil {
		return err
	}
	text = fx.end(text)
	var real, comments []*node
	for _, c := range body.NamedKids() {
		switch c.Kind() {
		case "comment":
			comments = append(comments, c)
		case "empty_statement":
		default:
			real = append(real, c)
		}
	}
	outer := fx.buf.IndentOf(int(body.StartByte()))
	inner := outer + fx.indentUnit(h)
	if len(real) > 0 {
		first, last := real[0], real[len(real)-1]
		if first.Row() == body.Row() {
			return fixspec.NotApplicable{Reason: "the handler is written on one line"}
		}
		if last.EndRow() >= body.EndRow() {
			return fixspec.NotApplicable{Reason: "the handler's closing brace shares a line with code"}
		}
		indent := fx.buf.IndentOf(int(first.StartByte()))
		switch last.Kind() {
		case "return_statement", "throw_statement", "continue_statement", "break_statement":
			if !fx.buf.StartsLine(int(last.StartByte())) {
				return fixspec.NotApplicable{Reason: "the handler's last statement shares a line"}
			}
			fx.buf.Insert(fx.buf.LineStart(int(last.StartByte())), indent+text+fx.buf.Marker+"\n")
		default:
			fx.buf.Insert(fx.buf.LineEnd(int(last.EndByte())), "\n"+indent+text+fx.buf.Marker)
		}
		return nil
	}
	if body.EndRow() == body.Row() {
		// `catch (e) {}` or `{ /* ignore */ }`: open it onto its own lines,
		// inserting just before the closing brace.
		closeAt := int(body.EndByte()) - 1
		fx.buf.Insert(closeAt, "\n"+inner+text+fx.buf.Marker+"\n"+outer)
		return nil
	}
	if n := len(comments); n > 0 && comments[n-1].EndRow() < body.EndRow() && fx.buf.StartsLine(int(comments[n-1].StartByte())) {
		c := comments[n-1]
		fx.buf.Insert(fx.buf.LineEnd(int(c.EndByte())), "\n"+fx.buf.IndentOf(int(c.StartByte()))+text+fx.buf.Marker)
		return nil
	}
	if len(comments) > 0 {
		return fixspec.NotApplicable{Reason: "the handler's comments share lines with its braces"}
	}
	fx.buf.Insert(int(body.StartByte())+1, "\n"+inner+text+fx.buf.Marker)
	return nil
}

// indentUnit guesses one indentation level from the try block the handler
// belongs to.
func (fx *jsFixer) indentUnit(h *node) string {
	try := h.Parent()
	if try != nil && try.Kind() == "try_statement" {
		if b := try.ChildByFieldName("body"); b != nil {
			for _, s := range b.NamedKids() {
				if s.Kind() != "comment" && s.Row() > b.Row() {
					return fixtext.IndentUnit(fx.buf.IndentOf(int(try.StartByte())), fx.buf.IndentOf(int(s.StartByte())), "  ")
				}
			}
		}
	}
	return "  "
}

// loopCatches returns the catch clauses of try statements that belong to loop
// and keep it going (no throw, return or break).
func loopCatches(loop *node) []*node {
	var out []*node
	body := loop.ChildByFieldName("body")
	if body == nil {
		return nil
	}
	var walk func(*node)
	walk = func(n *node) {
		switch n.Kind() {
		case "function_declaration", "function_expression", "arrow_function", "method_definition", "class_declaration",
			"for_statement", "for_in_statement", "while_statement", "do_statement":
			return
		case "catch_clause":
			if !jsExits(n) {
				out = append(out, n)
			}
		}
		for _, c := range n.NamedKids() {
			walk(c)
		}
	}
	walk(body)
	return out
}

func jsExits(n *node) bool {
	switch n.Kind() {
	case "throw_statement", "return_statement", "break_statement":
		return true
	case "function_declaration", "function_expression", "arrow_function", "method_definition", "class_declaration":
		return false
	}
	for _, c := range n.NamedKids() {
		if jsExits(c) {
			return true
		}
	}
	return false
}

// --- add-option ---

func (fx *jsFixer) addOption(st fixspec.Step) error {
	if fx.site.Kind != indexer.SiteCall || fx.node.Kind() != "call_expression" {
		return fixspec.NotApplicable{Reason: "add-option needs a call site"}
	}
	callee, _ := fx.site.Facts["callee"].(string)
	var val *fixspec.Value
	for i := range st.Values {
		if regexp.MustCompile(st.Values[i].When).MatchString(callee) {
			val = &st.Values[i]
			break
		}
	}
	if val == nil || val.Arg == nil {
		return nil // this step is for other callees; another step may apply
	}
	value, err := fx.fill(val.Value, "")
	if err != nil {
		return err
	}
	prop := st.Option + ": " + value
	args := fx.node.ChildByFieldName("arguments")
	if args == nil || args.Kind() != "arguments" {
		return fixspec.NotApplicable{Reason: "the call's arguments are not a plain list"}
	}
	var list []*node
	for _, a := range args.NamedKids() {
		switch a.Kind() {
		case "comment":
			continue
		case "spread_element":
			return fixspec.NotApplicable{Reason: "the call spreads its arguments, so the option may already be set"}
		}
		list = append(list, a)
	}
	pos := *val.Arg
	if pos < len(list) {
		return fx.addToObject(list[pos], st.Option, prop, args)
	}
	// The options argument is missing: append it, padding skipped positions.
	obj := strings.Repeat("undefined, ", pos-len(list)) + "{ " + prop + " }"
	if len(list) == 0 {
		fx.buf.Insert(int(args.StartByte())+1, obj)
		fx.buf.MarkLine(int(args.EndByte()) - 1)
		return nil
	}
	last := list[len(list)-1]
	if last.Row() > args.Row() && fx.buf.StartsLine(int(last.StartByte())) {
		// One argument per line: add ours on its own line, same style.
		end, trailing := fx.trailingComma(int(last.EndByte()), int(args.EndByte())-1)
		line := "\n" + fx.buf.IndentOf(int(last.StartByte())) + obj
		if trailing {
			fx.buf.Insert(end, line+","+fx.markFor(end))
		} else {
			fx.buf.Insert(end, ","+line+fx.markFor(end))
		}
		return nil
	}
	fx.buf.Insert(int(last.EndByte()), ", "+obj)
	fx.buf.MarkLine(int(args.EndByte()) - 1)
	return nil
}

func (fx *jsFixer) addToObject(o *node, option, prop string, args *node) error {
	if o.Kind() != "object" {
		return fixspec.NotApplicable{Reason: "the call's options are not written inline"}
	}
	var props []*node
	for _, p := range o.NamedKids() {
		if p.Kind() == "comment" {
			continue
		}
		switch p.Kind() {
		case "spread_element":
			return fixspec.NotApplicable{Reason: "the options spread another object, so the option may already be set"}
		case "pair", "method_definition":
			k := p.ChildByFieldName("key")
			if k == nil {
				k = p.ChildByFieldName("name")
			}
			if k == nil || k.Kind() == "computed_property_name" {
				return fixspec.NotApplicable{Reason: "the options use a computed key"}
			}
			if strings.Trim(k.Utf8Text(fx.src), "\"'`") == option {
				return fixspec.NotApplicable{Reason: option + " is already set; changing it is not a drop-in fix"}
			}
		case "shorthand_property_identifier":
			if p.Utf8Text(fx.src) == option {
				return fixspec.NotApplicable{Reason: option + " is already set; changing it is not a drop-in fix"}
			}
		}
		props = append(props, p)
	}
	if len(props) == 0 {
		if o.Row() != o.EndRow() {
			return fixspec.NotApplicable{Reason: "the options object is empty but spans lines"}
		}
		fx.buf.Insert(int(o.StartByte())+1, " "+prop+" ")
		fx.buf.MarkLine(int(args.EndByte()) - 1)
		return nil
	}
	last := props[len(props)-1]
	if last.Row() > o.Row() && fx.buf.StartsLine(int(last.StartByte())) {
		end, trailing := fx.trailingComma(int(last.EndByte()), int(o.EndByte())-1)
		line := "\n" + fx.buf.IndentOf(int(last.StartByte())) + prop
		if trailing {
			fx.buf.Insert(end, line+","+fx.markFor(end))
		} else {
			fx.buf.Insert(end, ","+line+fx.markFor(end))
		}
		return nil
	}
	if last.EndRow() != o.EndRow() {
		return fixspec.NotApplicable{Reason: "the options object has an unusual layout"}
	}
	fx.buf.Insert(int(last.EndByte()), ", "+prop)
	fx.buf.MarkLine(int(args.EndByte()) - 1)
	return nil
}

// trailingComma looks for a comma right after off (before limit), returning
// the offset just past it.
func (fx *jsFixer) trailingComma(off, limit int) (int, bool) {
	for i := off; i < limit; i++ {
		c := fx.src[i]
		if c == ',' {
			return i + 1, true
		}
		if c != ' ' && c != '\t' {
			return off, false
		}
	}
	return off, false
}

// markFor returns the marker for a line we create at off, or "" where a
// comment is not safe.
func (fx *jsFixer) markFor(off int) string {
	if fx.noMark(off) {
		return ""
	}
	return fx.buf.Marker
}
