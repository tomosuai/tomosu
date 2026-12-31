// Copyright 2026 Tomosu AI Inc and the Tomosu contributors
// SPDX-License-Identifier: AGPL-3.0-only
// Additional terms under AGPL section 7 apply: see ADDITIONAL-TERMS.md.

package cloudclient

import (
	"context"
	"encoding/pem"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/tomosuai/tomosu/engine/cloudlink"
	"github.com/tomosuai/tomosu/engine/prorules"
)

// freshRecorder gives the test its own link counts.
func freshRecorder(t *testing.T) *cloudlink.Recorder {
	t.Helper()
	r := cloudlink.NewRecorder()
	old := cloudlink.Use(r)
	t.Cleanup(func() { cloudlink.Use(old) })
	return r
}

// Every request to the cloud, on every route, says which install it comes
// from: the install_id of the learning signals.
func TestEveryRequestCarriesTheInstallID(t *testing.T) {
	freshRecorder(t)
	var mu sync.Mutex
	seen := map[string]string{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		seen[r.URL.Path] = r.Header.Get(cloudlink.HeaderInstallID)
		mu.Unlock()
		switch r.URL.Path {
		case "/api/v1/auth/engine/exchange":
			_, _ = w.Write([]byte(`{"token":"engine-token-abc","expires_at":"2099-01-01T00:00:00Z","user":{"email":"dev@example.com","plan":"pro"}}`))
		case "/api/v1/team":
			_, _ = w.Write([]byte(`{"team_salt":"MDEyMzQ1Njc4OWFiY2RlZjAxMjM0NTY3"}`))
		case "/api/v1/rules/pro":
			_, _ = w.Write([]byte(`{"status":"current"}`))
		default:
			_, _ = w.Write([]byte(`{}`))
		}
	}))
	defer srv.Close()
	l, st := newLink(t, srv, Options{})
	id, err := st.Identity()
	if err != nil {
		t.Fatal(err)
	}
	want, _ := SystemKey(id.InstallID)
	if l.InstallKey() != want || want == "" {
		t.Fatalf("install key %q, want the signals' install_id %q", l.InstallKey(), want)
	}

	ctx := context.Background()
	start, err := l.Start("github", "http://localhost/pri/callback")
	if err != nil {
		t.Fatal(err)
	}
	u, err := url.Parse(start)
	if err != nil {
		t.Fatal(err)
	}
	state := u.Query().Get("state")
	if err := l.Complete(ctx, state, "code"); err != nil {
		t.Fatal(err)
	}
	if _, err := l.TeamSalt(ctx); err != nil {
		t.Fatal(err)
	}
	if err := l.SendSignals(ctx, map[string]any{"payload_version": 2}, "test"); err != nil {
		t.Fatal(err)
	}
	if err := l.Sync(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := l.ProRules(ctx, prorules.Request{}); err != nil {
		t.Fatal(err)
	}
	if err := l.SendOutcomes(ctx, map[string]any{}, ""); err != nil {
		t.Fatal(err)
	}
	if err := l.FetchVerdicts(ctx, "c1", &map[string]any{}); err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{"/api/v1/auth/engine/exchange", "/api/v1/team", "/api/v1/signals", "/api/v1/pri/measurements",
		"/api/v1/pri/scores", "/api/v1/rules/pro", "/api/v1/outcomes", "/api/v1/verdicts"} {
		if got, ok := seen[p]; !ok || got != want {
			t.Errorf("%s: X-Install-Id %q (called %v), want %q", p, got, ok, want)
		}
	}
	// Each call was counted once, under its own channel.
	rep := cloudlink.Snapshot()
	for ch, n := range map[string]int{cloudlink.SignIn: 1, cloudlink.Team: 1, cloudlink.Signals: 1, cloudlink.PRI: 2,
		cloudlink.ProRules: 1, cloudlink.Outcomes: 2} {
		if c := rep.Channels[ch]; c == nil || c.Attempts != n || c.OK != n {
			t.Errorf("%s: %+v, want %d ok", ch, c, n)
		}
	}
}

// A client built without an install id sends no header rather than inventing one.
func TestNoInstallIDNoHeader(t *testing.T) {
	freshRecorder(t)
	got := "unset"
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got = r.Header.Get(cloudlink.HeaderInstallID)
		_, _ = w.Write([]byte(`{"scores":[]}`))
	}))
	defer srv.Close()
	c, err := NewClient(Options{URL: srv.URL})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := c.Scores(context.Background(), "t"); err != nil {
		t.Fatal(err)
	}
	if got != "" {
		t.Fatalf("header %q", got)
	}
}

