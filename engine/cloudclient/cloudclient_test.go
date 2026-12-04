// Copyright 2026 Tomosu AI Inc and the Tomosu contributors
// SPDX-License-Identifier: AGPL-3.0-only
// Additional terms under AGPL section 7 apply: see ADDITIONAL-TERMS.md.

package cloudclient

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/tomosuai/tomosu/engine/finding"
	"github.com/tomosuai/tomosu/engine/pri"
	"github.com/tomosuai/tomosu/engine/rules"
)

// fakeCloud behaves like the Tomosu cloud backend's engine routes: PKCE, one-time codes,
// a bearer token, and a strict measurements payload.
type fakeCloud struct {
	mu         sync.Mutex
	challenge  string
	codes      map[string]string // code -> challenge
	token      string
	posted     []byte
	scores     []Score
	postCalls  atomic.Int32
	authCalls  atomic.Int32 // every request that reached an authenticated route, accepted or not
	failFirstN int32        // answer 503 to the first N measurement posts
}

func newFakeCloud() *fakeCloud {
	return &fakeCloud{codes: map[string]string{}, token: "engine-token-abc"}
}

func (f *fakeCloud) handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("POST /api/v1/auth/engine/exchange", func(w http.ResponseWriter, r *http.Request) {
		var b struct{ Code, Verifier, InstallID string }
		var raw map[string]string
		_ = json.NewDecoder(r.Body).Decode(&raw)
		b.Code, b.Verifier, b.InstallID = raw["code"], raw["verifier"], raw["install_id"]
		f.mu.Lock()
		ch, ok := f.codes[b.Code]
		delete(f.codes, b.Code) // single use
		f.mu.Unlock()
		sum := sha256.Sum256([]byte(b.Verifier))
		if !ok || base64.RawURLEncoding.EncodeToString(sum[:]) != ch || b.InstallID == "" {
			w.WriteHeader(400)
			_, _ = w.Write([]byte(`{"message":"invalid_or_expired_code"}`))
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"token": f.token, "expires_at": time.Now().Add(30 * 24 * time.Hour).UTC().Format(time.RFC3339), "user": map[string]string{"email": "dev@example.com"}})
	})
	auth := func(h http.HandlerFunc) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) {
			f.authCalls.Add(1)
			if r.Header.Get("Authorization") != "Bearer "+f.token {
				w.WriteHeader(401)
				_, _ = w.Write([]byte(`{"message":"invalid_token"}`))
				return
			}
			h(w, r)
		}
	}
	mux.HandleFunc("POST /api/v1/pri/measurements", auth(func(w http.ResponseWriter, r *http.Request) {
		if f.postCalls.Add(1) <= f.failFirstN {
			w.WriteHeader(503)
			return
		}
		var body struct {
			Targets []pri.TargetPayload `json:"targets"`
		}
		raw, _ := io.ReadAll(r.Body)
		f.mu.Lock()
		f.posted = raw
		f.mu.Unlock()
		_ = json.Unmarshal(f.posted, &body)
		var out []Score
		for _, t := range body.Targets {
			out = append(out, Score{Handle: t.Handle, Kind: t.Kind, PRI: 71, Band: "Good", ActiveIndices: 3, PRIVersion: "engine-1", ComputedAt: time.Now(), History: []int{71}})
		}
		f.mu.Lock()
		f.scores = out
		f.mu.Unlock()
		_ = json.NewEncoder(w).Encode(map[string]any{"scores": out, "skipped": []string{}})
	}))
	mux.HandleFunc("GET /api/v1/pri/scores", auth(func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		defer f.mu.Unlock()
		_ = json.NewEncoder(w).Encode(map[string]any{"scores": f.scores})
	}))
	return mux
}

