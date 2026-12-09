// Copyright 2026 Tomosu AI Inc and the Tomosu contributors
// SPDX-License-Identifier: AGPL-3.0-only
// Additional terms under AGPL section 7 apply: see ADDITIONAL-TERMS.md.

// Package ingest receives OTLP traces, metrics and logs over HTTP (4318) and
// gRPC (4317).
//
// The engine receives a copy of telemetry and must never slow down or break
// the collector or the backends it also feeds. So the hot path only decodes
// and hands the batch to a bounded queue: when the queue is full the batch is
// dropped and counted, never waited on, and the sender always gets a quick
// success. Error and slow data travels in its own queue and is shed last.
// Load modes (normal, reduced, protective) shed more as pressure rises.
package ingest

import (
	"context"
	"crypto/subtle"
	"hash/fnv"
	"math"
	"net"
	"net/http"
	"runtime/debug"
	"runtime/metrics"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/tomosuai/tomosu/engine/telemetry"
)

// Mode is the receiver's load mode.
type Mode int32

const (
	Normal     Mode = iota // everything accepted
	Reduced                // ordinary spans and logs sampled 1 in 4; errors and slow data kept
	Protective             // only errors, slow spans and warnings accepted
)

func (m Mode) String() string {
	return [...]string{"normal", "reduced", "protective"}[m]
}

// Config configures a Receiver.
type Config struct {
	// MaxBodyBytes caps one export request (after decompression).
	MaxBodyBytes int64
	// QueueBatches bounds the ordinary queue; PriorityBatches the error/slow queue.
	QueueBatches, PriorityBatches int
	// Token, if set, must be sent as "Authorization: Bearer <token>".
	Token string
	// SourceItemsPerSec limits ordinary items accepted per source (0 = no limit).
	SourceItemsPerSec float64
	// MemoryHighWater is the fraction of the Go memory limit at which the
	// receiver turns protective.
	MemoryHighWater float64
	// MaxConcurrent caps export requests read at once. Past it a request is
	// answered "unavailable, retry" at once (HTTP 503, gRPC UNAVAILABLE), so
	// slow or stuck senders cannot hold every handler (review C4) and a
	// healthy collector is never kept waiting.
	MaxConcurrent int
}

// DefaultConfig returns safe defaults.
func DefaultConfig() Config {
	return Config{MaxBodyBytes: 16 << 20, QueueBatches: 2048, PriorityBatches: 512, MemoryHighWater: 0.85, MaxConcurrent: 256}
}

// Stats are counters since start.
type Stats struct {
	Requests      uint64            `json:"requests"`
	Spans         uint64            `json:"spans"`
	Logs          uint64            `json:"logs"`
	Points        uint64            `json:"points"`
	Accepted      uint64            `json:"accepted_items"`
	Dropped       map[string]uint64 `json:"dropped_items"`
	Rejected      map[string]uint64 `json:"rejected_requests"`
	Mode          string            `json:"mode"`
	QueueFill     float64           `json:"queue_fill"`
	PriorityFill  float64           `json:"priority_queue_fill"`
	LastReceived  time.Time         `json:"last_received,omitempty"`
	MemoryPressed bool              `json:"memory_pressure"`
	// Paused is set while run.ingest is paused: data is received and
	// dropped (DropPaused), the sender still gets a quick success.
	Paused bool `json:"paused,omitempty"`
}

// Drop and reject reasons.
const (
	DropQueueFull   = "queue_full"
	DropPrioFull    = "priority_queue_full"
	DropReduced     = "reduced_mode_sampling"
	DropProtective  = "protective_mode"
	DropRateLimited = "source_rate_limit"
	DropPaused      = "paused"
	RejectDecode    = "decode_error"
	RejectTooLarge  = "too_large"
	RejectAuth      = "unauthorized"
	RejectEncoding  = "unsupported_encoding"
	RejectBusy      = "too_many_concurrent_requests"
)

// Receiver accepts OTLP and queues batches for the reducer.
type Receiver struct {
	cfg            Config
	normal, prio   chan *telemetry.Batch
	requests       atomic.Uint64
	spans, logs    atomic.Uint64
	points, accept atomic.Uint64
	lastNano       atomic.Int64
	memPressure    atomic.Bool
	paused         atomic.Bool
	mu             sync.Mutex
	dropped        map[string]uint64
	rejected       map[string]uint64
	buckets        map[string]*bucket
	inflight       chan struct{} // one slot per request being read
}

