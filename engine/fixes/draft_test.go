// Copyright 2026 Tomosu AI Inc and the Tomosu contributors
// SPDX-License-Identifier: AGPL-3.0-only
// Additional terms under AGPL section 7 apply: see ADDITIONAL-TERMS.md.

package fixes

import (
	"strings"
	"testing"
)

func TestLineDiffReplacement(t *testing.T) {
	a := []byte("a\nb\nc\nd\ne\nf\ng\nh\n")
	b := []byte("a\nb\nc\nD\ne\nf\ng\nh\n")
	d := LineDiff("x.py", a, b)
	for _, want := range []string{"--- a/x.py", "-d", "+D", " c", " e"} {
		if !strings.Contains(d, want) {
			t.Fatalf("diff misses %q:\n%s", want, d)
		}
	}
	if LineDiff("x.py", a, a) != "" {
		t.Fatal("identical files must give an empty diff")
	}
}

func TestSpliceReindents(t *testing.T) {
	src := []byte("class A:\n    def f(self):\n        return 1\n")
	got := Splice(src, Region{StartLine: 2, EndLine: 3}, "def f(self):\n    return 2")
	if string(got) != "class A:\n    def f(self):\n        return 2\n" {
		t.Fatalf("got %q", got)
	}
}

func TestImportLines(t *testing.T) {
	src := []byte("package x\n\nimport (\n\t\"io\"\n\t\"net/http\"\n)\n\nfunc f() {}\n")
	if got := ImportLines(src); !strings.Contains(got, "net/http") || strings.Contains(got, "func f") {
		t.Fatalf("got %q", got)
	}
}
