// Copyright 2026 Tomosu AI Inc and the Tomosu contributors
// SPDX-License-Identifier: AGPL-3.0-only
// Additional terms under AGPL section 7 apply: see ADDITIONAL-TERMS.md.

package codestore

import "github.com/tomosuai/tomosu/engine/indexer"

func indexFixture() *indexer.Index {
	return &indexer.Index{Repo: "o/r", Commit: "c1", Files: []indexer.File{
		{Path: "app.py", Language: "python", Lines: 100, ParseErrors: 2, Sites: []indexer.Site{
			{Kind: "call"}, {Kind: "call"}, {Kind: "function"}, {Kind: "sql"},
		}},
		{Path: "web.js", Language: "javascript", Lines: 50, Sites: []indexer.Site{{Kind: "call"}}},
	}}
}
