// Copyright 2026 Tomosu AI Inc and the Tomosu contributors
// SPDX-License-Identifier: AGPL-3.0-only
// Additional terms under AGPL section 7 apply: see ADDITIONAL-TERMS.md.

// Package cloudlink keeps count of the engine's calls to Tomosu cloud, so the
// cloud can see the calls that never reached it, and names the header that
// tells the cloud which install a call comes from.
//
// Every HTTP attempt to the cloud (retries included) is recorded under a
// channel and an outcome: ok, or the reason it failed. Both come from closed
// lists; no error text, address, header, status message or body is ever kept.
// The counts go up with the learning signals (section cloud_link) and start
// again once an upload carrying them has been accepted.
package cloudlink

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"sync"
	"sync/atomic"
	"syscall"
	"time"
)

// HeaderInstallID is the header every request to Tomosu cloud carries: the
// same install id the learning signals carry. It is a label, not a credential.
const HeaderInstallID = "X-Install-Id"

// Channels: what a call to the cloud is for.
const (
	Signals  = "signals"   // learning signals
	PRI      = "pri"       // PRI measurements and scores
	ProRules = "pro_rules" // Pro rules
	LLM      = "llm"       // the Tomosu free account's model calls
	CIGate   = "ci_gate"   // the CI/CD check
	SignIn   = "sign_in"   // the sign-in code exchange
	Team     = "team"      // the team's secret
	Outcomes = "outcomes"  // fix outcomes and verdicts
)

// Reasons a call failed.
const (
	ReasonDNS          = "dns"
	ReasonConnect      = "connect"
	ReasonTimeout      = "timeout"
	ReasonTLS          = "tls"
	ReasonProxy        = "proxy"
	ReasonAuthRejected = "auth_rejected" // 401, 403
	ReasonRateLimited  = "rate_limited"  // 429
	ReasonBadRequest   = "bad_request"   // any other 4xx
	ReasonServerError  = "server_error"  // 5xx
	ReasonOther        = "other"
)

var (
	channels = set(Signals, PRI, ProRules, LLM, CIGate, SignIn, Team, Outcomes)
	reasons  = set(ReasonDNS, ReasonConnect, ReasonTimeout, ReasonTLS, ReasonProxy, ReasonAuthRejected,
		ReasonRateLimited, ReasonBadRequest, ReasonServerError, ReasonOther)
)

func set(ws ...string) map[string]bool {
	m := map[string]bool{}
	for _, w := range ws {
		m[w] = true
	}
	return m
}

// IsChannel and IsReason say a word is on its closed list.
func IsChannel(s string) bool { return channels[s] }
func IsReason(s string) bool  { return reasons[s] }

// ErrProxy is a proxy that answered the engine's CONNECT with anything but 200.
var ErrProxy = errors.New("the proxy refused the connection")

// Outcome classifies one attempt: "" when the cloud answered 2xx, else the
// reason. err is the error of the attempt (nil when an answer came back);
// status is the answer's HTTP status (0 when none came back).
func Outcome(err error, status int) string {
	if err == nil && status != 0 {
		return StatusReason(status)
	}
	if err == nil {
		return ReasonOther
	}
	return Reason(err)
}

// StatusReason is the reason for an HTTP status, or "" for 2xx.
func StatusReason(status int) string {
	switch {
	case status >= 200 && status < 300:
		return ""
	case status == http.StatusUnauthorized || status == http.StatusForbidden:
		return ReasonAuthRejected
	case status == http.StatusTooManyRequests:
		return ReasonRateLimited
	case status >= 400 && status < 500:
		return ReasonBadRequest
	case status >= 500 && status < 600:
		return ReasonServerError
	}
	return ReasonOther
}

// Reason classifies an error that kept a request from getting an answer,
// from the Go error types only (never its text).
func Reason(err error) string {
	if err == nil {
		return ""
	}
	if errors.Is(err, ErrProxy) {
		return ReasonProxy
	}
	var op *net.OpError
	if errors.As(err, &op) && op.Op == "proxyconnect" {
		return ReasonProxy
	}
	var dns *net.DNSError
	if errors.As(err, &dns) {
		return ReasonDNS
	}
	if isTLS(err) {
		return ReasonTLS
	}
	if errors.Is(err, context.DeadlineExceeded) || errors.Is(err, syscall.ETIMEDOUT) {
		return ReasonTimeout
	}
	var ne net.Error
	if errors.As(err, &ne) && ne.Timeout() {
		return ReasonTimeout
	}
	for _, e := range []error{syscall.ECONNREFUSED, syscall.ECONNRESET, syscall.ECONNABORTED, syscall.EHOSTUNREACH,
		syscall.ENETUNREACH, syscall.EPIPE, io.EOF, io.ErrUnexpectedEOF} {
		if errors.Is(err, e) {
			return ReasonConnect
		}
	}
	if op != nil && op.Op == "dial" {
		return ReasonConnect
	}
	return ReasonOther
}

