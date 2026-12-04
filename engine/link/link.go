// Copyright 2026 Tomosu AI Inc and the Tomosu contributors
// SPDX-License-Identifier: AGPL-3.0-only
// Additional terms under AGPL section 7 apply: see ADDITIONAL-TERMS.md.

// Package link connects runtime events to the code that produced them.
// Strategies, from most to least confident:
//
//  1. code attributes on a span or log record (code.function, code.filepath,
//     code.lineno) and the HTTP route of a server span
//  2. stack-trace frames of a recorded exception
//  3. a log message's template matched against log statements in the code
//  4. service, version and time window only (no function; lowest confidence)
//
// Every link says which method produced it and how confident it is. When no
// code index covers a service, nothing is linked: the engine says so rather
// than guess.
package link

import (
	"path"
	"regexp"
	"sort"
	"strings"

	"github.com/tomosuai/tomosu/engine/indexer"
	"github.com/tomosuai/tomosu/engine/redact"
	"github.com/tomosuai/tomosu/engine/telemetry"
)

// Methods.
const (
	CodeAttributes = "code-attributes"
	HTTPRoute      = "http-route"
	StackTrace     = "stack-trace"
	LogAttributes  = "log-attributes"
	LogTemplate    = "log-template"
	TimeWindow     = "time-window"
	// TraceParent links an outbound call to the handler of the request
	// that made it (from the trace's parent chain).
	TraceParent = "trace-parent"
)

// Base confidence per method, before version matching is applied.
var Base = map[string]float64{
	CodeAttributes: 0.95, LogAttributes: 0.95, HTTPRoute: 0.9, StackTrace: 0.85, LogTemplate: 0.6, TimeWindow: 0.2,
}

// Link points at code.
type Link struct {
	Repo       string  `json:"repo,omitempty"`
	Commit     string  `json:"commit,omitempty"`
	File       string  `json:"file,omitempty"`
	Line       int     `json:"line,omitempty"`
	Symbol     string  `json:"symbol,omitempty"`
	Method     string  `json:"method"`
	Confidence float64 `json:"confidence"`
	Detail     string  `json:"detail,omitempty"`
}

type fn struct {
	file          string
	line, endLine int
	symbol, name  string
}

type logRef struct {
	segments []string
	literal  int
	file     string
	line     int
	symbol   string
}

// View is a code index arranged for linking.
type View struct {
	Repo, Commit string
	funcs        []fn
	byFile       map[string][]int
	byBase       map[string][]string // basename -> files
	routes       map[string][]int
	logs         []logRef
}

// NewView builds a View from an index.
func NewView(idx *indexer.Index) *View {
	v := &View{Repo: idx.Repo, Commit: idx.Commit, byFile: map[string][]int{}, byBase: map[string][]string{}, routes: map[string][]int{}}
	for _, f := range idx.Files {
		v.byBase[path.Base(f.Path)] = append(v.byBase[path.Base(f.Path)], f.Path)
		for _, s := range f.Sites {
			switch s.Kind {
			case indexer.SiteFunction:
				name, _ := s.Facts["name"].(string)
				v.funcs = append(v.funcs, fn{file: f.Path, line: s.Line, endLine: s.EndLine, symbol: s.Symbol, name: name})
				i := len(v.funcs) - 1
				v.byFile[f.Path] = append(v.byFile[f.Path], i)
				if r, ok := s.Facts["route"].(map[string]any); ok {
					m, _ := r["method"].(string)
					p, _ := r["path"].(string)
					v.routes[m+" "+p] = append(v.routes[m+" "+p], i)
				}
			case indexer.SiteLog:
				tpl, _ := s.Facts["template"].(string)
				if segs, lit := codeSegments(tpl); lit >= 6 {
					v.logs = append(v.logs, logRef{segments: segs, literal: lit, file: f.Path, line: s.Line, symbol: s.Symbol})
				}
			}
		}
	}
	return v
}

func (v *View) link(f fn, method, detail string) Link {
	return Link{Repo: v.Repo, Commit: v.Commit, File: f.file, Line: f.line, Symbol: f.symbol, Method: method, Confidence: Base[method], Detail: detail}
}

// matchFile maps a runtime path (/app/shop/app.py) to an indexed file
// (shop/app.py) by the longest common path suffix. Only an unambiguous
// match is returned.
func (v *View) matchFile(runtime string) (string, bool) {
	runtime = strings.ReplaceAll(runtime, "\\", "/")
	cands := v.byBase[path.Base(runtime)]
	best, bestN, tie := "", 0, false
	rparts := strings.Split(runtime, "/")
	for _, c := range cands {
		cparts := strings.Split(c, "/")
		n := 0
		for n < len(cparts) && n < len(rparts) && cparts[len(cparts)-1-n] == rparts[len(rparts)-1-n] {
			n++
		}
		switch {
		case n > bestN:
			best, bestN, tie = c, n, false
		case n == bestN:
			tie = true
		}
	}
	if bestN == 0 || tie {
		return "", false
	}
	return best, true
}

// funcAt returns the innermost function in file containing line, or the one
// named name.
func (v *View) funcAt(file string, line int, name string) (fn, bool) {
	var best fn
	found := false
	for _, i := range v.byFile[file] {
		f := v.funcs[i]
		if line > 0 && f.line <= line && line <= f.endLine {
			if !found || f.line >= best.line {
				best, found = f, true
			}
		}
	}
	if found {
		return best, true
	}
	if name != "" {
		var hit []fn
		for _, i := range v.byFile[file] {
			if v.funcs[i].name == name {
				hit = append(hit, v.funcs[i])
			}
		}
		if len(hit) == 1 {
			return hit[0], true
		}
	}
	return fn{}, false
}

