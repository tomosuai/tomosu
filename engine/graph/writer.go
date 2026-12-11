// Copyright 2026 Tomosu AI Inc and the Tomosu contributors
// SPDX-License-Identifier: AGPL-3.0-only
// Additional terms under AGPL section 7 apply: see ADDITIONAL-TERMS.md.

package graph

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"hash/fnv"
	"math"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/tomosuai/tomosu/engine/codestore"
	"github.com/tomosuai/tomosu/engine/link"
	"github.com/tomosuai/tomosu/engine/telemetry"
)

// CodeResolver finds the code index for a running service version.
type CodeResolver interface {
	Resolve(service, version string) codestore.Resolution
}

// thirdPartyMarker is implemented by resolvers that can be told a service is
// third-party software (codestore.Store).
type thirdPartyMarker interface {
	MarkThirdParty(service, software string)
}

// Source yields batches (ingest.Receiver).
type Source interface {
	Next(ctx context.Context) (*telemetry.Batch, bool)
}

// WriterConfig tunes reduction.
type WriterConfig struct {
	// SampleOneIn keeps 1 in N ordinary traces in detail; errors, slow spans
	// and the rest of their traces are always kept.
	SampleOneIn int
	// SlowMs marks a span slow.
	SlowMs float64
	// Cardinality caps per service; beyond them data is aggregated as "other".
	MaxOps, MaxTemplates, MaxMetrics int
	// MaxSeriesPerMetric caps the attributed series (telemetry.SeriesAttrs)
	// one metric of one service may have; points of further series are
	// dropped and counted as cardinality overflow.
	MaxSeriesPerMetric int
	// DedupeEntries bounds the memory used to drop spans exported twice.
	DedupeEntries int
}

// DefaultWriterConfig returns defaults.
func DefaultWriterConfig() WriterConfig {
	return WriterConfig{SampleOneIn: 20, SlowMs: telemetry.SlowMs, MaxOps: 2000, MaxTemplates: 5000, MaxMetrics: 500, MaxSeriesPerMetric: 32, DedupeEntries: 500_000}
}

// Buckets are latency histogram upper bounds in milliseconds (last is +Inf).
var Buckets = []float64{1, 2, 5, 10, 25, 50, 100, 250, 500, 1000, 2500, 5000, 10000, 30000, 60000, math.Inf(1)}

// WriterStats count reduction work.
type WriterStats struct {
	Started     time.Time `json:"started"`
	Spans       uint64    `json:"spans"`
	Logs        uint64    `json:"logs"`
	Points      uint64    `json:"points"`
	Duplicates  uint64    `json:"duplicate_spans_dropped"`
	KeptSpans   uint64    `json:"spans_kept_in_detail"`
	Overflow    uint64    `json:"cardinality_overflow"`
	Flushes     uint64    `json:"flushes"`
	FlushErrors uint64    `json:"flush_errors"`
	LastFlush   time.Time `json:"last_flush,omitempty"`
	LastError   string    `json:"last_error,omitempty"`
}

type svcKey struct{ env, cluster, ns, name string }
type opKey struct {
	svc              int64
	kind, name, peer string
}
type minKey struct {
	op      int64
	minute  int64
	version string
}
type instKey struct {
	svc               int64
	instance, version string
}
type tplKey struct {
	svc      int64
	severity int
	template string
}
type excKey struct {
	svc, op      int64
	typ, message string
}
type logMinKey struct {
	tpl     int64
	minute  int64
	version string
}
type metKey struct {
	svc            int64
	instance, name string
	minute         int64
}
type linkKey struct {
	svc              int64
	version, subject string
}

type agg struct {
	count, errors                     int64
	timeouts, refused, dns, throttled int64
	sum, errSum, max                  float64
	buckets                           []int64
	codes                             map[string]int64
}

type instAgg struct {
	lang        string
	first, last int64
}

type tplAgg struct {
	count, withTrace, last int64
	// The most recent exception recorded with the template.
	excType, excMsg string
	excAt           int64
}
type excAgg struct{ count, first, last int64 }
type metAgg struct {
	kind, unit          string
	monotonic           bool
	count               int64
	sum, min, max, last float64
}

type spanRow struct {
	traceID, spanID, parentID string
	svc, op                   int64
	instance, version         string
	start                     int64
	dur                       float64
	isErr                     bool
	reason, attrs, status     string
	excType, excMsg, frames   string
}

// opLink is the best known link of an operation, kept across flushes so
// dependency calls can be attributed to their caller's handler.
type opLink struct {
	svc     int64
	version string
	link    link.Link
}

type resolved struct {
	res codestore.Resolution
	at  time.Time
}

