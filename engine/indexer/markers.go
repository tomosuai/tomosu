// Copyright 2026 Tomosu AI Inc and the Tomosu contributors
// SPDX-License-Identifier: AGPL-3.0-only
// Additional terms under AGPL section 7 apply: see ADDITIONAL-TERMS.md.

package indexer

import (
	"regexp"
	"sort"

	"github.com/tomosuai/tomosu/engine/internal/brand"
)

// markerRE matches the comment every applied fix adds to its lines:
// "# tomosu: 01.timeout" (Python) or "// tomosu: 01.timeout" (Go, JS, Rust),
// optionally followed by a fix id.
var markerRE = regexp.MustCompile(`(?:#|//)\s*` + regexp.QuoteMeta(brand.ProductName) + `:\s*([0-9A-Za-z]+\.[A-Za-z0-9_.-]+)`)

// FixMarkers returns the checks whose fixes are marked in src, sorted and
// without repeats; nil when there are none.
func FixMarkers(src []byte) []string {
	ms := markerRE.FindAllSubmatch(src, -1)
	if len(ms) == 0 {
		return nil
	}
	seen := map[string]bool{}
	var out []string
	for _, m := range ms {
		id := string(m[1])
		if !seen[id] {
			seen[id] = true
			out = append(out, id)
		}
	}
	sort.Strings(out)
	return out
}
