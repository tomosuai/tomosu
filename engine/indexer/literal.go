// Copyright 2026 Tomosu AI Inc and the Tomosu contributors
// SPDX-License-Identifier: AGPL-3.0-only
// Additional terms under AGPL section 7 apply: see ADDITIONAL-TERMS.md.

package indexer

import (
	"math"
	"strconv"
	"strings"
)

// SiteRegex is a regular expression compiled or used with a literal pattern.
const SiteRegex = "regex"

// Regex engine kinds, by how they match: backtracking engines can take
// exponential time on some patterns, linear-time engines cannot.
const (
	RegexBacktracking = "backtracking"
	RegexLinear       = "linear"
)

// ParseNumber turns a numeric literal's text into an int64 or float64,
// accepting underscores and type suffixes (1_000, 10u64, 2.5f32, 0x1f).
func ParseNumber(text string) (any, bool) {
	t := strings.ReplaceAll(strings.TrimSpace(text), "_", "")
	neg := strings.HasPrefix(t, "-")
	t = strings.TrimPrefix(t, "-")
	// A number starts with a digit or a point. strconv.ParseFloat also reads
	// the words "inf", "Infinity" and "NaN", which are names in code, not
	// numbers (and cannot be stored in the index, which is JSON).
	if t == "" || !(t[0] >= '0' && t[0] <= '9' || t[0] == '.') {
		return nil, false
	}
	// Rust type suffixes and JS BigInt.
	for _, suf := range []string{"i8", "i16", "i32", "i64", "i128", "isize", "u8", "u16", "u32", "u64", "u128", "usize", "f32", "f64", "n"} {
		if strings.HasSuffix(t, suf) && len(t) > len(suf) && !strings.HasPrefix(t, "0x") {
			t = strings.TrimSuffix(t, suf)
			break
		}
	}
	if i, err := strconv.ParseInt(t, 0, 64); err == nil {
		if neg {
			i = -i
		}
		return i, true
	}
	if f, err := strconv.ParseFloat(t, 64); err == nil && !math.IsInf(f, 0) && !math.IsNaN(f) {
		if neg {
			f = -f
		}
		return f, true
	}
	return nil, false
}

// StarHeight measures how deeply unbounded repetitions (*, +, {n,}) nest in
// a pattern: "a+" is 1, "(a+)+" is 2, "(?:x|y)*" is 1. It is a neutral
// structural fact; deciding what is risky is left to checks.
func StarHeight(p string) int {
	type frame struct{ inner, last int }
	stack := []frame{{}}
	best := 0
	lastAtom := -1 // height of the atom just before the current position; -1 if none
	for i := 0; i < len(p); i++ {
		c := p[i]
		top := &stack[len(stack)-1]
		unbounded := func(h int) {
			h++
			if h > top.inner {
				top.inner = h
			}
			if h > best {
				best = h
			}
			lastAtom = -1
		}
		switch c {
		case '\\':
			i++
			lastAtom = 0
		case '[':
			// skip the character class
			j := i + 1
			if j < len(p) && p[j] == '^' {
				j++
			}
			if j < len(p) && p[j] == ']' {
				j++
			}
			for j < len(p) && p[j] != ']' {
				if p[j] == '\\' {
					j++
				}
				j++
			}
			i = j
			lastAtom = 0
		case '(':
			stack = append(stack, frame{})
			lastAtom = -1
		case ')':
			if len(stack) > 1 {
				g := stack[len(stack)-1]
				stack = stack[:len(stack)-1]
				top = &stack[len(stack)-1]
				if g.inner > top.inner {
					top.inner = g.inner
				}
				lastAtom = g.inner
			}
		case '*', '+':
			if lastAtom >= 0 {
				unbounded(lastAtom)
			}
			if i+1 < len(p) && (p[i+1] == '?' || p[i+1] == '+') {
				i++ // lazy or possessive marker
			}
		case '?':
			lastAtom = -1
		case '{':
			j := strings.IndexByte(p[i:], '}')
			if j < 0 {
				lastAtom = 0
				continue
			}
			body := p[i+1 : i+j]
			if lastAtom >= 0 && strings.HasSuffix(body, ",") {
				unbounded(lastAtom)
			} else {
				lastAtom = -1
			}
			i += j
		case '|':
			lastAtom = -1
		default:
			lastAtom = 0
		}
	}
	return best
}

// AmbiguousRepeat reports whether a pattern repeats a group (with * or +)
// whose repetitions can split the same text in many ways: some alternative
// of the group has an unbounded part and nothing it must match exactly once,
// as in (a+)+, (\w+\s?)* or ([a-z0-9]+-?)+. Such a group makes a backtracking
// engine try exponentially many splits of a long non-matching input. A group
// whose every alternative needs a fixed character, like (?:-[a-z0-9]+)* or
// (?:\.\w+)*, cannot split a repetition two ways and is safe.
func AmbiguousRepeat(p string) bool {
	_, info := parseRegexGroupItem(p, 0)
	return info.amb
}