// browser plays the part of the person: it follows Start's address, "signs in" at the cloud
// and comes back with a code for the state the engine made.
func (f *fakeCloud) browser(t *testing.T, startURL string) (state, code string) {
	t.Helper()
	u, err := url.Parse(startURL)
	if err != nil || u.Path != "/api/v1/auth/engine/start" {
		t.Fatalf("start address %q", startURL)
	}
	q := u.Query()
	if q.Get("state") == "" || q.Get("challenge") == "" || q.Get("return") == "" || q.Get("provider") == "" {
		t.Fatalf("start address lacks parameters: %v", q)
	}
	if strings.Contains(startURL, "verifier") {
		t.Fatal("the PKCE verifier must never be in the start address")
	}
	code = "one-time-code-1"
	f.mu.Lock()
	f.codes[code] = q.Get("challenge")
	f.mu.Unlock()
	return q.Get("state"), code
}

type collector struct{ ms []pri.Measurement }

func (c collector) Collect(context.Context) (Collection, error) {
	return Collection{Measurements: c.ms, RulesVersion: "v1"}, nil
}

func sampleMeasurements() []pri.Measurement {
	chk := []*rules.Check{{ID: "01.timeout", Category: "01", Kind: rules.KindPreMerge, Status: rules.StatusActive, Weight: 0.9, Detect: &rules.Detect{Applies: "true"}},
		{ID: "02.logs", Category: "02", Kind: rules.KindPreMerge, Status: rules.StatusActive, Weight: 0.5, Detect: &rules.Detect{Applies: "true"}}}
	return []pri.Measurement{pri.Collect(pri.Input{Kind: pri.KindRepo, Name: "acme/payments-private", Scanned: true, Checks: chk, Files: 20,
		Findings: []finding.Finding{{CheckID: "01.timeout", Weight: 0.9, Origin: finding.OriginPreMerge, Location: finding.Location{File: "secret/checkout.py"}}}})}
}

func newLink(t *testing.T, srv *httptest.Server, opt Options) (*Link, *Store) {
	t.Helper()
	opt.URL = srv.URL
	if opt.Timeout == 0 {
		opt.Timeout = 2 * time.Second
	}
	st := OpenStore(t.TempDir())
	l := New(Config{Options: opt, SendPRI: true}, st, collector{sampleMeasurements()})
	l.newClient = func(o Options) (*Client, error) {
		c, err := NewClient(o)
		if c != nil {
			c.backoff = func(int) time.Duration { return time.Millisecond }
		}
		return c, err
	}
	return l, st
}

func TestSignUpThenSyncUnlocksScores(t *testing.T) {
	cloud := newFakeCloud()
	srv := httptest.NewServer(cloud.handler())
	defer srv.Close()
	l, st := newLink(t, srv, Options{})
	ctx := context.Background()

	if s := l.Status(); s.SignedIn || !s.Open {
		t.Fatalf("before sign-up: %+v", s)
	}
	if _, ok := l.ScoreFor(pri.KindRepo, "acme/payments-private"); ok {
		t.Fatal("a score before anyone signed up")
	}
	if cloud.postCalls.Load() != 0 {
		t.Fatal("nothing may be sent before sign-up")
	}

	start, err := l.Start("google", "http://127.0.0.1:7600/pri/callback")
	if err != nil {
		t.Fatal(err)
	}
	state, code := cloud.browser(t, start)

	if err := l.Complete(ctx, "wrong-state", code); err == nil {
		t.Fatal("a state that was not started here was accepted")
	}
	if err := l.Complete(ctx, state, code); err != nil {
		t.Fatal(err)
	}
	if err := l.Complete(ctx, state, code); err == nil {
		t.Fatal("a state must be single use")
	}
	if s := l.Status(); !s.SignedIn || s.Email != "dev@example.com" {
		t.Fatalf("after sign-up: %+v", s)
	}
	if b, ok, err := st.db.GetDoc("cloud/session"); err != nil || !ok || !strings.Contains(string(b), cloud.token) {
		t.Fatalf("session not stored: %v", err)
	} else if fi, _ := os.Stat(st.db.Path()); fi.Mode().Perm() != 0o600 {
		t.Errorf("state database mode %v", fi.Mode().Perm())
	}

	if err := l.Sync(ctx); err != nil {
		t.Fatal(err)
	}
	sc, ok := l.ScoreFor(pri.KindRepo, "acme/payments-private")
	if !ok || sc.PRI != 71 || sc.Band != "Good" {
		t.Fatalf("score %+v ok=%v", sc, ok)
	}
	if _, ok := l.ScoreFor(pri.KindRepo, "some/other-repo"); ok {
		t.Error("a score for a repository that was never measured")
	}
	// Nothing that names code or a repository reached the cloud.
	cloud.mu.Lock()
	posted := string(cloud.posted)
	cloud.mu.Unlock()
	for _, leak := range []string{"acme", "payments", "secret", "checkout", "01.timeout"} {
		if strings.Contains(posted, leak) {
			t.Errorf("the upload leaks %q: %s", leak, posted)
		}
	}
	if s := l.Status(); s.LastSync.IsZero() || s.LastError != "" || s.Scores != 1 {
		t.Errorf("status after sync: %+v", s)
	}

	// Signing out forgets everything.
	if err := l.SignOut(); err != nil {
		t.Fatal(err)
	}
	if _, ok := l.ScoreFor(pri.KindRepo, "acme/payments-private"); ok || l.Status().SignedIn {
		t.Error("still signed in after sign-out")
	}
}

