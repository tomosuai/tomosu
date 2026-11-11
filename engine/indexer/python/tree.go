package python

import (
	"sort"

	sitter "github.com/tree-sitter/go-tree-sitter"
)

// node is a Go copy of a tree-sitter node. The parse tree is copied once per
// file with a cursor, then every analysis pass runs on the copy: each call
// into tree-sitter crosses cgo, and the walkers ask for the same facts many
// times over.
type node struct {
	kind             string
	named            bool
	field            string // field name in the parent ("" if none)
	start, end       uint
	row, col         uint
	endRow           uint
	isError, missing bool
	hasError         bool
	parent           *node
	kids, namedKids  []*node
}

func (n *node) Kind() string               { return n.kind }
func (n *node) StartByte() uint            { return n.start }
func (n *node) EndByte() uint              { return n.end }
func (n *node) IsError() bool              { return n.isError }
func (n *node) IsMissing() bool            { return n.missing }
func (n *node) HasError() bool             { return n.hasError }
func (n *node) Parent() *node              { return n.parent }
func (n *node) ChildCount() uint           { return uint(len(n.kids)) }
func (n *node) NamedChildCount() uint      { return uint(len(n.namedKids)) }
func (n *node) Utf8Text(src []byte) string { return string(src[n.start:n.end]) }

func (n *node) Child(i uint) *node {
	if int(i) < len(n.kids) {
		return n.kids[i]
	}
	return nil
}

func (n *node) NamedChild(i uint) *node {
	if int(i) < len(n.namedKids) {
		return n.namedKids[i]
	}
	return nil
}

// ChildByFieldName returns the first child in the named field.
func (n *node) ChildByFieldName(f string) *node {
	for _, k := range n.kids {
		if k.field == f {
			return k
		}
	}
	return nil
}

// kindTable caches node-kind names and namedness by kind id.
type kindTable struct {
	lang  *sitter.Language
	names map[uint16]string
	named map[uint16]bool
}

func newKindTable(l *sitter.Language) *kindTable {
	return &kindTable{lang: l, names: map[uint16]string{}, named: map[uint16]bool{}}
}

func (t *kindTable) get(id uint16) (string, bool) {
	if s, ok := t.names[id]; ok {
		return s, t.named[id]
	}
	s := t.lang.NodeKindForId(id)
	nm := t.lang.NodeKindIsNamed(id)
	t.names[id], t.named[id] = s, nm
	return s, nm
}

// copyTree copies a parse tree. Rows and columns come from a line table
// built from the source, not from tree-sitter.
func copyTree(tree *sitter.Tree, src []byte, kinds *kindTable) *node {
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
	mk := func(p *node) *node {
		tn := c.Node()
		k, named := kinds.get(tn.KindId())
		n := &node{kind: k, named: named, start: tn.StartByte(), end: tn.EndByte(), parent: p}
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
	var rec func(p *node)
	rec = func(p *node) {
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