// Writer reduces batches into the store. Add and Flush must be called from
// one goroutine (Run does this); Stats is safe from any goroutine.
type Writer struct {
	st   *Store
	code CodeResolver
	cfg  WriterConfig
	now  func() time.Time

	svcs                        map[svcKey]int64
	ops                         map[opKey]int64
	tpls                        map[tplKey]int64
	opsPer, tplsPer, metricsPer map[int64]int
	metricNames                 map[int64]map[string]bool
	metricSeries                map[int64]map[string]map[string]bool
	opMin                       map[minKey]*agg
	inst                        map[instKey]*instAgg
	svcSeen                     map[int64]int64
	spans                       []spanRow
	exc                         map[excKey]*excAgg
	tplAgg                      map[int64]*tplAgg
	logMin                      map[logMinKey]int64
	met                         map[metKey]*metAgg
	links                       map[linkKey]link.Link
	best                        map[linkKey]float64
	resolve                     map[string]resolved
	thirdParty                  map[string]bool // services already recognised as third-party software
	dedupe                      [2]map[[24]byte]struct{}
	hot                         map[string]int64
	avg                         map[int64]float64
	traces                      map[string]*traceBuf
	edges                       map[edgeKey]*edgeAgg
	opLinks                     map[int64]opLink

	mu    sync.Mutex
	stats WriterStats
	// forget holds versions the store pruned the links of (guarded by mu);
	// write clears them from best, so they are linked again if they return.
	forget []VersionKey
}

// NewWriter returns a Writer.
func NewWriter(st *Store, code CodeResolver, cfg WriterConfig) *Writer {
	d := DefaultWriterConfig()
	if cfg.SampleOneIn <= 0 {
		cfg.SampleOneIn = d.SampleOneIn
	}
	if cfg.SlowMs <= 0 {
		cfg.SlowMs = d.SlowMs
	}
	if cfg.MaxOps <= 0 {
		cfg.MaxOps = d.MaxOps
	}
	if cfg.MaxTemplates <= 0 {
		cfg.MaxTemplates = d.MaxTemplates
	}
	if cfg.MaxMetrics <= 0 {
		cfg.MaxMetrics = d.MaxMetrics
	}
	if cfg.DedupeEntries <= 0 {
		cfg.DedupeEntries = d.DedupeEntries
	}
	if cfg.MaxSeriesPerMetric <= 0 {
		cfg.MaxSeriesPerMetric = d.MaxSeriesPerMetric
	}
	w := &Writer{st: st, code: code, cfg: cfg, now: time.Now,
		svcs: map[svcKey]int64{}, ops: map[opKey]int64{}, tpls: map[tplKey]int64{},
		opsPer: map[int64]int{}, tplsPer: map[int64]int{}, metricsPer: map[int64]int{}, metricNames: map[int64]map[string]bool{},
		metricSeries: map[int64]map[string]map[string]bool{},
		best:         map[linkKey]float64{}, resolve: map[string]resolved{}, thirdParty: map[string]bool{}, hot: map[string]int64{}, avg: map[int64]float64{},
		traces: map[string]*traceBuf{}, opLinks: map[int64]opLink{},
		dedupe: [2]map[[24]byte]struct{}{{}, {}}}
	w.reset()
	w.stats.Started = time.Now().UTC()
	st.OnIdleVersions(func(vs []VersionKey) {
		w.mu.Lock()
		w.forget = append(w.forget, vs...)
		w.mu.Unlock()
	})
	return w
}

// forgetIdle drops what best knows about versions whose links the store
// pruned. It runs on the writer's own goroutine, like everything that
// touches best.
func (w *Writer) forgetIdle() {
	w.mu.Lock()
	vs := w.forget
	w.forget = nil
	w.mu.Unlock()
	if len(vs) == 0 {
		return
	}
	gone := make(map[VersionKey]bool, len(vs))
	for _, v := range vs {
		gone[v] = true
	}
	for k := range w.best {
		if gone[VersionKey{k.svc, k.version}] {
			delete(w.best, k)
		}
	}
}

func (w *Writer) reset() {
	w.opMin, w.inst, w.svcSeen = map[minKey]*agg{}, map[instKey]*instAgg{}, map[int64]int64{}
	w.spans, w.exc, w.tplAgg = nil, map[excKey]*excAgg{}, map[int64]*tplAgg{}
	w.logMin, w.met, w.links = map[logMinKey]int64{}, map[metKey]*metAgg{}, map[linkKey]link.Link{}
	w.edges = map[edgeKey]*edgeAgg{}
}

// Stats returns counters.
func (w *Writer) Stats() WriterStats {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.stats
}

func (w *Writer) count(f func(*WriterStats)) {
	w.mu.Lock()
	f(&w.stats)
	w.mu.Unlock()
}

// --- ids ---

