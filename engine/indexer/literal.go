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

// RegexFacts returns the facts of a regex site.
func RegexFacts(pattern, engine, via string, extra map[string]any) map[string]any {
	f := map[string]any{
		"pattern":     Truncate(pattern, 300),
		"engine":      engine,
		"via":         via,
		"star_height": int64(StarHeight(pattern)),
		"length":      int64(len(pattern)),
	}
	for k, v := range extra {
		if _, ok := f[k]; !ok {
			f[k] = v
		}
	}
	return f
}