func isTLS(err error) bool {
	var (
		unknownCA  x509.UnknownAuthorityError
		invalid    x509.CertificateInvalidError
		hostname   x509.HostnameError
		system     x509.SystemRootsError
		verify     *tls.CertificateVerificationError
		header     tls.RecordHeaderError
		alert      tls.AlertError
		echRejectd *tls.ECHRejectionError
	)
	return errors.As(err, &unknownCA) || errors.As(err, &invalid) || errors.As(err, &hostname) || errors.As(err, &system) ||
		errors.As(err, &verify) || errors.As(err, &header) || errors.As(err, &alert) || errors.As(err, &echRejectd)
}

// Minute is a time sent to the minute, in UTC (RFC 3339).
type Minute time.Time

// MarshalJSON writes the time to the minute, in UTC.
func (m Minute) MarshalJSON() ([]byte, error) {
	return json.Marshal(time.Time(m).UTC().Truncate(time.Minute).Format(time.RFC3339))
}

// UnmarshalJSON reads what MarshalJSON writes.
func (m *Minute) UnmarshalJSON(b []byte) error {
	var s string
	if err := json.Unmarshal(b, &s); err != nil {
		return err
	}
	t, err := time.Parse(time.RFC3339, s)
	if err != nil {
		return err
	}
	*m = Minute(t.UTC().Truncate(time.Minute))
	return nil
}

func minute(t time.Time) *Minute {
	if t.IsZero() {
		return nil
	}
	m := Minute(t)
	return &m
}

// Report is the section cloud_link of the learning signals: the attempts per
// channel since Since.
type Report struct {
	Since    Minute                    `json:"since"`
	Channels map[string]*ChannelReport `json:"channels"`
	// taken is when the report was made, to the nanosecond: Consume keeps
	// what happened after it.
	taken time.Time
}

// ChannelReport is one channel's attempts. Failed counts attempts by Reasons;
// LastReason goes with LastFailure.
type ChannelReport struct {
	Attempts    int            `json:"attempts"`
	OK          int            `json:"ok"`
	Failed      int            `json:"failed"`
	Reasons     map[string]int `json:"reasons,omitempty"`
	LastOK      *Minute        `json:"last_ok,omitempty"`
	LastFailure *Minute        `json:"last_failure,omitempty"`
	LastReason  string         `json:"last_reason,omitempty"`
}

// Clean is a copy holding only closed-list channels and reasons and
// non-negative counts, or nil when no attempt is left.
func (r *Report) Clean() *Report {
	if r == nil {
		return nil
	}
	out := &Report{Since: r.Since, Channels: map[string]*ChannelReport{}, taken: r.taken}
	for name, c := range r.Channels {
		if !channels[name] || c == nil || c.Attempts <= 0 || c.OK < 0 || c.Failed < 0 {
			continue
		}
		cc := &ChannelReport{Attempts: c.Attempts, OK: c.OK, Failed: c.Failed}
		for k, n := range c.Reasons {
			if n <= 0 {
				continue
			}
			if !reasons[k] {
				k = ReasonOther
			}
			if cc.Reasons == nil {
				cc.Reasons = map[string]int{}
			}
			cc.Reasons[k] += n
		}
		if c.LastOK != nil {
			m := *c.LastOK
			cc.LastOK = &m
		}
		if c.LastFailure != nil {
			m := *c.LastFailure
			cc.LastFailure = &m
			cc.LastReason = c.LastReason
			if !reasons[cc.LastReason] {
				cc.LastReason = ReasonOther
			}
		}
		out.Channels[name] = cc
	}
	if len(out.Channels) == 0 {
		return nil
	}
	return out
}

type counts struct {
	attempts, ok, failed int
	reasons              map[string]int
	lastOK, lastFailure  time.Time
	lastReason           string
}

// Recorder counts attempts. It is safe for concurrent use.
type Recorder struct {
	mu    sync.Mutex
	since time.Time
	ch    map[string]*counts
	now   func() time.Time
}

// NewRecorder starts counting now.
func NewRecorder() *Recorder {
	return &Recorder{since: time.Now(), ch: map[string]*counts{}, now: time.Now}
}