func (w *Writer) serviceID(r *telemetry.Resource) (int64, error) {
	k := svcKey{r.Env, r.Cluster, r.Namespace, r.Service}
	if id, ok := w.svcs[k]; ok {
		return id, nil
	}
	now := w.now().UnixMilli()
	var id int64
	err := w.st.db.QueryRow(`INSERT INTO services(env, cluster, namespace, name, first_seen, last_seen) VALUES(?,?,?,?,?,?)
		ON CONFLICT(env, cluster, namespace, name) DO UPDATE SET last_seen=excluded.last_seen RETURNING id`,
		k.env, k.cluster, k.ns, k.name, now, now).Scan(&id)
	if err != nil {
		return 0, err
	}
	w.svcs[k] = id
	return id, nil
}

func (w *Writer) opID(svc int64, kind, system, name, peer string) (int64, error) {
	k := opKey{svc, kind, name, peer}
	if id, ok := w.ops[k]; ok {
		return id, nil
	}
	if w.opsPer[svc] >= w.cfg.MaxOps {
		w.count(func(s *WriterStats) { s.Overflow++ })
		k = opKey{svc, kind, "other", ""}
		if id, ok := w.ops[k]; ok {
			return id, nil
		}
		name, peer = "other", ""
	}
	var id int64
	err := w.st.db.QueryRow(`INSERT INTO operations(service_id, kind, system, name, peer) VALUES(?,?,?,?,?)
		ON CONFLICT(service_id, kind, name, peer) DO UPDATE SET system=excluded.system RETURNING id`,
		svc, kind, system, name, peer).Scan(&id)
	if err != nil {
		return 0, err
	}
	w.ops[k] = id
	w.opsPer[svc]++
	return id, nil
}

func (w *Writer) templateID(svc int64, severity int, tpl string, ts int64) (int64, error) {
	k := tplKey{svc, severity, tpl}
	if id, ok := w.tpls[k]; ok {
		return id, nil
	}
	if w.tplsPer[svc] >= w.cfg.MaxTemplates {
		w.count(func(s *WriterStats) { s.Overflow++ })
		k.template = "<other>"
		if id, ok := w.tpls[k]; ok {
			return id, nil
		}
	}
	var id int64
	err := w.st.db.QueryRow(`INSERT INTO log_templates(service_id, severity, template, count, with_trace, first_seen, last_seen) VALUES(?,?,?,0,0,?,?)
		ON CONFLICT(service_id, severity, template) DO UPDATE SET severity=excluded.severity RETURNING id`,
		svc, severity, k.template, ts, ts).Scan(&id)
	if err != nil {
		return 0, err
	}
	w.tpls[k] = id
	w.tplsPer[svc]++
	return id, nil
}

// --- reduction ---

// operation names a span the way an engineer would: an endpoint by method
// and route, a dependency by what it calls.
func operation(s *telemetry.Span) (kind, system, name, peer string) {
	kind = s.Kind
	method := s.Attr("http.request.method", "http.method")
	switch {
	case s.Attr("gen_ai.system", "gen_ai.provider.name") != "":
		system = "genai:" + s.Attr("gen_ai.system", "gen_ai.provider.name")
		peer = s.Attr("gen_ai.system", "gen_ai.provider.name")
		name = firstNonEmpty(s.Attr("gen_ai.operation.name"), s.Name)
	case s.Attr("db.system", "db.system.name") != "":
		system = "db:" + s.Attr("db.system", "db.system.name")
		peer = firstNonEmpty(s.Attr("db.namespace", "db.name"), s.Attr("server.address", "net.peer.name"), s.Attr("db.system", "db.system.name"))
		name = firstNonEmpty(s.Attr("db.operation.name", "db.operation"), firstWord(s.Attr("db.query.text", "db.statement")), s.Name)
	case s.Attr("rpc.system") != "":
		system = "rpc:" + s.Attr("rpc.system")
		peer = firstNonEmpty(s.Attr("rpc.service"), s.Attr("server.address", "net.peer.name"))
		name = firstNonEmpty(s.Attr("rpc.method"), s.Name)
	case s.Attr("messaging.system") != "":
		system = "messaging:" + s.Attr("messaging.system")
		peer = s.Attr("messaging.destination.name")
		name = firstNonEmpty(s.Attr("messaging.operation.type", "messaging.operation"), s.Name)
	case method != "":
		system = "http"
		if kind == "server" {
			if r := s.Attr("http.route"); r != "" {
				name = strings.ToUpper(method) + " " + r
			}
		} else {
			peer = firstNonEmpty(s.Attr("server.address", "net.peer.name", "peer.service"), hostOf(s.Attr("url.full", "http.url")))
			name = strings.ToUpper(method)
		}
	}
	if name == "" {
		name = s.Name
	}
	if kind == "server" || kind == "consumer" {
		peer = ""
	}
	return kind, system, name, peer
}

func firstWord(s string) string {
	if f := strings.Fields(s); len(f) > 0 {
		return strings.ToUpper(f[0])
	}
	return ""
}

func hostOf(u string) string {
	if i := strings.Index(u, "://"); i >= 0 {
		u = u[i+3:]
	}
	if i := strings.IndexAny(u, "/?"); i >= 0 {
		u = u[:i]
	}
	return u
}

