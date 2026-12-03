// Copyright 2026 Tomosu AI Inc and the Tomosu contributors
// SPDX-License-Identifier: AGPL-3.0-only
// Additional terms under AGPL section 7 apply: see ADDITIONAL-TERMS.md.

package fixes

import (
	"fmt"
	"strings"
	"testing"

	"github.com/tomosuai/tomosu/engine/indexer"
	_ "github.com/tomosuai/tomosu/engine/indexer/javascript" // registers typescript
)

// bigTSTest is a describe block holding many it blocks, like a large test
// file: the whole callback is far too large to send, one it block is not.
func bigTSTest(n int) (src []byte, describe Region, target int) {
	var b strings.Builder
	b.WriteString("import { it, describe } from 'vitest';\n")
	b.WriteString("describe('orders', () => {\n")
	for i := 0; i < n; i++ {
		fmt.Fprintf(&b, "  it('case %d', async () => {\n", i)
		b.WriteString("    const res = await fetch('/api', { method: 'POST' });\n")
		b.WriteString("    expect(res.ok).toBe(true);\n")
		b.WriteString("  });\n")
	}
	b.WriteString("});\n")
	src = []byte(b.String())
	lines := strings.Split(string(src), "\n")
	describe = Region{StartLine: 2, EndLine: 2 + 4*n + 1}
	describe.Text = strings.Join(lines[describe.StartLine-1:describe.EndLine], "\n")
	// The line holding fetch inside the middle it block.
	target = 2 + 4*(n/2) + 2
	return src, describe, target
}

func indexTS(t *testing.T, src []byte) *indexer.File {
	t.Helper()
	lang, err := indexer.New("typescript")
	if err != nil {
		t.Fatal(err)
	}
	defer lang.Close()
	f, err := lang.Index("orders.test.ts", src)
	if err != nil {
		t.Fatal(err)
	}
	return &f
}

func TestNarrowRegionPicksEnclosingItBlock(t *testing.T) {
	src, r, line := bigTSTest(200)
	f := indexTS(t, src)
	fits := func(c Region) bool { return c.EndLine-c.StartLine < 40 }
	got, ok := NarrowRegion(f, src, r, line, line, fits)
	if !ok {
		t.Fatal("no region found")
	}
	if got.StartLine > line || got.EndLine < line {
		t.Fatalf("region %d-%d does not hold line %d", got.StartLine, got.EndLine, line)
	}
	if !strings.HasPrefix(strings.TrimSpace(got.Text), "it(") || !strings.HasSuffix(strings.TrimSpace(got.Text), "});") {
		t.Fatalf("want the whole it block, got:\n%s", got.Text)
	}
	// Splicing an unchanged excerpt back leaves the file as it was.
	if out := Splice(src, got, got.Text); string(out) != string(src) {
		t.Fatal("splicing the excerpt back changed the file")
	}
}

func TestNarrowRegionBalancedWindowWithoutIndex(t *testing.T) {
	src, r, line := bigTSTest(200)
	fits := func(c Region) bool { return c.EndLine-c.StartLine < 30 }
	got, ok := NarrowRegion(nil, src, r, line, line, fits)
	if !ok {
		t.Fatal("no region found")
	}
	if got.StartLine > line || got.EndLine < line || got.EndLine-got.StartLine >= 30 {
		t.Fatalf("bad region %d-%d for line %d", got.StartLine, got.EndLine, line)
	}
	open := strings.Count(got.Text, "(") + strings.Count(got.Text, "{")
	closed := strings.Count(got.Text, ")") + strings.Count(got.Text, "}")
	if open != closed {
		t.Fatalf("window is not balanced (%d open, %d closed):\n%s", open, closed, got.Text)
	}
}

func TestNarrowRegionPythonStartsAtBlockIndent(t *testing.T) {
	var b strings.Builder
	b.WriteString("def handler(items):\n")
	for i := 0; i < 100; i++ {
		fmt.Fprintf(&b, "    if items[%d]:\n        total = send(items[%d])\n        log(total)\n", i, i)
	}
	src := []byte(b.String())
	lines := strings.Split(string(src), "\n")
	r := Region{StartLine: 1, EndLine: 301, Text: strings.Join(lines[:301], "\n")}
	line := 1 + 3*50 + 2 // a send() line
	got, ok := NarrowRegion(&indexer.File{Language: "python"}, src, r, line, line, func(c Region) bool { return c.EndLine-c.StartLine < 20 })
	if !ok {
		t.Fatal("no region found")
	}
	first := lines[got.StartLine-1]
	if !strings.HasPrefix(first, "    if ") {
		t.Fatalf("window should start at an if statement, starts with %q", first)
	}
}

func TestNarrowRegionNothingFits(t *testing.T) {
	src, r, line := bigTSTest(10)
	if _, ok := NarrowRegion(nil, src, r, line, line, func(Region) bool { return false }); ok {
		t.Fatal("want no region when nothing fits")
	}
}
