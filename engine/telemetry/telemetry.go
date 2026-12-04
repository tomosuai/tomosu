// Copyright 2026 Tomosu AI Inc and the Tomosu contributors
// SPDX-License-Identifier: AGPL-3.0-only
// Additional terms under AGPL section 7 apply: see ADDITIONAL-TERMS.md.

// Package telemetry is the engine's normalized event model.
// OTLP traces, logs and metrics are converted into Spans, Logs and
// Points as soon as they arrive. Conversion is also where privacy is enforced:
// only an allowlist of attributes is kept, and free text (status messages,
// exception messages, log bodies, SQL, URLs) is reduced to redacted templates.
// Raw log lines, payloads and GenAI prompt/response content never enter the
// engine's store.
package telemetry

import (
	"regexp"
	"strconv"
	"strings"
	"time"
)

// Resource identifies where telemetry came from.
type Resource struct {
	Service   string `json:"service"`
	Namespace string `json:"namespace,omitempty"`
	Version   string `json:"version,omitempty"`
	Env       string `json:"env,omitempty"`
	Cluster   string `json:"cluster,omitempty"`
	Instance  string `json:"instance,omitempty"`
	Language  string `json:"language,omitempty"`
}

// Frame is one stack frame.
type Frame struct {
	File     string `json:"file"`
	Line     int    `json:"line"`
	Function string `json:"function"`
}

// Exception is a recorded exception with a redacted message.
type Exception struct {
	Type    string  `json:"type"`
	Message string  `json:"message,omitempty"` // redacted template
	Frames  []Frame `json:"frames,omitempty"`  // outermost first
}

// Span is a finished span.
type Span struct {
	Res        *Resource
	TraceID    string
	SpanID     string
	ParentID   string
	Name       string
	Kind       string // server, client, internal, producer, consumer
	Start      time.Time
	DurMs      float64
	Error      bool
	StatusMsg  string            // redacted
	Attrs      map[string]string // allowlisted, redacted
	Exceptions []Exception
	// Scope is the name of the instrumentation library that made the span
	// (OTLP InstrumentationScope), such as "litellm".
	Scope string
}

// Attr returns the first present attribute among keys (old and new semantic
// convention names).
func (s *Span) Attr(keys ...string) string {
	for _, k := range keys {
		if v, ok := s.Attrs[k]; ok && v != "" {
			return v
		}
	}
	return ""
}

// CodeRef is where a log record or span says it came from (code.* attributes).
type CodeRef struct {
	File      string `json:"file,omitempty"`
	Function  string `json:"function,omitempty"`
	Namespace string `json:"namespace,omitempty"`
	Line      int    `json:"line,omitempty"`
}

// Empty reports whether no code location is known.
func (c CodeRef) Empty() bool { return c.File == "" && c.Function == "" }

// Log is a log record reduced to its template.
type Log struct {
	Res       *Resource
	Time      time.Time
	Severity  int // OTLP severity number (1-24; 13+ is WARN or worse)
	Template  string
	TraceID   string
	SpanID    string
	Code      CodeRef
	Exception *Exception
}

// Point is one metric data point.
type Point struct {
	Res        *Resource
	Name       string
	Unit       string
	Kind       string // gauge, sum, histogram, summary
	Time       time.Time
	Value      float64 // gauge/sum value; histogram/summary sum
	Count      uint64  // histogram/summary count
	Monotonic  bool
	Cumulative bool
	// Attrs are the data point's series attributes: a short allowlist
	// (SeriesAttrs) that tells apart series of one metric which mean
	// different things, such as rabbitmq.message.current{state=ready} and
	// {state=unacknowledged}, or one JVM memory pool from another. Nil when
	// the point has none, so such metrics keep one series per instance.
	Attrs map[string]string
}

// Batch is what one export request carried.
type Batch struct {
	Spans  []Span
	Logs   []Log
	Points []Point
	Source string
}

