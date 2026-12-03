// Copyright 2026 Tomosu AI Inc and the Tomosu contributors
// SPDX-License-Identifier: AGPL-3.0-only
// Additional terms under AGPL section 7 apply: see ADDITIONAL-TERMS.md.

// Package tsnode copies a tree-sitter parse tree into plain Go values.
//
// Every call into tree-sitter crosses cgo, and the fact walkers ask for the
// same nodes many times over, so each file's tree is copied once and all
// analysis runs on the copy. Language indexers (python, javascript) share it.
package tsnode

import (
	"sort"

	sitter "github.com/tree-sitter/go-tree-sitter"
)

// Node is a Go copy of a tree-sitter node.
type Node struct {
	kind             string
	named            bool
	field            string // field name in the parent ("" if none)
	start, end       uint
	row, col         uint
	endRow           uint
	isError, missing bool
	hasError         bool
	parent           *Node
	kids, namedKids  []*Node
}

// Kind, IsNamed, Field and the accessors below read the copied node; none of
// them calls into tree-sitter.
func (n *Node) Kind() string               { return n.kind }
func (n *Node) IsNamed() bool              { return n.named }
func (n *Node) Field() string              { return n.field }
func (n *Node) StartByte() uint            { return n.start }
func (n *Node) EndByte() uint              { return n.end }
func (n *Node) Row() uint                  { return n.row }
func (n *Node) Col() uint                  { return n.col }
func (n *Node) EndRow() uint               { return n.endRow }
func (n *Node) IsError() bool              { return n.isError }
func (n *Node) IsMissing() bool            { return n.missing }
func (n *Node) HasError() bool             { return n.hasError }
func (n *Node) Parent() *Node              { return n.parent }
func (n *Node) ChildCount() uint           { return uint(len(n.kids)) }
func (n *Node) NamedChildCount() uint      { return uint(len(n.namedKids)) }
func (n *Node) Utf8Text(src []byte) string { return string(src[n.start:n.end]) }

// Kids returns every child, named or not.
func (n *Node) Kids() []*Node { return n.kids }

// NamedKids returns the named children.
func (n *Node) NamedKids() []*Node { return n.namedKids }

func (n *Node) Child(i uint) *Node {
	if int(i) < len(n.kids) {
		return n.kids[i]
	}
	return nil
}

func (n *Node) NamedChild(i uint) *Node {
	if int(i) < len(n.namedKids) {
		return n.namedKids[i]
	}
	return nil
}

// ChildByFieldName returns the first child in the named field.
func (n *Node) ChildByFieldName(f string) *Node {
	for _, k := range n.kids {
		if k.field == f {
			return k
		}
	}
	return nil
}

// KindTable caches node-kind names and namedness by kind id.
type KindTable struct {
	lang  *sitter.Language
	names map[uint16]string
	named map[uint16]bool
}

// NewKindTable returns a cache for one grammar.
func NewKindTable(l *sitter.Language) *KindTable {
	return &KindTable{lang: l, names: map[uint16]string{}, named: map[uint16]bool{}}
}

func (t *KindTable) get(id uint16) (string, bool) {
	if s, ok := t.names[id]; ok {
		return s, t.named[id]
	}
	s := t.lang.NodeKindForId(id)
	nm := t.lang.NodeKindIsNamed(id)
	t.names[id], t.named[id] = s, nm
	return s, nm
}

// CopyTree copies a parse tree. Rows and columns come from a line table built
// from the source, not from tree-sitter.
func CopyTree(tree *sitter.Tree, src []byte, kinds *KindTable) *Node {
	lines := []uint{0}
	for i, b := range src {
		if b == '\n' {
			lines = append(lines, uint(i+1))
		}
	}
	pos := func(off uint) (uint, uint) {
		r := sort.Search(len(lines), func(i int) bool { return lines[i] > off }) - 1
		return uint(r), off - lines[r]
	}
	fileHasErrors := tree.RootNode().HasError()
	c := tree.Walk()
	defer c.Close()
	mk := func(p *Node) *Node {
		tn := c.Node()
		k, named := kinds.get(tn.KindId())
		n := &Node{kind: k, named: named, start: tn.StartByte(), end: tn.EndByte(), parent: p}
		n.row, n.col = pos(n.start)
		n.endRow, _ = pos(n.end)
		if fileHasErrors {
			n.isError, n.missing = tn.IsError(), tn.IsMissing()
		}
		if p != nil {
			n.field = c.FieldName()
		}
		return n
	}
	root := mk(nil)
	var rec func(p *Node)
	rec = func(p *Node) {
		if !c.GotoFirstChild() {
			return
		}
		for {
			n := mk(p)
			p.kids = append(p.kids, n)
			if n.named {
				p.namedKids = append(p.namedKids, n)
			}
			rec(n)
			if n.isError || n.missing || n.hasError {
				p.hasError = true
			}
			if !c.GotoNextSibling() {
				break
			}
		}
		c.GotoParent()
	}
	rec(root)
	if root.isError || root.missing {
		root.hasError = true
	}
	return root
}

// CountErrors returns the number of error or missing nodes in a tree.
func CountErrors(n *Node) int {
	if n == nil {
		return 0
	}
	count := 0
	if n.isError || n.missing {
		count++
	}
	for _, k := range n.kids {
		count += CountErrors(k)
	}
	return count
}