// enter takes a request slot without waiting; leave gives it back.
func (r *Receiver) enter() bool {
	select {
	case r.inflight <- struct{}{}:
		return true
	default:
		r.reject(RejectBusy)
		return false
	}
}

func (r *Receiver) leave() { <-r.inflight }

// New returns a Receiver.
func New(cfg Config) *Receiver {
	d := DefaultConfig()
	if cfg.MaxBodyBytes <= 0 {
		cfg.MaxBodyBytes = d.MaxBodyBytes
	}
	if cfg.QueueBatches <= 0 {
		cfg.QueueBatches = d.QueueBatches
	}
	if cfg.PriorityBatches <= 0 {
		cfg.PriorityBatches = d.PriorityBatches
	}
	if cfg.MemoryHighWater <= 0 {
		cfg.MemoryHighWater = d.MemoryHighWater
	}
	if cfg.MaxConcurrent <= 0 {
		cfg.MaxConcurrent = d.MaxConcurrent
	}
	return &Receiver{cfg: cfg, normal: make(chan *telemetry.Batch, cfg.QueueBatches), prio: make(chan *telemetry.Batch, cfg.PriorityBatches),
		dropped: map[string]uint64{}, rejected: map[string]uint64{}, buckets: map[string]*bucket{}, inflight: make(chan struct{}, cfg.MaxConcurrent)}
}

// Mode returns the current load mode.
func (r *Receiver) Mode() Mode {
	if r.memPressure.Load() {
		return Protective
	}
	fill := float64(len(r.normal)) / float64(cap(r.normal))
	switch {
	case fill >= 0.85:
		return Protective
	case fill >= 0.5:
		return Reduced
	}
	return Normal
}