type regexItem struct {
	unbounded, optional bool // quantifier: * + {n,} / ? * {0,m}
	group               bool
	// groupLoose: a group with an alternative that needs nothing exactly once.
	groupLoose bool
}

type groupInfo struct{ loose, amb bool }

// parseRegexGroupItem parses the body of a group starting at i (after its
// opening and any (?: prefix) and returns the position after its ')'.
func parseRegexGroupItem(p string, i int) (int, groupInfo) {
	var alts [][]regexItem
	var cur []regexItem
	info := groupInfo{}
	for i < len(p) {
		c := p[i]
		if c == ')' {
			alts = append(alts, cur)
			i++
			for _, a := range alts {
				if regexLoose(a) {
					info.loose = true
				}
			}
			return i, info
		}
		if c == '|' {
			alts = append(alts, cur)
			cur = nil
			i++
			continue
		}
		it := regexItem{}
		switch c {
		case '(':
			j := i + 1
			if j < len(p) && p[j] == '?' {
				j++
				if j < len(p) && p[j] == 'P' {
					j++
				}
				if j < len(p) && p[j] == '<' && j+1 < len(p) && p[j+1] != '=' && p[j+1] != '!' {
					for j < len(p) && p[j] != '>' {
						j++
					}
				} else if j < len(p) && p[j] == '<' {
					j++
				}
				j++
			}
			end, inner := parseRegexGroupItem(p, j)
			if inner.amb {
				info.amb = true
			}
			it = regexItem{group: true, groupLoose: inner.loose}
			i = regexQuant(p, end, &it)
			if it.unbounded && inner.loose {
				info.amb = true
			}
			cur = append(cur, it)
			continue
		case '[':
			j := i + 1
			if j < len(p) && p[j] == '^' {
				j++
			}
			if j < len(p) && p[j] == ']' {
				j++
			}
			for j < len(p) && p[j] != ']' {
				if p[j] == '\\' {
					j++
				}
				j++
			}
			i = j + 1
		case '\\':
			i += 2
		case '^', '$':
			i++
			continue
		default:
			i++
		}
		i = regexQuant(p, i, &it)
		cur = append(cur, it)
	}
	alts = append(alts, cur)
	for _, a := range alts {
		if regexLoose(a) {
			info.loose = true
		}
	}
	return i, info
}

// regexLoose reports whether an alternative has an unbounded part and no
// part it must match exactly once.
func regexLoose(alt []regexItem) bool {
	hasUnbounded := false
	for _, it := range alt {
		if it.unbounded || (it.group && it.groupLoose) {
			hasUnbounded = true
		}
		if !it.optional && !it.unbounded && !(it.group && it.groupLoose) {
			return false
		}
	}
	return hasUnbounded
}

// regexQuant reads a quantifier at i, if any, into it.
func regexQuant(p string, i int, it *regexItem) int {
	if i >= len(p) {
		return i
	}
	switch p[i] {
	case '*':
		it.unbounded, it.optional = true, true
		i++
	case '+':
		it.unbounded = true
		i++
	case '?':
		it.optional = true
		i++
	case '{':
		j := strings.IndexByte(p[i:], '}')
		if j < 0 {
			return i
		}
		body := p[i+1 : i+j]
		lo, hi, comma := body, "", strings.Contains(body, ",")
		if comma {
			parts := strings.SplitN(body, ",", 2)
			lo, hi = parts[0], parts[1]
		}
		if comma && strings.TrimSpace(hi) == "" {
			it.unbounded = true
		}
		if strings.TrimSpace(lo) == "0" {
			it.optional = true
		}
		i += j + 1
	default:
		return i
	}
	if i < len(p) && (p[i] == '?' || p[i] == '+') {
		i++ // lazy or possessive
	}
	return i
}

// regexSource is the regex a pattern denotes: a pattern given as a string
// (RegExp("..."), re.compile("...")) may still spell a backslash as \\.
func regexSource(pattern, via string) string {
	if via == "literal" {
		return pattern
	}
	return strings.ReplaceAll(pattern, `\\`, `\`)
}

// RegexFacts returns the facts of a regex site.
func RegexFacts(pattern, engine, via string, extra map[string]any) map[string]any {
	f := map[string]any{
		"pattern":          Truncate(pattern, 300),
		"engine":           engine,
		"via":              via,
		"star_height":      int64(StarHeight(pattern)),
		"ambiguous_repeat": AmbiguousRepeat(regexSource(pattern, via)),
		"length":           int64(len(pattern)),
	}
	for k, v := range extra {
		if _, ok := f[k]; !ok {
			f[k] = v
		}
	}
	return f
}