func TestPreviewShowsExactlyWhatWouldBeSent(t *testing.T) {
	cloud := newFakeCloud()
	srv := httptest.NewServer(cloud.handler())
	defer srv.Close()
	l, _ := newLink(t, srv, Options{})
	p, err := l.Preview(context.Background())
	if err != nil || len(p.Targets) != 1 {
		t.Fatalf("%v %+v", err, p)
	}
	if cloud.postCalls.Load() != 0 {
		t.Error("a preview sent something")
	}
	b, _ := json.Marshal(p)
	if strings.Contains(string(b), "acme") {
		t.Errorf("preview shows a name: %s", b)
	}
}

func TestRetriesServerErrorsButNotAuth(t *testing.T) {
	cloud := newFakeCloud()
	cloud.failFirstN = 2
	srv := httptest.NewServer(cloud.handler())
	defer srv.Close()
	l, _ := newLink(t, srv, Options{})
	start, _ := l.Start("github", "http://127.0.0.1:7600/pri/callback")
	state, code := cloud.browser(t, start)
	if err := l.Complete(context.Background(), state, code); err != nil {
		t.Fatal(err)
	}
	if err := l.Sync(context.Background()); err != nil {
		t.Fatalf("two 503s then success should sync: %v", err)
	}
	if got := cloud.postCalls.Load(); got != 3 {
		t.Errorf("post attempts = %d, want 3", got)
	}

	// A revoked token: no retry, the sign-in is forgotten, and the reason is recorded.
	cloud.token = "rotated"
	cloud.authCalls.Store(0)
	err := l.Sync(context.Background())
	if !errors.Is(err, ErrAuth) {
		t.Fatalf("want ErrAuth, got %v", err)
	}
	if got := cloud.authCalls.Load(); got != 1 {
		t.Errorf("an auth failure was tried %d times, want exactly 1", got)
	}
	if s := l.Status(); s.SignedIn || !strings.Contains(s.LastError, "sign in again") {
		t.Errorf("after revoke: %+v", s)
	}
}

func TestTokenIsNeverSentToAnotherAddress(t *testing.T) {
	cloud := newFakeCloud()
	srv := httptest.NewServer(cloud.handler())
	defer srv.Close()
	l, st := newLink(t, srv, Options{})
	_ = st.SaveSession(Session{CloudURL: "https://somewhere-else.example.com", Token: "t", InstallID: "i", ExpiresAt: time.Now().Add(time.Hour)})
	if err := l.Sync(context.Background()); !errors.Is(err, ErrNotSignedIn) {
		t.Fatalf("a token issued elsewhere was used: %v", err)
	}
	if cloud.postCalls.Load() != 0 {
		t.Error("something was sent")
	}
}