// Size is the number of items in a batch.
func (b *Batch) Size() int { return len(b.Spans) + len(b.Logs) + len(b.Points) }

// SlowMs is the default threshold above which a span counts as slow.
const SlowMs = 1000

// Interesting reports whether a span must be kept under load (error and slow data are kept
// preferentially).
func (s *Span) Interesting() bool {
	return s.Error || len(s.Exceptions) > 0 || s.DurMs >= SlowMs
}

// Interesting reports whether a log record must be kept under load.
func (l *Log) Interesting() bool { return l.Severity >= 13 || l.Exception != nil }

// Split separates the interesting part of a batch (errors, slow spans,
// warnings) from the rest, so the rest can be shed first.
func (b *Batch) Split() (prio, normal *Batch) {
	prio, normal = &Batch{Source: b.Source}, &Batch{Source: b.Source}
	for _, s := range b.Spans {
		if s.Interesting() {
			prio.Spans = append(prio.Spans, s)
		} else {
			normal.Spans = append(normal.Spans, s)
		}
	}
	for _, l := range b.Logs {
		if l.Interesting() {
			prio.Logs = append(prio.Logs, l)
		} else {
			normal.Logs = append(normal.Logs, l)
		}
	}
	normal.Points = b.Points
	return prio, normal
}

var pyFrame = regexp.MustCompile(`File "([^"]+)", line (\d+), in ([^\s]+)`)

// nodeFrame is one line of a Node.js (V8) stack: "at fn (file:line:col)",
// "at async fn (file:line:col)" or "at file:line:col". Frames without a file
// and position ("at Array.map (<anonymous>)") do not match.
var nodeFrame = regexp.MustCompile(`(?m)^\s*at\s+(?:async\s+)?(?:new\s+)?(?:(.*?)\s+\()?(?:file://)?([^()\s][^()]*?):(\d+):\d+\)?\s*$`)

// asAlias is the " [as name]" V8 adds to a method called through an alias.
var asAlias = regexp.MustCompile(`\s*\[as [^\]]*\]`)

// ParseStack extracts frames from a stack trace, innermost last, whatever
// the language: Python tracebacks, and Node.js stacks. Other formats yield no
// frames.
func ParseStack(st string) []Frame {
	ms := pyFrame.FindAllStringSubmatch(st, 64)
	if len(ms) == 0 {
		return parseNodeStack(st)
	}
	out := make([]Frame, 0, len(ms))
	for _, m := range ms {
		n, _ := strconv.Atoi(m[2])
		out = append(out, Frame{File: m[1], Line: n, Function: m[3]})
	}
	return out
}

// parseNodeStack reads a V8 stack. V8 lists the innermost frame first, so the
// frames are reversed to keep the order Python's tracebacks have (innermost
// last), which is the order the linker walks them in. Node's own frames
// ("node:internal/...") and installed packages (node_modules) are dropped: a
// library file that shares a name with one of the application's must never be
// taken for it.
func parseNodeStack(st string) []Frame {
	ms := nodeFrame.FindAllStringSubmatch(st, 64)
	var out []Frame
	for i := len(ms) - 1; i >= 0; i-- {
		m := ms[i]
		file := strings.ReplaceAll(m[2], "\\", "/")
		if strings.HasPrefix(file, "node:") || strings.Contains(file, "/node_modules/") {
			continue
		}
		n, _ := strconv.Atoi(m[3])
		out = append(out, Frame{File: m[2], Line: n, Function: nodeFunction(m[1])})
	}
	return out
}

// nodeFunction is the function's own name from V8's "Class.method [as alias]"
// or "Object.<anonymous>".
func nodeFunction(s string) string {
	s = strings.TrimSpace(asAlias.ReplaceAllString(s, ""))
	if i := strings.LastIndex(s, "."); i >= 0 {
		s = s[i+1:]
	}
	if s == "<anonymous>" || strings.ContainsAny(s, " <>") {
		return ""
	}
	return s
}