func firstNonEmpty(v ...string) string {
	for _, s := range v {
		if s != "" {
			return s
		}
	}
	return ""
}

func statusClass(s *telemetry.Span) []string {
	var out []string
	if c := s.Attr("http.response.status_code", "http.status_code"); len(c) == 3 {
		out = append(out, c[:1]+"xx")
		if c[0] == '4' || c[0] == '5' {
			out = append(out, c)
		}
	}
	if g := s.Attr("rpc.grpc.status_code"); g != "" && g != "0" {
		out = append(out, "grpc:"+g)
	}
	return out
}

func (w *Writer) duplicate(s *telemetry.Span) bool {
	var k [24]byte
	tid, _ := hex.DecodeString(s.TraceID)
	sid, _ := hex.DecodeString(s.SpanID)
	copy(k[:16], tid)
	copy(k[16:], sid)
	if _, ok := w.dedupe[0][k]; ok {
		return true
	}
	if _, ok := w.dedupe[1][k]; ok {
		return true
	}
	if len(w.dedupe[0]) >= w.cfg.DedupeEntries/2 {
		w.dedupe[1], w.dedupe[0] = w.dedupe[0], map[[24]byte]struct{}{}
	}
	w.dedupe[0][k] = struct{}{}
	return false
}

func sampled(traceID string, n int) bool {
	h := fnv.New32a()
	h.Write([]byte(traceID))
	return h.Sum32()%uint32(n) == 0
}

// Add reduces one batch into pending state.
func (w *Writer) Add(b *telemetry.Batch) error {
	now := w.now()
	for i := range b.Spans {
		if err := w.addSpan(&b.Spans[i], now); err != nil {
			return err
		}
	}
	for i := range b.Logs {
		if err := w.addLog(&b.Logs[i], now); err != nil {
			return err
		}
	}
	for i := range b.Points {
		if err := w.addPoint(&b.Points[i], now); err != nil {
			return err
		}
	}
	w.count(func(s *WriterStats) {
		s.Spans += uint64(len(b.Spans))
		s.Logs += uint64(len(b.Logs))
		s.Points += uint64(len(b.Points))
	})
	return nil
}

func (w *Writer) touch(svc int64, r *telemetry.Resource, ts int64) {
	if ts > w.svcSeen[svc] {
		w.svcSeen[svc] = ts
	}
	k := instKey{svc, r.Instance, r.Version}
	a := w.inst[k]
	if a == nil {
		a = &instAgg{lang: r.Language, first: ts, last: ts}
		w.inst[k] = a
	}
	a.first, a.last = min(a.first, ts), max(a.last, ts)
}

func (w *Writer) addSpan(s *telemetry.Span, now time.Time) error {
	if s.TraceID != "" && w.duplicate(s) {
		w.count(func(st *WriterStats) { st.Duplicates++ })
		return nil
	}
	svc, err := w.serviceID(s.Res)
	if err != nil {
		return err
	}
	w.noteThirdParty(s)
	ts := s.Start
	if ts.IsZero() || ts.After(now.Add(5*time.Minute)) {
		ts = now // tolerate clock skew: never file data in the future
	}
	w.touch(svc, s.Res, ts.UnixMilli())
	kind, system, name, peer := operation(s)
	op, err := w.opID(svc, kind, system, name, peer)
	if err != nil {
		return err
	}
	minute := ts.Unix() / 60 * 60
	mk := minKey{op, minute, s.Res.Version}
	a := w.opMin[mk]
	if a == nil {
		a = &agg{buckets: make([]int64, len(Buckets)), codes: map[string]int64{}}
		w.opMin[mk] = a
	}
	a.count++
	a.sum += s.DurMs
	a.max = math.Max(a.max, s.DurMs)
	for i, ub := range Buckets {
		if s.DurMs <= ub {
			a.buckets[i]++
			break
		}
	}
	isErr := s.Error || len(s.Exceptions) > 0
	if isErr {
		a.errors++
		a.errSum += s.DurMs
	}
	cls := classify(s)
	if cls.timeout {
		a.timeouts++
	}
	if cls.refused {
		a.refused++
	}
	if cls.dns {
		a.dns++
	}
	if cls.throttled {
		a.throttled++
	}
	w.buffer(s, svc, op, kind, isErr, now)
	for _, c := range statusClass(s) {
		a.codes[c]++
	}
	for _, k := range errorKeys(s) {
		addKey(a.codes, k, 1)
	}

	// Keep detail: errors, slow spans, the rest of their traces, and a
	// deterministic sample of whole traces.
	avg := w.avg[op]
	w.avg[op] = avg*0.95 + s.DurMs*0.05
	reason := ""
	switch {
	case isErr:
		reason = "error"
		w.hot[s.TraceID] = now.Unix()
	case s.DurMs >= w.cfg.SlowMs || (avg > 0 && a.count > 20 && s.DurMs > 4*avg && s.DurMs > 50):
		reason = "slow"
		w.hot[s.TraceID] = now.Unix()
	case w.hot[s.TraceID] != 0:
		reason = "trace"
	case sampled(s.TraceID, w.cfg.SampleOneIn):
		reason = "sample"
	}
	if len(w.hot) > 100_000 {
		for k, t := range w.hot {
			if now.Unix()-t > 300 {
				delete(w.hot, k)
			}
		}
	}
	var frames []telemetry.Frame
	excType, excMsg := "", ""
	if len(s.Exceptions) > 0 {
		e := s.Exceptions[len(s.Exceptions)-1]
		excType, excMsg, frames = e.Type, e.Message, e.Frames
	}
	if reason != "" {
		attrs, _ := json.Marshal(s.Attrs)
		fr, _ := json.Marshal(frames)
		w.spans = append(w.spans, spanRow{traceID: s.TraceID, spanID: s.SpanID, parentID: s.ParentID, svc: svc, op: op,
			instance: s.Res.Instance, version: s.Res.Version, start: ts.UnixMilli(), dur: s.DurMs, isErr: isErr, reason: reason,
			attrs: string(attrs), status: s.StatusMsg, excType: excType, excMsg: excMsg, frames: string(fr)})
	}
	for _, e := range s.Exceptions {
		k := excKey{svc, op, e.Type, e.Message}
		x := w.exc[k]
		if x == nil {
			x = &excAgg{first: ts.UnixMilli()}
			w.exc[k] = x
		}
		x.count++
		x.last = max(x.last, ts.UnixMilli())
	}
	w.linkSpan(svc, op, kind, s)
	return nil
}