// WatchMemory updates memory pressure every interval until ctx ends, using
// the Go memory limit (GOMEMLIMIT or debug.SetMemoryLimit).
func (r *Receiver) WatchMemory(ctx context.Context, interval time.Duration) {
	sample := []metrics.Sample{{Name: "/memory/classes/heap/objects:bytes"}}
	t := time.NewTicker(interval)
	defer t.Stop()
	for {
		limit := debug.SetMemoryLimit(-1)
		if limit > 0 && limit < math.MaxInt64 {
			metrics.Read(sample)
			used := float64(sample[0].Value.Uint64())
			r.memPressure.Store(used >= r.cfg.MemoryHighWater*float64(limit))
		}
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

func (r *Receiver) drop(reason string, n int) {
	if n == 0 {
		return
	}
	r.mu.Lock()
	r.dropped[reason] += uint64(n)
	r.mu.Unlock()
}

func (r *Receiver) reject(reason string) {
	r.mu.Lock()
	r.rejected[reason]++
	r.mu.Unlock()
}

// SetPaused pauses or resumes taking data in (run.ingest). While paused every
// batch is dropped and counted as it arrives; senders are never slowed or
// refused, so a collector's queue does not fill up.
func (r *Receiver) SetPaused(p bool) { r.paused.Store(p) }

// Paused reports whether taking data in is paused.
func (r *Receiver) Paused() bool { return r.paused.Load() }

// Offer queues a decoded batch without ever blocking.
func (r *Receiver) Offer(b *telemetry.Batch) {
	r.spans.Add(uint64(len(b.Spans)))
	r.logs.Add(uint64(len(b.Logs)))
	r.points.Add(uint64(len(b.Points)))
	r.lastNano.Store(time.Now().UnixNano())
	if r.paused.Load() {
		r.drop(DropPaused, b.Size())
		return
	}
	prio, normal := b.Split()

	if prio.Size() > 0 {
		select {
		case r.prio <- prio:
			r.accept.Add(uint64(prio.Size()))
		default:
			r.drop(DropPrioFull, prio.Size())
		}
	}
	if normal.Size() == 0 {
		return
	}
	switch r.Mode() {
	case Protective:
		r.drop(DropProtective, len(normal.Spans)+len(normal.Logs))
		normal.Spans, normal.Logs = nil, nil
	case Reduced:
		before := len(normal.Spans) + len(normal.Logs)
		normal.Spans = sampleSpans(normal.Spans, 4)
		normal.Logs = sampleLogs(normal.Logs, 4)
		r.drop(DropReduced, before-len(normal.Spans)-len(normal.Logs))
	}
	if over := r.overBudget(b.Source, normal.Size()); over > 0 {
		r.drop(DropRateLimited, normal.Size())
		return
	}
	if normal.Size() == 0 {
		return
	}
	select {
	case r.normal <- normal:
		r.accept.Add(uint64(normal.Size()))
	default:
		r.drop(DropQueueFull, normal.Size())
	}
}

// keepTrace samples whole traces: every service keeps or drops the same
// trace, so kept traces stay complete across services.
func keepTrace(traceID string, n uint32) bool {
	h := fnv.New32a()
	h.Write([]byte(traceID))
	return h.Sum32()%n == 0
}

func sampleSpans(s []telemetry.Span, n uint32) []telemetry.Span {
	out := s[:0]
	for _, x := range s {
		if keepTrace(x.TraceID, n) {
			out = append(out, x)
		}
	}
	return out
}

func sampleLogs(l []telemetry.Log, n uint32) []telemetry.Log {
	out := l[:0]
	for i, x := range l {
		if (x.TraceID != "" && keepTrace(x.TraceID, n)) || (x.TraceID == "" && uint32(i)%n == 0) {
			out = append(out, x)
		}
	}
	return out
}

// bucket is a token bucket per source.
type bucket struct {
	tokens float64
	last   time.Time
}

func (r *Receiver) overBudget(source string, n int) int {
	if r.cfg.SourceItemsPerSec <= 0 {
		return 0
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	now := time.Now()
	b := r.buckets[source]
	burst := r.cfg.SourceItemsPerSec * 2
	if b == nil {
		b = &bucket{tokens: burst, last: now}
		r.buckets[source] = b
	}
	b.tokens = math.Min(burst, b.tokens+now.Sub(b.last).Seconds()*r.cfg.SourceItemsPerSec)
	b.last = now
	if b.tokens < float64(n) {
		return n
	}
	b.tokens -= float64(n)
	return 0
}

// Next returns the next batch, preferring error and slow data.
func (r *Receiver) Next(ctx context.Context) (*telemetry.Batch, bool) {
	select {
	case b := <-r.prio:
		return b, true
	default:
	}
	select {
	case b := <-r.prio:
		return b, true
	case b := <-r.normal:
		return b, true
	case <-ctx.Done():
		return nil, false
	}
}

// Stats returns a snapshot of the counters.
func (r *Receiver) Stats() Stats {
	r.mu.Lock()
	d, rj := make(map[string]uint64, len(r.dropped)), make(map[string]uint64, len(r.rejected))
	for k, v := range r.dropped {
		d[k] = v
	}
	for k, v := range r.rejected {
		rj[k] = v
	}
	r.mu.Unlock()
	s := Stats{Requests: r.requests.Load(), Spans: r.spans.Load(), Logs: r.logs.Load(), Points: r.points.Load(),
		Accepted: r.accept.Load(), Dropped: d, Rejected: rj, Mode: r.Mode().String(),
		QueueFill: float64(len(r.normal)) / float64(cap(r.normal)), PriorityFill: float64(len(r.prio)) / float64(cap(r.prio)),
		MemoryPressed: r.memPressure.Load(), Paused: r.paused.Load()}
	if n := r.lastNano.Load(); n > 0 {
		s.LastReceived = time.Unix(0, n).UTC()
	}
	return s
}

func (r *Receiver) authorized(req *http.Request) bool {
	if r.cfg.Token == "" {
		return true
	}
	got := strings.TrimPrefix(req.Header.Get("Authorization"), "Bearer ")
	return subtle.ConstantTimeCompare([]byte(got), []byte(r.cfg.Token)) == 1
}

// source identifies the sender for per-source limits: the token holder, or
// the remote host.
func source(req *http.Request) string {
	if s := req.Header.Get("X-Source"); s != "" {
		return "header:" + s
	}
	host, _, err := net.SplitHostPort(req.RemoteAddr)
	if err != nil {
		return req.RemoteAddr
	}
	return host
}