func TestPlaceholderAndPlainHTTPAreRefused(t *testing.T) {
	if _, err := NewClient(Options{URL: "https://cloud.example.invalid"}); !errors.Is(err, ErrNotConfigured) {
		t.Errorf("placeholder: %v", err)
	}
	if _, err := NewClient(Options{URL: ""}); !errors.Is(err, ErrNotConfigured) {
		t.Errorf("empty: %v", err)
	}
	if _, err := NewClient(Options{URL: "http://cloud.example.com"}); err == nil {
		t.Error("plain http to a remote host was accepted")
	}
	for _, ok := range []string{"http://localhost:8001", "http://127.0.0.1:8001", "https://cloud.example.com"} {
		if _, err := NewClient(Options{URL: ok}); err != nil {
			t.Errorf("%s: %v", ok, err)
		}
	}
	l := New(Config{Options: Options{URL: "https://cloud.example.invalid"}}, OpenStore(t.TempDir()), nil)
	if l.Open() {
		t.Error("a placeholder address counts as open")
	}
	if _, err := l.Start("google", "http://127.0.0.1:7600/pri/callback"); !errors.Is(err, ErrNotConfigured) {
		t.Errorf("start with no cloud: %v", err)
	}
}

func TestRedirectsAreNotFollowed(t *testing.T) {
	var hit atomic.Int32
	other := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { hit.Add(1) }))
	defer other.Close()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, other.URL+"/steal", http.StatusFound)
	}))
	defer srv.Close()
	c, err := NewClient(Options{URL: srv.URL})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := c.Scores(context.Background(), "token"); !errors.Is(err, ErrServer) {
		t.Errorf("redirect: %v", err)
	}
	if hit.Load() != 0 {
		t.Error("a redirect carried the token to another host")
	}
}

func TestSlowCloudIsTimeBoxed(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { time.Sleep(2 * time.Second) }))
	defer srv.Close()
	c, err := NewClient(Options{URL: srv.URL, Timeout: 100 * time.Millisecond})
	if err != nil {
		t.Fatal(err)
	}
	c.maxAttempts = 1
	start := time.Now()
	_, err = c.Scores(context.Background(), "t")
	if !errors.Is(err, ErrNetwork) || time.Since(start) > time.Second {
		t.Errorf("err=%v after %v", err, time.Since(start))
	}
}

func TestProxyIsUsed(t *testing.T) {
	var seen atomic.Value
	proxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seen.Store(r.URL.String())
		_, _ = w.Write([]byte(`{"scores":[]}`))
	}))
	defer proxy.Close()
	// Nothing listens on the target: only the proxy can answer.
	c, err := NewClient(Options{URL: "http://localhost:9", Proxy: proxy.URL})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := c.Scores(context.Background(), "t"); err != nil {
		t.Fatal(err)
	}
	if got, _ := seen.Load().(string); !strings.Contains(got, "localhost:9/api/v1/pri/scores") {
		t.Errorf("the proxy saw %q", got)
	}
	if _, err := NewClient(Options{URL: "http://localhost:9", Proxy: "not a proxy"}); err == nil {
		t.Error("a bad proxy address was accepted")
	}
}

func TestPrivateCAFile(t *testing.T) {
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { _, _ = w.Write([]byte(`{"scores":[]}`)) }))
	defer srv.Close()

	without, err := NewClient(Options{URL: srv.URL})
	if err != nil {
		t.Fatal(err)
	}
	without.maxAttempts = 1
	if _, err := without.Scores(context.Background(), "t"); !errors.Is(err, ErrNetwork) {
		t.Errorf("a private CA was trusted without cloud.ca_file: %v", err)
	}

	caFile := filepath.Join(t.TempDir(), "ca.pem")
	_ = os.WriteFile(caFile, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: srv.Certificate().Raw}), 0o600)
	with, err := NewClient(Options{URL: srv.URL, CAFile: caFile})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := with.Scores(context.Background(), "t"); err != nil {
		t.Errorf("with cloud.ca_file: %v", err)
	}
	bad := filepath.Join(t.TempDir(), "bad.pem")
	_ = os.WriteFile(bad, []byte("not a certificate"), 0o600)
	if _, err := NewClient(Options{URL: srv.URL, CAFile: bad}); err == nil {
		t.Error("a file with no certificate was accepted")
	}
}