// noteThirdParty tells the index store when a service's spans come from
// third-party software (such as the LiteLLM Proxy), so the service is not
// reported as missing a code index.
func (w *Writer) noteThirdParty(s *telemetry.Span) {
	if w.code == nil || s.Scope == "" || w.thirdParty[s.Res.Service] {
		return
	}
	if sw := codestore.ThirdPartyScope(s.Scope); sw != "" {
		w.thirdParty[s.Res.Service] = true
		if m, ok := w.code.(thirdPartyMarker); ok {
			m.MarkThirdParty(s.Res.Service, sw)
		}
		for k := range w.resolve {
			if strings.HasPrefix(k, s.Res.Service+"\x00") {
				delete(w.resolve, k)
			}
		}
	}
}

func (w *Writer) resolution(service, version string) codestore.Resolution {
	if w.code == nil {
		return codestore.Resolution{Reason: "no code index folder configured"}
	}
	key := service + "\x00" + version
	if r, ok := w.resolve[key]; ok && time.Since(r.at) < 30*time.Second {
		return r.res
	}
	res := w.code.Resolve(service, version)
	w.resolve[key] = resolved{res, time.Now()}
	return res
}

// offer records a link candidate if it beats what is known for the subject.
func (w *Writer) offer(svc int64, version, subject string, l link.Link, res codestore.Resolution) {
	l.Confidence = math.Round(l.Confidence*res.Factor*100) / 100
	if res.Factor < 1 {
		l.Detail += "; " + res.Reason
	}
	k := linkKey{svc, version, subject}
	if l.Confidence <= w.best[k] {
		return
	}
	w.best[k] = l.Confidence
	w.links[k] = l
	var op int64
	if n, _ := fmt.Sscanf(subject, "op:%d", &op); n == 1 && l.File != "" {
		w.opLinks[op] = opLink{svc: svc, version: version, link: l}
	}
}

func (w *Writer) linkSpan(svc, op int64, kind string, s *telemetry.Span) {
	res := w.resolution(s.Res.Service, s.Res.Version)
	if res.Entry == nil {
		return
	}
	v := res.Entry.View
	subject := fmt.Sprintf("op:%d", op)
	code := telemetry.CodeRef{File: s.Attr("code.file.path", "code.filepath"), Function: s.Attr("code.function.name", "code.function"),
		Namespace: s.Attr("code.namespace")}
	fmt.Sscan(s.Attr("code.line.number", "code.lineno"), &code.Line)
	// codeLink is where the span says its own code is (code.* attributes).
	var codeLink *link.Link
	if !code.Empty() {
		if l, ok := v.ForCode(code, link.CodeAttributes); ok {
			w.offer(svc, s.Res.Version, subject, l, res)
			cl := l
			codeLink = &cl
		}
	}
	if kind == "server" {
		if l, ok := v.ForRoute(s.Attr("http.request.method", "http.method"), s.Attr("http.route")); ok {
			w.offer(svc, s.Res.Version, subject, l, res)
		}
	}
	for _, e := range s.Exceptions {
		if _, ok := v.ForFrames(e.Frames); !ok && codeLink != nil {
			// An exception whose stack has no frame in the code (a driver
			// raising it from its own callback) is still the failure of the
			// span that names its code: point it there, a little less surely
			// than the attributes themselves.
			l := *codeLink
			l.Confidence *= 0.95
			l.Detail = "raised in a span that names this code: " + l.Detail
			w.offer(svc, s.Res.Version, fmt.Sprintf("exc:%d:%s", op, e.Type), l, res)
			continue
		}
		if l, ok := v.ForFrames(e.Frames); ok {
			w.offer(svc, s.Res.Version, fmt.Sprintf("exc:%d:%s", op, e.Type), l, res)
			if kind == "server" {
				// The handler's own exception says where the endpoint's code is,
				// a little less surely than its route.
				l.Confidence *= 0.9
				l.Detail = "from an exception raised while serving it: " + l.Detail
				w.offer(svc, s.Res.Version, subject, l, res)
			}
		}
	}
	if kind == "server" {
		w.offer(svc, s.Res.Version, subject, v.ForService(), res)
	}
}

