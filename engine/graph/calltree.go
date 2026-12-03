// Copyright 2026 Tomosu AI Inc and the Tomosu contributors
// SPDX-License-Identifier: AGPL-3.0-only
// Additional terms under AGPL section 7 apply: see ADDITIONAL-TERMS.md.

package graph

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"math"
	"regexp"
	"sort"
	"strings"
	"time"

	"github.com/tomosuai/tomosu/engine/link"
	"github.com/tomosuai/tomosu/engine/telemetry"
)

// Call trees: spans of a trace are held briefly, then each outbound call
// (client or producer span) is attributed to the request (server or consumer
// span) of the same service that made it. Per (request operation, called
// operation, minute) the engine counts requests, calls, repeats, fast
// retries, error classes and latency. That is what "retries multiplying
// load", "the same query repeated per request" and "dependency failing"
// signals read, and how a dependency call is traced to the handler that
// made it.

// errClass are the error kinds signals distinguish.
type errClass struct{ timeout, refused, dns, throttled bool }

var (
	reTimeout   = regexp.MustCompile(`(?i)time ?out|timed out|deadline|readtimeout|connecttimeout`)
	reRefused   = regexp.MustCompile(`(?i)refused|reset by peer|econnreset|econnrefused|broken pipe|connection aborted|remotedisconnected|too many (clients|connections)|remaining connection slots|max number of clients`)
	reDNS       = regexp.MustCompile(`(?i)name resolution|getaddrinfo|enotfound|nxdomain|nodename nor servname|name or service not known|no such host`)
	reThrottle  = regexp.MustCompile(`(?i)ratelimit|rate limit|too many requests|resource.?exhausted|throttl`)
	rePermanent = regexp.MustCompile(`(?i)bad.?request|invalid.?request|authentication|permission|not.?found|unprocessable|context.?length.?exceeded|invalid.?api.?key`)
)

// permanentCodes are statuses a retry cannot fix: the same request gets the
// same answer. 408 and 429 are transient and not among them.
var permanentCodes = map[string]bool{"400": true, "401": true, "403": true, "404": true, "413": true, "422": true}

// permanentGRPC are gRPC codes a retry cannot fix: INVALID_ARGUMENT,
// NOT_FOUND, PERMISSION_DENIED, UNAUTHENTICATED.
var permanentGRPC = map[string]bool{"3": true, "5": true, "7": true, "16": true}

// permanent reports whether a call failed in a way retrying cannot fix: a
// permanent status, or an error naming an invalid request, authentication,
// permission, a missing resource or an over-long model context. A failure
// already classed as a timeout, a refused connection, a DNS failure or a
// rate limit is transient, whatever its text says (ENOTFOUND is DNS).
func permanent(s *telemetry.Span, cls errClass) bool {
	if cls.timeout || cls.refused || cls.dns || cls.throttled {
		return false
	}
	if permanentCodes[s.Attr("http.response.status_code", "http.status_code")] || permanentGRPC[s.Attr("rpc.grpc.status_code")] {
		return true
	}
	if !s.Error && len(s.Exceptions) == 0 && s.Attr("error.type") == "" {
		return false
	}
	var b strings.Builder
	b.WriteString(s.StatusMsg)
	b.WriteString(" ")
	b.WriteString(s.Attr("error.type"))
	for _, e := range s.Exceptions {
		b.WriteString(" " + e.Type + " " + e.Message)
	}
	return rePermanent.MatchString(b.String())
}

func classify(s *telemetry.Span) errClass {
	var b strings.Builder
	b.WriteString(s.StatusMsg)
	b.WriteString(" ")
	b.WriteString(s.Attr("error.type"))
	for _, e := range s.Exceptions {
		b.WriteString(" " + e.Type + " " + e.Message)
	}
	t := b.String()
	code := s.Attr("http.response.status_code", "http.status_code")
	g := s.Attr("rpc.grpc.status_code")
	return errClass{
		timeout:   reTimeout.MatchString(t) || code == "504" || code == "408" || g == "4",
		refused:   reRefused.MatchString(t) || g == "14" && strings.Contains(strings.ToLower(t), "connect"),
		dns:       reDNS.MatchString(t),
		throttled: code == "429" || g == "8" || reThrottle.MatchString(t),
	}
}

// tspan is the little a call tree needs from a span.
type tspan struct {
	spanID, parentID string
	svc, op          int64
	kind             string
	start, end       int64 // ms
	dur              float64
	isErr            bool
	cls              errClass
	code             string
	permanent        bool
	keys             []string // grpc:, db: and type: error keys
}

type traceBuf struct {
	spans []tspan
	last  time.Time
}

// Bounds on what is held while traces complete.
const (
	traceSettle    = 10 * time.Second // wait this long after a trace's last span
	maxTraces      = 50_000
	maxSpansPerTrc = 500
	fastRetryMs    = 1000 // a call this soon after a failed one to the same target is a fast retry
)

