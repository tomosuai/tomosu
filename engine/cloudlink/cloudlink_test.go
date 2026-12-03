// Copyright 2026 Tomosu AI Inc and the Tomosu contributors
// SPDX-License-Identifier: AGPL-3.0-only
// Additional terms under AGPL section 7 apply: see ADDITIONAL-TERMS.md.

package cloudlink

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"regexp"
	"strings"
	"syscall"
	"testing"
	"time"
)

type timeoutErr struct{}

func (timeoutErr) Error() string   { return "i/o timeout at acme.example.com" }
func (timeoutErr) Timeout() bool   { return true }
func (timeoutErr) Temporary() bool { return true }

func TestReasonOfEachFailure(t *testing.T) {
	wrap := func(err error) error {
		return &url.Error{Op: "Post", URL: "https://cloud.example.com/api/v1/signals", Err: err}
	}
	cases := []struct {
		name string
		err  error
		want string
	}{
		{"dns", wrap(&net.DNSError{Err: "no such host", Name: "cloud.example.com", IsNotFound: true}), ReasonDNS},
		{"dns in a dial", wrap(&net.OpError{Op: "dial", Net: "tcp", Err: &net.DNSError{Err: "server misbehaving", Name: "x"}}), ReasonDNS},
		{"refused", wrap(&net.OpError{Op: "dial", Net: "tcp", Err: os.NewSyscallError("connect", syscall.ECONNREFUSED)}), ReasonConnect},
		{"reset", wrap(&net.OpError{Op: "read", Net: "tcp", Err: os.NewSyscallError("read", syscall.ECONNRESET)}), ReasonConnect},
		{"unreachable", wrap(&net.OpError{Op: "dial", Net: "tcp", Err: os.NewSyscallError("connect", syscall.EHOSTUNREACH)}), ReasonConnect},
		{"closed early", wrap(io.EOF), ReasonConnect},
		{"other dial failure", wrap(&net.OpError{Op: "dial", Net: "tcp", Err: errors.New("acme")}), ReasonConnect},
		{"deadline", wrap(context.DeadlineExceeded), ReasonTimeout},
		{"net timeout", wrap(timeoutErr{}), ReasonTimeout},
		{"dial timeout", wrap(&net.OpError{Op: "dial", Net: "tcp", Err: timeoutErr{}}), ReasonTimeout},
		{"unknown authority", wrap(&tls.CertificateVerificationError{Err: x509.UnknownAuthorityError{}}), ReasonTLS},
		{"hostname", wrap(x509.HostnameError{Host: "acme"}), ReasonTLS},
		{"expired", wrap(x509.CertificateInvalidError{Reason: x509.Expired}), ReasonTLS},
		{"not tls", wrap(tls.RecordHeaderError{Msg: "first record does not look like a TLS handshake"}), ReasonTLS},
		{"alert", wrap(tls.AlertError(40)), ReasonTLS},
		{"proxy unreachable", wrap(&net.OpError{Op: "proxyconnect", Net: "tcp", Err: os.NewSyscallError("connect", syscall.ECONNREFUSED)}), ReasonProxy},
		{"proxy dns", wrap(&net.OpError{Op: "proxyconnect", Net: "tcp", Err: &net.DNSError{Err: "no such host", Name: "proxy"}}), ReasonProxy},
		{"proxy refused", wrap(fmt.Errorf("%w (407 Proxy Authentication Required)", ErrProxy)), ReasonProxy},
		{"cancelled", wrap(context.Canceled), ReasonOther},
		{"anything else", errors.New("acme"), ReasonOther},
	}
	for _, c := range cases {
		if got := Reason(c.err); got != c.want {
			t.Errorf("%s: %q, want %q", c.name, got, c.want)
		}
		if got := Outcome(c.err, 0); got != c.want {
			t.Errorf("%s: outcome %q, want %q", c.name, got, c.want)
		}
	}
	statuses := map[int]string{200: "", 201: "", 204: "", 401: ReasonAuthRejected, 403: ReasonAuthRejected, 429: ReasonRateLimited,
		400: ReasonBadRequest, 402: ReasonBadRequest, 404: ReasonBadRequest, 413: ReasonBadRequest, 500: ReasonServerError,
		502: ReasonServerError, 503: ReasonServerError, 302: ReasonOther, 101: ReasonOther}
	for st, want := range statuses {
		if got := Outcome(nil, st); got != want {
			t.Errorf("status %d: %q, want %q", st, got, want)
		}
	}
}