func (w *Writer) addLog(l *telemetry.Log, now time.Time) error {
	svc, err := w.serviceID(l.Res)
	if err != nil {
		return err
	}
	ts := l.Time
	if ts.IsZero() || ts.After(now.Add(5*time.Minute)) {
		ts = now
	}
	w.touch(svc, l.Res, ts.UnixMilli())
	id, err := w.templateID(svc, l.Severity, l.Template, ts.UnixMilli())
	if err != nil {
		return err
	}
	a := w.tplAgg[id]
	if a == nil {
		a = &tplAgg{}
		w.tplAgg[id] = a
	}
	a.count++
	if l.TraceID != "" && strings.Trim(l.TraceID, "0") != "" {
		a.withTrace++
	}
	a.last = max(a.last, ts.UnixMilli())
	if e := l.Exception; e != nil && (e.Type != "" || e.Message != "") && ts.UnixMilli() >= a.excAt {
		a.excType, a.excMsg, a.excAt = truncate(e.Type, 200), truncate(e.Message, 500), ts.UnixMilli()
	}
	w.logMin[logMinKey{id, ts.Unix() / 60 * 60, l.Res.Version}]++

	res := w.resolution(l.Res.Service, l.Res.Version)
	if res.Entry == nil {
		return nil
	}
	v, subject := res.Entry.View, fmt.Sprintf("log:%d", id)
	if !l.Code.Empty() {
		if lk, ok := v.ForCode(l.Code, link.LogAttributes); ok {
			w.offer(svc, l.Res.Version, subject, lk, res)
		}
	}
	if l.Exception != nil {
		if lk, ok := v.ForFrames(l.Exception.Frames); ok {
			w.offer(svc, l.Res.Version, subject, lk, res)
		}
	}
	if w.best[linkKey{svc, l.Res.Version, subject}] < link.Base[link.LogTemplate]*res.Factor {
		if lk, ok := v.ForLogTemplate(l.Template); ok {
			w.offer(svc, l.Res.Version, subject, lk, res)
		}
	}
	return nil
}

func (w *Writer) addPoint(p *telemetry.Point, now time.Time) error {
	svc, err := w.serviceID(p.Res)
	if err != nil {
		return err
	}
	ts := p.Time
	if ts.IsZero() || ts.After(now.Add(5*time.Minute)) {
		ts = now
	}
	w.touch(svc, p.Res, ts.UnixMilli())
	names := w.metricNames[svc]
	if names == nil {
		names = map[string]bool{}
		w.metricNames[svc] = names
	}
	if !names[p.Name] {
		if len(names) >= w.cfg.MaxMetrics {
			w.count(func(s *WriterStats) { s.Overflow++ })
			return nil
		}
		names[p.Name] = true
	}
	name := p.Name
	if len(p.Attrs) > 0 {
		name = SeriesName(p.Name, p.Attrs)
		series := w.metricSeries[svc]
		if series == nil {
			series = map[string]map[string]bool{}
			w.metricSeries[svc] = series
		}
		seen := series[p.Name]
		if seen == nil {
			seen = map[string]bool{}
			series[p.Name] = seen
		}
		if !seen[name] {
			if len(seen) >= w.cfg.MaxSeriesPerMetric {
				w.count(func(s *WriterStats) { s.Overflow++ })
				return nil
			}
			seen[name] = true
		}
	}
	k := metKey{svc, p.Res.Instance, name, ts.Unix() / 60 * 60}
	m := w.met[k]
	if m == nil {
		m = &metAgg{kind: p.Kind, unit: p.Unit, min: math.Inf(1), max: math.Inf(-1)}
		w.met[k] = m
	}
	m.monotonic = p.Monotonic
	v := p.Value
	if p.Kind == "histogram" || p.Kind == "summary" {
		if p.Count > 0 {
			v = p.Value / float64(p.Count) // mean of the distribution
		}
	}
	m.count++
	m.sum += v
	m.min, m.max, m.last = math.Min(m.min, v), math.Max(m.max, v), v
	return nil
}

// --- flushing ---