// ForCode links an explicit code location (code.* attributes).
func (v *View) ForCode(c telemetry.CodeRef, method string) (Link, bool) {
	if c.File != "" {
		if file, ok := v.matchFile(c.File); ok {
			if f, ok := v.funcAt(file, c.Line, c.Function); ok {
				return v.link(f, method, "from code attributes "+path.Base(c.File)+":"+itoa(c.Line)), true
			}
		}
	}
	if c.Function != "" && c.File == "" {
		var hit []fn
		for _, f := range v.funcs {
			if f.name == c.Function && (c.Namespace == "" || strings.HasSuffix(strings.TrimSuffix(f.symbol, "."+f.name), lastSeg(c.Namespace))) {
				hit = append(hit, f)
			}
		}
		if len(hit) == 1 {
			return v.link(hit[0], method, "from code.function "+c.Function), true
		}
	}
	return Link{}, false
}

func lastSeg(ns string) string { return ns[strings.LastIndex(ns, ".")+1:] }

// ForRoute links a server span's method and route to the handler that
// declares it.
func (v *View) ForRoute(method, route string) (Link, bool) {
	if route == "" {
		return Link{}, false
	}
	hit := v.routes[strings.ToUpper(method)+" "+route]
	if len(hit) == 0 {
		hit = v.routes["ANY "+route]
	}
	if len(hit) != 1 {
		return Link{}, false
	}
	return v.link(v.funcs[hit[0]], HTTPRoute, "handler for "+strings.ToUpper(method)+" "+route), true
}

// ForFrames links the innermost stack frame that lies in indexed code.
// Frames in libraries are skipped because they are not in the index.
func (v *View) ForFrames(frames []telemetry.Frame) (Link, bool) {
	for i := len(frames) - 1; i >= 0; i-- {
		fr := frames[i]
		file, ok := v.matchFile(fr.File)
		if !ok {
			continue
		}
		if f, ok := v.funcAt(file, fr.Line, fr.Function); ok {
			return v.link(f, StackTrace, "innermost application frame "+path.Base(fr.File)+":"+itoa(fr.Line)), true
		}
	}
	return Link{}, false
}

var placeholder = regexp.MustCompile(`%\([^)]*\)[-#0 +]*\d*(?:\.\d+)?[a-zA-Z]|%[-#0 +]*\d*(?:\.\d+)?[sdifgexXrcuo]|\{[^{}]*\}`)
var runtimePlaceholder = regexp.MustCompile(`<[a-z]+>`)

// codeSegments splits a code log template into redacted literal segments.
func codeSegments(tpl string) ([]string, int) {
	parts := placeholder.Split(tpl, -1)
	var segs []string
	lit := 0
	for _, p := range parts {
		p = strings.TrimSpace(redact.Template(p))
		p = strings.TrimSpace(runtimePlaceholder.ReplaceAllString(p, " "))
		if len(p) >= 3 {
			segs = append(segs, p)
			lit += len(p)
		}
	}
	return segs, lit
}

// ForLogTemplate matches a redacted runtime log template against log
// statements in code: every literal part of the statement must appear, in
// order, and cover most of the message's literal text.
func (v *View) ForLogTemplate(tpl string) (Link, bool) {
	runtimeLit := len(strings.Join(strings.Fields(runtimePlaceholder.ReplaceAllString(tpl, " ")), " "))
	if runtimeLit == 0 {
		return Link{}, false
	}
	type cand struct {
		r     logRef
		score float64
	}
	var cs []cand
	for _, r := range v.logs {
		pos, ok := 0, true
		for _, s := range r.segments {
			i := strings.Index(tpl[pos:], s)
			if i < 0 {
				ok = false
				break
			}
			pos += i + len(s)
		}
		if !ok {
			continue
		}
		if score := float64(r.literal) / float64(runtimeLit); score >= 0.6 {
			cs = append(cs, cand{r, score})
		}
	}
	if len(cs) == 0 {
		return Link{}, false
	}
	sort.SliceStable(cs, func(i, j int) bool { return cs[i].score > cs[j].score })
	if len(cs) > 3 {
		return Link{}, false
	}
	conf := Base[LogTemplate]
	detail := "log message matches the statement's text"
	if len(cs) > 1 && cs[1].score >= cs[0].score-0.05 {
		conf, detail = 0.4, "log message matches several statements; best match shown"
	}
	r := cs[0].r
	return Link{Repo: v.Repo, Commit: v.Commit, File: r.file, Line: r.line, Symbol: r.symbol, Method: LogTemplate, Confidence: conf, Detail: detail}, true
}

// ForService is the last resort: the service's code at this version, with
// no function.
func (v *View) ForService() Link {
	return Link{Repo: v.Repo, Commit: v.Commit, Method: TimeWindow, Confidence: Base[TimeWindow], Detail: "linked by service and version only"}
}

func itoa(n int) string {
	if n <= 0 {
		return "?"
	}
	var b [20]byte
	i := len(b)
	for n > 0 {
		i--
		b[i] = byte('0' + n%10)
		n /= 10
	}
	return string(b[i:])
}