func TestIdentityIsStableAndPrivate(t *testing.T) {
	st := OpenStore(t.TempDir())
	a, err := st.Identity()
	if err != nil {
		t.Fatal(err)
	}
	b, _ := st.Identity()
	if a.InstallID != b.InstallID || string(a.Salt) != string(b.Salt) || len(a.Salt) < 16 {
		t.Error("identity changes between calls")
	}
	if fi, _ := os.Stat(st.db.Path()); fi.Mode().Perm() != 0o600 {
		t.Errorf("state database mode %v", fi.Mode().Perm())
	}
	if fi, _ := os.Stat(filepath.Dir(st.db.Path())); fi.Mode().Perm() != 0o700 {
		t.Errorf("folder mode %v", fi.Mode().Perm())
	}
}

func TestAnOlderCloudFolderIsImportedOnce(t *testing.T) {
	dir := t.TempDir()
	os.MkdirAll(filepath.Join(dir, "cloud"), 0o700)
	os.WriteFile(filepath.Join(dir, "cloud", "install.json"), []byte(`{"install_id":"abc","salt":"AAAAAAAAAAAAAAAAAAAAAA=="}`), 0o600)
	os.WriteFile(filepath.Join(dir, "cloud", "session.json"), []byte(`{"cloud_url":"https://c","token":"tok","email":"a@b"}`), 0o600)
	st := OpenStore(dir)
	id, err := st.Identity()
	if err != nil || id.InstallID != "abc" {
		t.Fatalf("%+v %v", id, err)
	}
	if se := st.Session(); se == nil || se.Token != "tok" {
		t.Fatalf("%+v", se)
	}
	if _, err := os.Stat(filepath.Join(dir, "cloud", "session.json.migrated")); err != nil {
		t.Fatal("the old file must be kept as .migrated")
	}
	if err := st.ClearSession(); err != nil || st.Session() != nil {
		t.Fatal("sign-out must forget the session")
	}
}

// signIn signs a link in against the fake cloud.
func signIn(t *testing.T, cloud *fakeCloud, l *Link) {
	t.Helper()
	start, err := l.Start("github", "http://127.0.0.1:7600/pri/callback")
	if err != nil {
		t.Fatal(err)
	}
	state, code := cloud.browser(t, start)
	if err := l.Complete(context.Background(), state, code); err != nil {
		t.Fatal(err)
	}
}

// countingCollector measures something different every time, so every sync
// it is asked for has something new to send.
type countingCollector struct{ n atomic.Int32 }

func (c *countingCollector) Collect(context.Context) (Collection, error) {
	n := c.n.Add(1)
	ms := sampleMeasurements()
	ms[0].Facts.Dev.FilesTotal = int(n)
	return Collection{Measurements: ms, RulesVersion: "v1"}, nil
}