type edgeKey struct {
	caller, callee int64
	minute         int64
}

type edgeAgg struct {
	parents, calls, errors                int64
	timeouts, refused, dns, c429, c5xx    int64
	sum, errSum, max                      float64
	buckets                               []int64
	repeatParents, fastRetries, maxPerReq int64
	// c4xx counts 4xx answers; permanent counts failures a retry cannot fix
	// and retriesAfterPermanent the calls made right after one of them to
	// the same dependency while serving the same request. failed counts calls
	// with a 5xx, timeout, refused connection, DNS failure or rate limit once
	// each (a 504 is both a timeout and a 5xx). codes counts each 4xx and 5xx.
	c4xx, permanent, retriesAfterPermanent, failed int64
	codes                                          map[string]int64
}

func (w *Writer) buffer(s *telemetry.Span, svc, op int64, kind string, isErr bool, now time.Time) {
	if s.TraceID == "" {
		return
	}
	tb := w.traces[s.TraceID]
	if tb == nil {
		if len(w.traces) >= maxTraces {
			w.count(func(st *WriterStats) { st.Overflow++ })
			return
		}
		tb = &traceBuf{}
		w.traces[s.TraceID] = tb
	}
	if len(tb.spans) >= maxSpansPerTrc {
		return
	}
	start := s.Start.UnixMilli()
	cls := classify(s)
	tb.spans = append(tb.spans, tspan{spanID: s.SpanID, parentID: s.ParentID, svc: svc, op: op, kind: kind,
		start: start, end: start + int64(s.DurMs), dur: s.DurMs, isErr: isErr, cls: cls,
		code: s.Attr("http.response.status_code", "http.status_code"), permanent: permanent(s, cls), keys: edgeKeys(s)})
	tb.last = now
}

// processTraces turns settled traces into edges. force processes all.
func (w *Writer) processTraces(now time.Time, force bool) {
	for id, tb := range w.traces {
		if !force && now.Sub(tb.last) < traceSettle {
			continue
		}
		w.edgesFor(tb)
		delete(w.traces, id)
	}
}

func isRequest(kind string) bool { return kind == "server" || kind == "consumer" }
func isCall(kind string) bool    { return kind == "client" || kind == "producer" }

func (w *Writer) edgesFor(tb *traceBuf) {
	byID := make(map[string]*tspan, len(tb.spans))
	for i := range tb.spans {
		byID[tb.spans[i].spanID] = &tb.spans[i]
	}
	// request span id -> callee op -> calls (in start order)
	type callList []*tspan
	perReq := map[string]map[int64]callList{}
	reqOf := map[string]*tspan{}
	for i := range tb.spans {
		c := &tb.spans[i]
		if !isCall(c.kind) {
			continue
		}
		// Walk up within the same service to the request that made the call.
		var req *tspan
		cur := c
		for depth := 0; depth < 64 && cur.parentID != ""; depth++ {
			p := byID[cur.parentID]
			if p == nil || p.svc != c.svc {
				break
			}
			if isRequest(p.kind) {
				req = p
				break
			}
			cur = p
		}
		key := "-" // calls made outside any request (background work)
		if req != nil {
			key = req.spanID
			reqOf[key] = req
		}
		if perReq[key] == nil {
			perReq[key] = map[int64]callList{}
		}
		perReq[key][c.op] = append(perReq[key][c.op], c)
	}
	for reqID, callees := range perReq {
		req := reqOf[reqID]
		var caller int64
		minute := int64(0)
		if req != nil {
			caller, minute = req.op, req.start/1000/60*60
		}
		for callee, calls := range callees {
			sort.Slice(calls, func(i, j int) bool { return calls[i].start < calls[j].start })
			if minute == 0 {
				minute = calls[0].start / 1000 / 60 * 60
			}
			k := edgeKey{caller, callee, minute}
			a := w.edges[k]
			if a == nil {
				a = &edgeAgg{buckets: make([]int64, len(Buckets)), codes: map[string]int64{}}
				w.edges[k] = a
			}
			a.parents++
			n := int64(len(calls))
			a.calls += n
			if n > 1 {
				a.repeatParents++
			}
			if n > a.maxPerReq {
				a.maxPerReq = n
			}
			for i, c := range calls {
				a.sum += c.dur
				a.max = math.Max(a.max, c.dur)
				for bi, ub := range Buckets {
					if c.dur <= ub {
						a.buckets[bi]++
						break
					}
				}
				if c.isErr {
					a.errors++
					a.errSum += c.dur
				}
				if c.cls.timeout {
					a.timeouts++
				}
				if c.cls.refused {
					a.refused++
				}
				if c.cls.dns {
					a.dns++
				}
				if c.cls.throttled {
					a.c429++
				}
				is5xx := len(c.code) == 3 && c.code[0] == '5'
				if is5xx {
					a.c5xx++
				}
				if len(c.code) == 3 && c.code[0] == '4' {
					a.c4xx++
				}
				if len(c.code) == 3 && (c.code[0] == '4' || c.code[0] == '5') && len(a.codes) < 64 {
					a.codes[c.code]++
				}
				for _, k := range c.keys {
					addKey(a.codes, k, 1)
				}
				if is5xx || c.cls.timeout || c.cls.refused || c.cls.dns || c.cls.throttled {
					a.failed++
				}
				if c.permanent {
					a.permanent++
				}
				if i > 0 && calls[i-1].permanent {
					a.retriesAfterPermanent++
				}
				if i > 0 && calls[i-1].isErr && c.start-calls[i-1].end < fastRetryMs {
					a.fastRetries++
				}
			}
			if req != nil {
				w.linkCallee(caller, callee)
			}
		}
	}
}