// Real failures, from the Go HTTP client itself.
func TestReasonOfRealFailures(t *testing.T) {
	direct := &http.Client{Transport: &http.Transport{}} // no proxy from the environment
	// Nothing listens: connect.
	l, _ := net.Listen("tcp", "127.0.0.1:0")
	addr := l.Addr().String()
	l.Close()
	_, err := direct.Get("http://" + addr + "/")
	if got := Reason(err); got != ReasonConnect {
		t.Errorf("refused: %q (%v)", got, err)
	}
	// A certificate the engine does not trust: tls.
	srv := httptest.NewTLSServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
	defer srv.Close()
	_, err = direct.Get(srv.URL)
	if got := Reason(err); got != ReasonTLS {
		t.Errorf("untrusted certificate: %q (%v)", got, err)
	}
	// Too slow: timeout, from the client's time box and from a context.
	slow := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { time.Sleep(300 * time.Millisecond) }))
	defer slow.Close()
	_, err = (&http.Client{Transport: &http.Transport{}, Timeout: 50 * time.Millisecond}).Get(slow.URL)
	if got := Reason(err); got != ReasonTimeout {
		t.Errorf("client timeout: %q (%v)", got, err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	req, _ := http.NewRequestWithContext(ctx, http.MethodGet, slow.URL, nil)
	_, err = direct.Do(req)
	if got := Reason(err); got != ReasonTimeout {
		t.Errorf("context deadline: %q (%v)", got, err)
	}
	// A proxy that cannot be reached: proxy.
	tr := &http.Transport{Proxy: http.ProxyURL(&url.URL{Scheme: "http", Host: addr})}
	_, err = (&http.Client{Transport: tr}).Get("https://cloud.example.com/")
	if got := Reason(err); got != ReasonProxy {
		t.Errorf("proxy unreachable: %q (%v)", got, err)
	}
}

func TestCountsAndTheWindow(t *testing.T) {
	r := NewRecorder()
	if r.Snapshot() != nil {
		t.Fatal("no attempt: no report")
	}
	now := time.Date(2026, 11, 27, 10, 0, 30, 0, time.UTC)
	r.since = now
	r.now = func() time.Time { return now }
	at := func(d time.Duration) { now = time.Date(2026, 11, 27, 10, 0, 30, 0, time.UTC).Add(d) }

	at(5 * time.Minute)
	r.Record(Signals, nil, 200)
	at(12 * time.Minute)
	r.Record(Signals, &url.Error{Op: "Post", URL: "https://x", Err: context.DeadlineExceeded}, 0)
	r.Record(Signals, nil, 503)
	at(59 * time.Minute)
	r.Record(Signals, nil, 204)
	r.Record(PRI, nil, 401)
	r.Record("acme", nil, 200) // not a channel: not counted

	rep := r.Snapshot()
	b, _ := json.Marshal(rep)
	want := `{"since":"2026-11-27T10:00:00Z","channels":{` +
		`"pri":{"attempts":1,"ok":0,"failed":1,"reasons":{"auth_rejected":1},"last_failure":"2026-11-27T10:59:00Z","last_reason":"auth_rejected"},` +
		`"signals":{"attempts":4,"ok":2,"failed":2,"reasons":{"server_error":1,"timeout":1},"last_ok":"2026-11-27T10:59:00Z","last_failure":"2026-11-27T10:12:00Z","last_reason":"server_error"}}}`
	if string(b) != want {
		t.Fatalf("report:\n%s\nwant\n%s", b, want)
	}

	// A snapshot changes nothing; a failed upload consumes nothing, so the
	// next report still holds everything.
	if b2, _ := json.Marshal(r.Snapshot()); string(b2) != want {
		t.Fatalf("a second snapshot differs:\n%s", b2)
	}

	// Calls made after the report was taken (the upload's own) stay for the
	// next one, which starts when this one was taken.
	at(60 * time.Minute)
	r.Record(Signals, nil, 202)
	r.Consume(rep)
	next := r.Snapshot()
	b, _ = json.Marshal(next)
	want = `{"since":"2026-11-27T10:59:00Z","channels":{"signals":{"attempts":1,"ok":1,"failed":0,"last_ok":"2026-11-27T11:00:00Z"}}}`
	if string(b) != want {
		t.Fatalf("after an accepted upload:\n%s\nwant\n%s", b, want)
	}
	r.Consume(next)
	if r.Snapshot() != nil {
		t.Fatal("everything was reported: no report")
	}
}

func TestCleanKeepsOnlyClosedLists(t *testing.T) {
	m := Minute(time.Now())
	r := (&Report{Since: m, Channels: map[string]*ChannelReport{
		"https://acme.example.com": {Attempts: 1, OK: 1},
		"signals": {Attempts: 2, Failed: 2, Reasons: map[string]int{"dial tcp 10.0.0.1: refused": 1, ReasonDNS: 1, "neg": -3},
			LastFailure: &m, LastReason: "jane@acme.com"},
		"pri": {Attempts: 0},
	}}).Clean()
	b, _ := json.Marshal(r)
	if strings.Contains(string(b), "acme") || strings.Contains(string(b), "refused") || strings.Contains(string(b), "neg") || strings.Contains(string(b), "pri") {
		t.Fatalf("clean: %s", b)
	}
	c := r.Channels[Signals]
	if c.Reasons[ReasonOther] != 1 || c.Reasons[ReasonDNS] != 1 || c.LastReason != ReasonOther {
		t.Fatalf("clean: %s", b)
	}
	if (&Report{}).Clean() != nil || (*Report)(nil).Clean() != nil {
		t.Fatal("an empty report cleans to nil")
	}
}

func TestTransportMarksAndCountsOnlyTheCloud(t *testing.T) {
	var got []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got = append(got, r.URL.Path+" "+r.Header.Get(HeaderInstallID))
		if r.URL.Path == "/limited" {
			w.WriteHeader(http.StatusTooManyRequests)
		}
	}))
	defer srv.Close()
	other := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got = append(got, "other "+r.Header.Get(HeaderInstallID))
	}))
	defer other.Close()
	u, _ := url.Parse(srv.URL)
	rec := NewRecorder()
	c := &http.Client{Transport: &Transport{Channel: LLM, Host: u.Host, InstallID: "abc123", Recorder: rec}}
	for _, p := range []string{srv.URL + "/ok", srv.URL + "/limited", other.URL + "/x"} {
		resp, err := c.Get(p)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
	}
	if strings.Join(got, "|") != "/ok abc123|/limited abc123|other " {
		t.Fatalf("requests: %q", got)
	}
	ch := rec.Snapshot().Channels[LLM]
	if ch.Attempts != 2 || ch.OK != 1 || ch.Failed != 1 || ch.Reasons[ReasonRateLimited] != 1 {
		t.Fatalf("counts: %+v", ch)
	}
	// No install id: no header.
	got = nil
	c = &http.Client{Transport: &Transport{Channel: LLM, Host: u.Host, Recorder: rec}}
	resp, err := c.Get(srv.URL + "/ok")
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if got[0] != "/ok " {
		t.Fatalf("without an id: %q", got)
	}
}

// Times are to the minute in UTC, and nothing else is a string.
func TestMinuteFormat(t *testing.T) {
	b, _ := json.Marshal(Minute(time.Date(2026, 11, 27, 12, 34, 56, 789, time.FixedZone("x", 3600))))
	if !regexp.MustCompile(`^"2026-11-27T11:34:00Z"$`).Match(b) {
		t.Fatalf("minute: %s", b)
	}
	var m Minute
	if err := json.Unmarshal(b, &m); err != nil || !time.Time(m).Equal(time.Date(2026, 11, 27, 11, 34, 0, 0, time.UTC)) {
		t.Fatalf("read back: %v %v", time.Time(m), err)
	}
}