// Record counts one attempt on channel: err and status as for Outcome. A
// channel that is not on the closed list is not counted.
func (r *Recorder) Record(channel string, err error, status int) {
	if !channels[channel] {
		return
	}
	reason := Outcome(err, status)
	r.mu.Lock()
	defer r.mu.Unlock()
	now := r.now()
	c := r.ch[channel]
	if c == nil {
		c = &counts{}
		r.ch[channel] = c
	}
	c.attempts++
	if reason == "" {
		c.ok++
		c.lastOK = now
		return
	}
	c.failed++
	if c.reasons == nil {
		c.reasons = map[string]int{}
	}
	c.reasons[reason]++
	c.lastFailure, c.lastReason = now, reason
}

// Snapshot is the report of everything counted so far, or nil when there
// was no attempt. It changes nothing.
func (r *Recorder) Snapshot() *Report {
	r.mu.Lock()
	defer r.mu.Unlock()
	if len(r.ch) == 0 {
		return nil
	}
	rep := &Report{Since: Minute(r.since), Channels: map[string]*ChannelReport{}, taken: r.now()}
	for name, c := range r.ch {
		cr := &ChannelReport{Attempts: c.attempts, OK: c.ok, Failed: c.failed, LastOK: minute(c.lastOK), LastFailure: minute(c.lastFailure)}
		if len(c.reasons) > 0 {
			cr.Reasons = map[string]int{}
			for k, n := range c.reasons {
				cr.Reasons[k] = n
			}
		}
		if !c.lastFailure.IsZero() {
			cr.LastReason = c.lastReason
		}
		rep.Channels[name] = cr
	}
	return rep
}

// Consume takes what a report carried out of the counts, once an upload
// holding it was accepted: the next report starts when this one was made and
// keeps every attempt after it (the upload's own attempts among them).
func (r *Recorder) Consume(rep *Report) {
	if rep == nil || rep.taken.IsZero() {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	for name, sent := range rep.Channels {
		c := r.ch[name]
		if c == nil || sent == nil {
			continue
		}
		c.attempts -= sent.Attempts
		c.ok -= sent.OK
		c.failed -= sent.Failed
		for k, n := range sent.Reasons {
			if c.reasons[k] -= n; c.reasons[k] <= 0 {
				delete(c.reasons, k)
			}
		}
		if c.attempts <= 0 {
			delete(r.ch, name)
			continue
		}
		c.ok, c.failed = max(c.ok, 0), max(c.failed, 0)
		if !c.lastOK.After(rep.taken) {
			c.lastOK = time.Time{}
		}
		if !c.lastFailure.After(rep.taken) {
			c.lastFailure, c.lastReason = time.Time{}, ""
		}
	}
	if rep.taken.After(r.since) {
		r.since = rep.taken
	}
}

// current is the engine's recorder.
var current atomic.Pointer[Recorder]

func init() { current.Store(NewRecorder()) }

// Use makes r the engine's recorder and returns the one it replaces (for
// tests).
func Use(r *Recorder) (previous *Recorder) { return current.Swap(r) }

// Record counts one attempt with the engine's recorder.
func Record(channel string, err error, status int) { current.Load().Record(channel, err, status) }

// Snapshot is the engine's report so far (nil when there was no attempt).
func Snapshot() *Report { return current.Load().Snapshot() }

// Consume takes an accepted report out of the engine's counts.
func Consume(rep *Report) { current.Load().Consume(rep) }

// Transport marks and counts the round trips to Tomosu cloud of an HTTP
// client that is not the cloud client (the Tomosu free account's model calls
// and the CI/CD check). Only requests to Host are marked and counted, so a
// redirect elsewhere never carries the install id.
type Transport struct {
	Base      http.RoundTripper // nil: http.DefaultTransport
	Channel   string
	Host      string
	InstallID string    // "" sends no header
	Recorder  *Recorder // nil: the engine's recorder
}

// RoundTrip implements http.RoundTripper.
func (t *Transport) RoundTrip(req *http.Request) (*http.Response, error) {
	base := t.Base
	if base == nil {
		base = http.DefaultTransport
	}
	if req.URL == nil || req.URL.Host != t.Host {
		return base.RoundTrip(req)
	}
	if t.InstallID != "" {
		req = req.Clone(req.Context())
		req.Header.Set(HeaderInstallID, t.InstallID)
	}
	resp, err := base.RoundTrip(req)
	rec := t.Recorder
	if rec == nil {
		rec = current.Load()
	}
	status, cause := 0, err
	if resp != nil {
		status = resp.StatusCode
	}
	if err != nil && req.Context().Err() != nil {
		cause = req.Context().Err()
	}
	rec.Record(t.Channel, cause, status)
	return resp, err
}