// A sync every minute must stay cheap: an upload identical to the last one
// the cloud took is skipped, and the scores are still marked current.
func TestAnUnchangedUploadIsSkipped(t *testing.T) {
	cloud := newFakeCloud()
	srv := httptest.NewServer(cloud.handler())
	defer srv.Close()
	l, _ := newLink(t, srv, Options{})
	signIn(t, cloud, l)
	ctx := context.Background()

	if err := l.Sync(ctx); err != nil {
		t.Fatal(err)
	}
	first := l.Status().LastSync
	time.Sleep(5 * time.Millisecond)
	if err := l.Sync(ctx); err != nil {
		t.Fatal(err)
	}
	if n := cloud.postCalls.Load(); n != 1 {
		t.Fatalf("uploads: %d, want 1 (the second had nothing new)", n)
	}
	if !l.Status().LastSync.After(first) {
		t.Error("a skipped sync still marks the scores current")
	}
	// A new sign-in sends again even when nothing changed.
	signIn(t, cloud, l)
	if err := l.Sync(ctx); err != nil {
		t.Fatal(err)
	}
	if n := cloud.postCalls.Load(); n != 2 {
		t.Fatalf("uploads after a new sign-in: %d, want 2", n)
	}
}

// A failed upload is sent again by the next sync, not skipped as unchanged.
func TestAFailedUploadIsRetriedNextSync(t *testing.T) {
	cloud := newFakeCloud()
	srv := httptest.NewServer(cloud.handler())
	defer srv.Close()
	l, _ := newLink(t, srv, Options{})
	signIn(t, cloud, l)
	ctx := context.Background()
	if err := l.Sync(ctx); err != nil {
		t.Fatal(err)
	}
	cloud.failFirstN = 4 // every attempt of the next upload fails (3 tries)
	l.forget()
	if err := l.Sync(ctx); err == nil {
		t.Fatal("expected the upload to fail")
	}
	if err := l.Sync(ctx); err != nil {
		t.Fatalf("the next sync must send again: %v", err)
	}
	if l.Status().LastError != "" {
		t.Errorf("error still shown after a good sync: %q", l.Status().LastError)
	}
}

// A bulk Accept or Auto Fix triggers many times in a moment; they go up as
// one upload a moment later, not one each and not at the next tick.
func TestABurstOfChangesIsOneUpload(t *testing.T) {
	cloud := newFakeCloud()
	srv := httptest.NewServer(cloud.handler())
	defer srv.Close()
	col := &countingCollector{}
	st := OpenStore(t.TempDir())
	l := New(Config{Options: Options{URL: srv.URL, Timeout: 2 * time.Second}, SendPRI: true, SyncInterval: time.Hour, Settle: 100 * time.Millisecond}, st, col)
	signIn(t, cloud, l)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go l.Run(ctx, time.Hour, nil)
	time.Sleep(400 * time.Millisecond) // the sign-in's own trigger
	before := cloud.postCalls.Load()

	for i := 0; i < 10; i++ {
		l.Trigger()
		time.Sleep(5 * time.Millisecond)
	}
	deadline := time.Now().Add(2 * time.Second)
	for cloud.postCalls.Load() == before && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	time.Sleep(300 * time.Millisecond)
	if got := cloud.postCalls.Load() - before; got != 1 {
		t.Fatalf("uploads for a burst of 10 changes: %d, want 1", got)
	}
}

// How many accepted fixes a score already counts is the engine's own fact:
// it reaches the score shown here and is never sent.
func TestAcceptedNotMergedIsShownButNotSent(t *testing.T) {
	cloud := newFakeCloud()
	srv := httptest.NewServer(cloud.handler())
	defer srv.Close()
	ms := sampleMeasurements()
	ms[0].Accepted = 3
	st := OpenStore(t.TempDir())
	l := New(Config{Options: Options{URL: srv.URL, Timeout: 2 * time.Second}, SendPRI: true}, st, collector{ms})
	signIn(t, cloud, l)
	if err := l.Sync(context.Background()); err != nil {
		t.Fatal(err)
	}
	sc, ok := l.ScoreFor(pri.KindRepo, "acme/payments-private")
	if !ok || sc.AcceptedPending != 3 {
		t.Fatalf("score %+v ok=%v", sc, ok)
	}
	cloud.mu.Lock()
	posted := string(cloud.posted)
	cloud.mu.Unlock()
	if strings.Contains(posted, "accepted") {
		t.Errorf("the accepted count was sent: %s", posted)
	}
}