// Every attempt is counted, retries included, with the reason it failed;
// calls that never reach the cloud are counted too.
func TestEveryAttemptIsCounted(t *testing.T) {
	rec := freshRecorder(t)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/v1/pri/scores":
			w.WriteHeader(http.StatusServiceUnavailable)
		case "/api/v1/auth/engine/exchange":
			w.WriteHeader(http.StatusUnauthorized)
		case "/api/v1/rules/pro":
			w.WriteHeader(http.StatusTooManyRequests)
		default:
			w.WriteHeader(http.StatusBadRequest)
		}
	}))
	defer srv.Close()
	c, err := NewClient(Options{URL: srv.URL, InstallID: "k1"})
	if err != nil {
		t.Fatal(err)
	}
	c.backoff = func(int) time.Duration { return time.Millisecond }
	ctx := context.Background()
	_, _ = c.Scores(ctx, "t")                                                               // 3 attempts, all 503
	_, _ = c.ExchangeAccount(ctx, "code", "v", "i")                                         // 1 attempt, 401
	_ = c.do(ctx, http.MethodPost, "/api/v1/rules/pro", "t", c.maxAttempts, nil, nil)       // 3 attempts, 429
	_ = c.do(ctx, http.MethodPost, "/api/v1/outcomes", "t", c.maxAttempts, struct{}{}, nil) // 1 attempt, 400

	// Nothing listens: the calls never reach the cloud.
	ln, _ := net.Listen("tcp", "127.0.0.1:0")
	addr := ln.Addr().String()
	ln.Close()
	down, err := NewClient(Options{URL: "http://" + addr}) // loopback: never through a proxy
	if err != nil {
		t.Fatal(err)
	}
	down.backoff = c.backoff
	_ = down.do(ctx, http.MethodPost, "/api/v1/signals", "", 2, struct{}{}, nil)

	rep := rec.Snapshot()
	check := func(ch string, attempts int, reason string) {
		t.Helper()
		c := rep.Channels[ch]
		if c == nil || c.Attempts != attempts || c.Failed != attempts || c.OK != 0 || c.Reasons[reason] != attempts ||
			c.LastReason != reason || c.LastFailure == nil || c.LastOK != nil {
			t.Errorf("%s: %+v, want %d × %s", ch, c, attempts, reason)
		}
	}
	check(cloudlink.PRI, 3, cloudlink.ReasonServerError)
	check(cloudlink.SignIn, 1, cloudlink.ReasonAuthRejected)
	check(cloudlink.ProRules, 3, cloudlink.ReasonRateLimited)
	check(cloudlink.Outcomes, 1, cloudlink.ReasonBadRequest)
	check(cloudlink.Signals, 2, cloudlink.ReasonConnect)
}

// A proxy that refuses the engine's CONNECT is told apart from the cloud.
func TestAProxyRefusalIsCountedAsProxy(t *testing.T) {
	rec := freshRecorder(t)
	proxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusProxyAuthRequired)
	}))
	defer proxy.Close()
	c, err := NewClient(Options{URL: "https://cloud.example.com", Proxy: proxy.URL, Timeout: 2 * time.Second})
	if err != nil {
		t.Fatal(err)
	}
	if err := c.do(context.Background(), http.MethodGet, "/api/v1/team", "t", 1, nil, nil); err == nil {
		t.Fatal("want an error")
	}
	if ch := rec.Snapshot().Channels[cloudlink.Team]; ch == nil || ch.Reasons[cloudlink.ReasonProxy] != 1 {
		t.Fatalf("proxy refusal: %+v", ch)
	}
}

func TestChannelOfEveryRoute(t *testing.T) {
	for path, want := range map[string]string{
		"/api/v1/signals": cloudlink.Signals, "/api/v1/pri/measurements": cloudlink.PRI, "/api/v1/pri/scores": cloudlink.PRI,
		"/api/v1/rules/pro": cloudlink.ProRules, "/api/v1/team": cloudlink.Team, "/api/v1/auth/engine/exchange": cloudlink.SignIn,
		"/api/v1/outcomes": cloudlink.Outcomes, "/api/v1/verdicts?since=abc": cloudlink.Outcomes, "/api/v1/llm/chat/completions": cloudlink.LLM,
		"/api/v1/llm/ci-gate": cloudlink.CIGate, "/api/v1/unknown": "",
	} {
		if got := channelFor(path); got != want {
			t.Errorf("%s: %q, want %q", path, got, want)
		}
	}
}

// A transport that cannot be built (an unreadable cloud.ca_file) is an
// error every time, not a direct connection, and a fix takes effect without
// a restart: the failure is not kept.
func TestTransportFailureIsNotKept(t *testing.T) {
	srv := httptest.NewTLSServer(http.NotFoundHandler())
	defer srv.Close()
	ca := filepath.Join(t.TempDir(), "ca.pem")
	l := New(Config{Options: Options{CAFile: ca}}, OpenStore(t.TempDir()), nil)
	for i := 0; i < 2; i++ {
		if tr, err := l.Transport(); err == nil || tr != nil {
			t.Fatalf("an unreadable cloud.ca_file gives a transport: %v %v", tr, err)
		}
	}
	b := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: srv.Certificate().Raw})
	if err := os.WriteFile(ca, b, 0o600); err != nil {
		t.Fatal(err)
	}
	tr, err := l.Transport()
	if err != nil || tr == nil {
		t.Fatalf("after the fix: %v", err)
	}
	if again, _ := l.Transport(); again != tr {
		t.Error("a working transport is built again on every call")
	}
}

// A badge names a repository, so its calls carry no install id: nothing may
// tie a public badge to a computer.
func TestBadgeCallsCarryNoInstallID(t *testing.T) {
	freshRecorder(t)
	var mu sync.Mutex
	seen := map[string]string{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		seen[r.URL.Path] = r.Header.Get(cloudlink.HeaderInstallID)
		mu.Unlock()
		_, _ = w.Write([]byte(`{}`))
	}))
	defer srv.Close()
	l, _ := newLink(t, srv, Options{})
	if l.InstallKey() == "" {
		t.Fatal("the test needs an install id to leave out")
	}
	c, err := l.BadgeClient()
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	_, _ = c.BadgeExchange(ctx, "code", "verifier")
	_, _ = c.BadgePublish(ctx, "pass", BadgePayload{})
	_ = c.BadgeUnpublish(ctx, "pass", "o/r")
	_, _ = c.BadgePreview(ctx, "oidc", BadgePreviewPayload{Repository: "o/r"})
	for _, p := range []string{"/api/v1/badge/pass", "/api/v1/badge/publish", "/api/v1/badge/unpublish", "/api/v1/badge/preview"} {
		v, ok := seen[p]
		if !ok || v != "" {
			t.Errorf("%s: called %v, install id %q", p, ok, v)
		}
	}
}