// Flush writes pending state in one transaction.
func (w *Writer) Flush() error {
	err := w.flush()
	w.count(func(s *WriterStats) {
		s.Flushes++
		s.LastFlush = time.Now().UTC()
		if err != nil {
			s.FlushErrors++
			s.LastError = err.Error()
		}
	})
	return err
}

func (w *Writer) flush() error {
	w.processTraces(time.Now(), false)
	return w.write()
}

// FlushAll processes every buffered trace, settled or not, then flushes
// (shutdown and tests).
func (w *Writer) FlushAll() error {
	w.processTraces(time.Now(), true)
	return w.Flush()
}

func (w *Writer) write() error {
	w.forgetIdle()
	tx, err := w.st.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	for svc, last := range w.svcSeen {
		if _, err := tx.Exec(`UPDATE services SET last_seen=max(last_seen, ?) WHERE id=?`, last, svc); err != nil {
			return err
		}
	}
	for k, a := range w.inst {
		if _, err := tx.Exec(`INSERT INTO instances(service_id, instance, version, language, first_seen, last_seen) VALUES(?,?,?,?,?,?)
			ON CONFLICT(service_id, instance, version) DO UPDATE SET last_seen=max(last_seen, excluded.last_seen), first_seen=min(first_seen, excluded.first_seen)`,
			k.svc, k.instance, k.version, a.lang, a.first, a.last); err != nil {
			return err
		}
	}
	for k, a := range w.opMin {
		if err := mergeOpMinute(tx, k, a); err != nil {
			return err
		}
	}
	kept := 0
	for _, r := range w.spans {
		res, err := tx.Exec(`INSERT OR IGNORE INTO spans(trace_id, span_id, parent_id, service_id, op_id, instance, version, start, dur_ms, error, reason, attrs, status, exc_type, exc_message, frames)
			VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)`, r.traceID, r.spanID, r.parentID, r.svc, r.op, r.instance, r.version, r.start, r.dur,
			boolInt(r.isErr), r.reason, r.attrs, r.status, r.excType, r.excMsg, r.frames)
		if err != nil {
			return err
		}
		if n, _ := res.RowsAffected(); n > 0 {
			kept++
		}
	}
	for k, x := range w.exc {
		if _, err := tx.Exec(`INSERT INTO exceptions(service_id, op_id, type, message, count, first_seen, last_seen) VALUES(?,?,?,?,?,?,?)
			ON CONFLICT(service_id, op_id, type, message) DO UPDATE SET count=count+excluded.count, last_seen=max(last_seen, excluded.last_seen)`,
			k.svc, k.op, k.typ, k.message, x.count, x.first, x.last); err != nil {
			return err
		}
	}
	for id, a := range w.tplAgg {
		if _, err := tx.Exec(`UPDATE log_templates SET count=count+?, with_trace=with_trace+?, last_seen=max(last_seen, ?) WHERE id=?`,
			a.count, a.withTrace, a.last, id); err != nil {
			return err
		}
		if a.excAt > 0 {
			if _, err := tx.Exec(`UPDATE log_templates SET exc_type=?, exc_message=?, exc_at=? WHERE id=? AND exc_at <= ?`,
				a.excType, a.excMsg, a.excAt, id, a.excAt); err != nil {
				return err
			}
		}
	}
	if err := w.flushEdges(tx); err != nil {
		return err
	}
	for k, n := range w.logMin {
		if _, err := tx.Exec(`INSERT INTO log_minutes(template_id, minute, version, count) VALUES(?,?,?,?)
			ON CONFLICT(template_id, minute, version) DO UPDATE SET count=count+excluded.count`, k.tpl, k.minute, k.version, n); err != nil {
			return err
		}
	}
	for k, m := range w.met {
		if _, err := tx.Exec(`INSERT INTO metric_minutes(service_id, instance, name, minute, kind, unit, count, sum, min, max, last, monotonic) VALUES(?,?,?,?,?,?,?,?,?,?,?,?)
			ON CONFLICT(service_id, instance, name, minute) DO UPDATE SET count=count+excluded.count, sum=sum+excluded.sum,
			min=min(min, excluded.min), max=max(max, excluded.max), last=excluded.last, monotonic=excluded.monotonic`,
			k.svc, k.instance, k.name, k.minute, m.kind, m.unit, m.count, m.sum, m.min, m.max, m.last, boolInt(m.monotonic)); err != nil {
			return err
		}
	}
	now := time.Now().UnixMilli()
	for k, l := range w.links {
		if _, err := tx.Exec(`INSERT INTO links(service_id, version, subject, repo, commit_sha, file, line, symbol, method, confidence, detail, updated)
			VALUES(?,?,?,?,?,?,?,?,?,?,?,?)
			ON CONFLICT(service_id, version, subject) DO UPDATE SET repo=excluded.repo, commit_sha=excluded.commit_sha, file=excluded.file,
			line=excluded.line, symbol=excluded.symbol, method=excluded.method, confidence=excluded.confidence, detail=excluded.detail, updated=excluded.updated
			WHERE excluded.confidence >= links.confidence`,
			k.svc, k.version, k.subject, l.Repo, l.Commit, l.File, l.Line, l.Symbol, l.Method, l.Confidence, l.Detail, now); err != nil {
			return err
		}
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	w.count(func(s *WriterStats) { s.KeptSpans += uint64(kept) })
	w.reset()
	return nil
}

func mergeOpMinute(tx *sql.Tx, k minKey, a *agg) error {
	var count, errs, to, rf, dns, th int64
	var sum, errSum, mx float64
	var bs, cs string
	err := tx.QueryRow(`SELECT count, errors, sum_ms, max_ms, buckets, codes, err_sum_ms, timeouts, refused, dns, throttled FROM op_minutes
		WHERE op_id=? AND minute=? AND version=?`,
		k.op, k.minute, k.version).Scan(&count, &errs, &sum, &mx, &bs, &cs, &errSum, &to, &rf, &dns, &th)
	if err != nil && err != sql.ErrNoRows {
		return err
	}
	if err == nil {
		var ob []int64
		oc := map[string]int64{}
		json.Unmarshal([]byte(bs), &ob)
		json.Unmarshal([]byte(cs), &oc)
		for i := range ob {
			if i < len(a.buckets) {
				a.buckets[i] += ob[i]
			}
		}
		for c, n := range oc {
			a.codes[c] += n
		}
		a.count += count
		a.errors += errs
		a.sum += sum
		a.errSum += errSum
		a.timeouts += to
		a.refused += rf
		a.dns += dns
		a.throttled += th
		a.max = math.Max(a.max, mx)
	}
	b, _ := json.Marshal(a.buckets)
	c, _ := json.Marshal(a.codes)
	_, err = tx.Exec(`INSERT OR REPLACE INTO op_minutes(op_id, minute, version, count, errors, sum_ms, max_ms, buckets, codes,
		err_sum_ms, timeouts, refused, dns, throttled) VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?)`,
		k.op, k.minute, k.version, a.count, a.errors, a.sum, a.max, string(b), string(c), a.errSum, a.timeouts, a.refused, a.dns, a.throttled)
	return err
}

func boolInt(b bool) int {
	if b {
		return 1
	}
	return 0
}

// Run consumes src until ctx ends, flushing every interval and on exit.
func (w *Writer) Run(ctx context.Context, src Source, interval time.Duration) {
	batches := make(chan *telemetry.Batch)
	go func() {
		defer close(batches)
		for {
			b, ok := src.Next(ctx)
			if !ok {
				return
			}
			select {
			case batches <- b:
			case <-ctx.Done():
				return
			}
		}
	}()
	t := time.NewTicker(interval)
	defer t.Stop()
	for {
		select {
		case b, ok := <-batches:
			if !ok {
				_ = w.FlushAll()
				return
			}
			if err := w.Add(b); err != nil {
				w.count(func(s *WriterStats) { s.FlushErrors++; s.LastError = err.Error() })
			}
		case <-t.C:
			_ = w.Flush()
		}
	}
}

// SeriesName is how an attributed metric series is stored and shown:
// the metric name followed by its series attributes in key order, as in
// rabbitmq.message.current{state=unacknowledged}. Characters that would make
// it ambiguous are replaced. A metric with no attributes keeps its bare name,
// so its stored series are unchanged.
func SeriesName(name string, attrs map[string]string) string {
	if len(attrs) == 0 {
		return name
	}
	keys := make([]string, 0, len(attrs))
	for k := range attrs {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	var b strings.Builder
	b.WriteString(name)
	b.WriteByte('{')
	for i, k := range keys {
		if i > 0 {
			b.WriteByte(',')
		}
		b.WriteString(seriesEscape.Replace(k))
		b.WriteByte('=')
		b.WriteString(seriesEscape.Replace(attrs[k]))
	}
	b.WriteByte('}')
	return b.String()
}

var seriesEscape = strings.NewReplacer("{", "_", "}", "_", ",", "_", "=", "_")

// ParseSeries splits a stored metric series name into the metric name and
// its series attributes (nil when it has none).
func ParseSeries(series string) (name string, attrs map[string]string) {
	i := strings.IndexByte(series, '{')
	if i <= 0 || !strings.HasSuffix(series, "}") {
		return series, nil
	}
	attrs = map[string]string{}
	for _, kv := range strings.Split(series[i+1:len(series)-1], ",") {
		k, v, ok := strings.Cut(kv, "=")
		if !ok {
			return series, nil
		}
		attrs[k] = v
	}
	return series[:i], attrs
}

func truncate(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n]
}

// Hash is a short stable id for display.
func Hash(s string) string {
	h := sha256.Sum256([]byte(s))
	return hex.EncodeToString(h[:4])
}
