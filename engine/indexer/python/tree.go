// Copyright 2026 Tomosu AI Inc and the Tomosu contributors
// SPDX-License-Identifier: AGPL-3.0-only
// Additional terms under AGPL section 7 apply: see ADDITIONAL-TERMS.md.

package python

import (
	sitter "github.com/tree-sitter/go-tree-sitter"

	"github.com/tomosuai/tomosu/engine/indexer/tsnode"
)

// The parse tree is copied once per file and every analysis pass runs on the
// copy; tsnode holds that machinery, shared with the other language indexers.
type (
	node      = tsnode.Node
	kindTable = tsnode.KindTable
)

func newKindTable(l *sitter.Language) *kindTable { return tsnode.NewKindTable(l) }

func copyTree(tree *sitter.Tree, src []byte, kinds *kindTable) *node {
	return tsnode.CopyTree(tree, src, kinds)
}
