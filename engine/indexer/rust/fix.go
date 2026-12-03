// Copyright 2026 Tomosu AI Inc and the Tomosu contributors
// SPDX-License-Identifier: AGPL-3.0-only
// Additional terms under AGPL section 7 apply: see ADDITIONAL-TERMS.md.

package rust

// Fix templates for Rust. Both actions only insert a method
// call into an expression: after the site's call (append-call, e.g. a builder
// setting) or just before the site's method in its chain (insert-in-chain,
// e.g. .inspect_err(..) before .unwrap_or_default()). Anything the template
// cannot do safely for this exact code returns fixspec.NotApplicable, and the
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

type rsFixer struct {
	src  []byte
	root *node
	site *indexer.Site
	node *node
	buf  *fixtext.Buf
}

// FixEdits implements indexer.Fixer.
func (ix *Indexer) FixEdits(f *indexer.File, src []byte, site *indexer.Site, spec *fixspec.Spec, marker string) ([]fixspec.Edit, error) {
	if len(spec.Imports) > 0 || len(spec.AsyncImports) > 0 {
		return nil, fixspec.NotApplicable{Reason: "the template adds imports, which Rust fixes do not support yet"}
	}
	if site.Kind != indexer.SiteCall {
		return nil, fixspec.NotApplicable{Reason: "Rust fixes need a call site"}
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
	n := findRustCall(root, src, site)
	if n == nil {
		return nil, fixspec.NotApplicable{Reason: "the code no longer matches the finding"}
	}
	fx := &rsFixer{src: src, root: root, site: site, node: n, buf: fixtext.New(src, marker)}
	fx.buf.NoMark = fx.noMark
	for _, st := range spec.Steps {
		var err error
		switch st.Action {
		case fixspec.AppendCall:
			err = fx.appendCall(st)
		case fixspec.InsertInChain:
			err = fx.insertInChain(st)
		default:
			err = fixspec.NotApplicable{Reason: st.Action + " is not supported for Rust"}
		}
		if err != nil {
			return nil, err
		}
	}
	sort.SliceStable(fx.buf.Edits, func(i, j int) bool { return fx.buf.Edits[i].Offset < fx.buf.Edits[j].Offset })
	return fx.buf.Edits, nil
}

// findRustCall returns the call a site was recorded for. A method call's
// site is anchored on the method name (see walker.call), a path call's on
// the call itself.
func findRustCall(root *node, src []byte, s *indexer.Site) *node {
	want, _ := s.Facts["name"].(string)
	var found *node
	var walk func(*node)
	walk = func(n *node) {
		if found != nil || int(n.Row())+1 > s.Line {
			return
		}
		if n.Kind() == "call_expression" {
			if fn := n.ChildByFieldName("function"); fn != nil {
				if fn.Kind() == "field_expression" {
					if f := fn.ChildByFieldName("field"); f != nil && int(f.Row())+1 == s.Line && int(f.Col())+1 == s.Col && f.Utf8Text(src) == want {
						found = n
						return
					}
				} else if int(n.Row())+1 == s.Line && int(n.Col())+1 == s.Col && pathName(fn, src) == want {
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

// pathName is the last segment of a called path, without generic arguments.
func pathName(fn *node, src []byte) string {
	t := fn.Utf8Text(src)
	if i := strings.Index(t, "::<"); i >= 0 {
		t = t[:i]
	}
	if i := strings.LastIndex(t, "::"); i >= 0 {
		t = t[i+2:]
	}
	return strings.TrimSpace(t)
}

// noMark reports whether a line end lies inside a string or a comment.
func (fx *rsFixer) noMark(off int) bool {
	hit := false
	var walk func(*node)
	walk = func(n *node) {
		if hit || int(n.StartByte()) >= off || int(n.EndByte()) <= off {
			return
		}
		switch n.Kind() {
		case "string_literal", "raw_string_literal", "block_comment", "line_comment":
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

var placeholder = regexp.MustCompile(`\{[a-z_]+\}`)

func (fx *rsFixer) fill(text string) (string, error) {
	fn := strings.NewReplacer(`"`, "", `\`, "", "{", "", "}", "").Replace(fx.site.Symbol)
	if fn == "" {
		fn = "(module)"
	}
	text = strings.ReplaceAll(text, fixspec.PhFunction, fn)
	if placeholder.MatchString(text) {
		return "", fixspec.NotApplicable{Reason: "the template uses a placeholder Rust fixes do not support"}
	}
	return text, nil
}

// appendCall adds a method call right after the site's call.
func (fx *rsFixer) appendCall(st fixspec.Step) error {
	callee, _ := fx.site.Facts["callee"].(string)
	value := ""
	for _, v := range st.Values {
		if regexp.MustCompile(v.When).MatchString(callee) {
			value = v.Value
			break
		}
	}
	if value == "" {
		return nil // this step is for other callees
	}
	text, err := fx.fill(value)
	if err != nil {
		return err
	}
	end := int(fx.node.EndByte())
	fx.buf.Insert(end, text)
	fx.buf.MarkLine(end)
	return nil
}

// insertInChain adds a method call just before the site's method, when the
// value that method receives comes from a call Calls allows (through .await).
func (fx *rsFixer) insertInChain(st fixspec.Step) error {
	fn := fx.node.ChildByFieldName("function")
	if fn == nil || fn.Kind() != "field_expression" {
		return fixspec.NotApplicable{Reason: "the call is not a method call in a chain"}
	}
	recv := fn.ChildByFieldName("value")
	if recv == nil {
		return fixspec.NotApplicable{Reason: "the call is not a method call in a chain"}
	}
	if st.Calls != "" {
		re, err := regexp.Compile(st.Calls)
		if err != nil {
			return err
		}
		src := recv
		if src.Kind() == "await_expression" && src.NamedChild(0) != nil {
			src = src.NamedChild(0)
		}
		ok := false
		if src.Kind() == "call_expression" {
			if f := src.ChildByFieldName("function"); f != nil && f.Kind() == "field_expression" {
				if m := f.ChildByFieldName("field"); m != nil && re.MatchString(m.Utf8Text(fx.src)) {
					ok = true
				}
			}
		}
		if !ok {
			return fixspec.NotApplicable{Reason: "the value is not known to come straight from a call that returns a Result"}
		}
	}
	var dot *node
	for _, c := range fn.Kids() {
		if c.Kind() == "." {
			dot = c
		}
	}
	if dot == nil {
		return fixspec.NotApplicable{Reason: "unexpected method call shape"}
	}
	text, err := fx.fill(st.Statement)
	if err != nil {
		return err
	}
	if fx.buf.StartsLine(int(dot.StartByte())) && recv.EndRow() < dot.Row() {
		// One method per line: add ours on its own line, same indentation.
		at := fx.buf.LineEnd(int(recv.EndByte()))
		mark := fx.buf.Marker
		if fx.noMark(at) {
			mark = ""
		}
		fx.buf.Insert(at, "\n"+fx.buf.IndentOf(int(dot.StartByte()))+text+mark)
		return nil
	}
	at := int(recv.EndByte())
	fx.buf.Insert(at, text)
	fx.buf.MarkLine(at)
	return nil
}