// linkCallee links a dependency operation to the handler of the request
// that called it.
func (w *Writer) linkCallee(caller, callee int64) {
	cl, ok := w.opLinks[caller]
	if !ok || cl.link.File == "" {
		return
	}
	l := cl.link
	l.Method = link.TraceParent
	l.Confidence = math.Round(cl.link.Confidence*0.85*100) / 100
	l.Detail = fmt.Sprintf("called while serving a request handled by %s", cl.link.Symbol)
	k := linkKey{cl.svc, cl.version, fmt.Sprintf("op:%d", callee)}
	if l.Confidence <= w.best[k] {
		return
	}
	w.best[k] = l.Confidence
	w.links[k] = l
}

func (w *Writer) flushEdges(tx *sql.Tx) error {
	for k, a := range w.edges {
		var (
			parents, calls, errs, to, rf, dns, c429, c5xx, rp, fr, mpr int64
			c4xx, perm, rap, failed                                    int64
			sum, errSum, mx                                            float64
			bs, cs                                                     string
		)
		err := tx.QueryRow(`SELECT parents, calls, errors, timeouts, refused, dns, c429, c5xx, sum_ms, err_sum_ms, max_ms, buckets,
			repeat_parents, fast_retries, max_per_request, c4xx, permanent, retries_after_permanent, failed, codes
			FROM edge_minutes WHERE caller_op=? AND callee_op=? AND minute=?`,
			k.caller, k.callee, k.minute).Scan(&parents, &calls, &errs, &to, &rf, &dns, &c429, &c5xx, &sum, &errSum, &mx, &bs, &rp, &fr, &mpr,
			&c4xx, &perm, &rap, &failed, &cs)
		if err != nil && err != sql.ErrNoRows {
			return err
		}
		if err == nil {
			var ob []int64
			json.Unmarshal([]byte(bs), &ob)
			for i := range ob {
				if i < len(a.buckets) {
					a.buckets[i] += ob[i]
				}
			}
			a.parents += parents
			a.calls += calls
			a.errors += errs
			a.timeouts += to
			a.refused += rf
			a.dns += dns
			a.c429 += c429
			a.c5xx += c5xx
			a.sum += sum
			a.errSum += errSum
			a.max = math.Max(a.max, mx)
			a.repeatParents += rp
			a.fastRetries += fr
			if mpr > a.maxPerReq {
				a.maxPerReq = mpr
			}
			a.c4xx += c4xx
			a.permanent += perm
			a.retriesAfterPermanent += rap
			a.failed += failed
			oc := map[string]int64{}
			json.Unmarshal([]byte(cs), &oc)
			for c, n := range oc {
				if _, ok := a.codes[c]; ok || len(a.codes) < 64 {
					a.codes[c] += n
				}
			}
		}
		b, _ := json.Marshal(a.buckets)
		c, _ := json.Marshal(a.codes)
		if _, err := tx.Exec(`INSERT OR REPLACE INTO edge_minutes(caller_op, callee_op, minute, parents, calls, errors, timeouts, refused, dns,
			c429, c5xx, sum_ms, err_sum_ms, max_ms, buckets, repeat_parents, fast_retries, max_per_request,
			c4xx, permanent, retries_after_permanent, failed, codes) VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)`,
			k.caller, k.callee, k.minute, a.parents, a.calls, a.errors, a.timeouts, a.refused, a.dns, a.c429, a.c5xx,
			a.sum, a.errSum, a.max, string(b), a.repeatParents, a.fastRetries, a.maxPerReq,
			a.c4xx, a.permanent, a.retriesAfterPermanent, a.failed, string(c)); err != nil {
			return err
		}
	}
	return nil
}

// edgeKeys are a call's gRPC code and error keys.
func edgeKeys(s *telemetry.Span) []string {
	keys := errorKeys(s)
	if g := s.Attr("rpc.grpc.status_code"); g != "" && g != "0" {
		keys = append(keys, "grpc:"+g)
	}
	return keys
}
