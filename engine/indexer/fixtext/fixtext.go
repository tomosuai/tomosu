// Copyright 2026 Tomosu AI Inc and the Tomosu contributors
// SPDX-License-Identifier: AGPL-3.0-only
// Additional terms under AGPL section 7 apply: see ADDITIONAL-TERMS.md.

// Package fixtext holds the text helpers language fixers share: finding line
// boundaries and indentation, and recording insertions (the only kind of edit
// a fix may make) with the traceability marker.
package fixtext

import (
	"strings"

	"github.com/tomosuai/tomosu/engine/fixspec"
)

// Buf collects insertions into one source file.
type Buf struct {
	Src    []byte
	Marker string
	// NoMark reports whether a line end must not carry the marker (it lies
	// inside a string, a template or JSX text, where a comment would change
	// the program).
	NoMark func(off int) bool
	Edits  []fixspec.Edit
	marked map[int]bool
}

// New returns a buffer for src.
func New(src []byte, marker string) *Buf {
	return &Buf{Src: src, Marker: marker, marked: map[int]bool{}}
}

// LineStart returns the offset of the start of the line holding off.
func (b *Buf) LineStart(off int) int {
	for off > 0 && b.Src[off-1] != '\n' {
		off--
	}
	return off
}

// LineEnd returns the offset of the newline ending the line holding off (or
// the end of the file).
func (b *Buf) LineEnd(off int) int {
	for off < len(b.Src) && b.Src[off] != '\n' {
		off++
	}
	return off
}

// IndentOf returns the leading whitespace of the line holding off.
func (b *Buf) IndentOf(off int) string {
	ls := b.LineStart(off)
	i := ls
	for i < len(b.Src) && (b.Src[i] == ' ' || b.Src[i] == '\t') {
		i++
	}
	return string(b.Src[ls:i])
}

// StartsLine reports whether only whitespace precedes off on its line.
func (b *Buf) StartsLine(off int) bool {
	return strings.TrimSpace(string(b.Src[b.LineStart(off):off])) == ""
}

// Insert records an insertion.
func (b *Buf) Insert(off int, text string) {
	b.Edits = append(b.Edits, fixspec.Edit{Offset: off, Text: text})
}

// MarkLine appends the marker at the end of the line holding off, once, unless
// NoMark forbids it there.
func (b *Buf) MarkLine(off int) {
	end := b.LineEnd(off)
	if b.Marker == "" || b.marked[end] || (b.NoMark != nil && b.NoMark(end)) {
		return
	}
	b.marked[end] = true
	b.Insert(end, b.Marker)
}

// IndentUnit guesses one level of indentation from the difference between an
// outer and an inner line's indentation, falling back to fallback.
func IndentUnit(outer, inner, fallback string) string {
	if strings.HasPrefix(inner, outer) && len(inner) > len(outer) {
		return inner[len(outer):]
	}
	return fallback
}
