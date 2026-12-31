// Copyright 2026 Tomosu AI Inc and the Tomosu contributors
// SPDX-License-Identifier: AGPL-3.0-only
// Additional terms under AGPL section 7 apply: see ADDITIONAL-TERMS.md.

package appsvc

import (
	"bytes"
	"context"
	"crypto"
	"crypto/hmac"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"io"
	"math/big"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

const (
	testSecret   = "webhook-secret"
	testAudience = "https://app-service.example.test"
	ownerID      = 11
	repoA        = 101
	repoB        = 102
)

// fakeGitHub stands in for GitHub: the Actions OIDC issuer (discovery
// document and key set) and the app's access_tokens endpoint, which records
// every request it gets.
type fakeGitHub struct {
	*httptest.Server
	mu         sync.Mutex
	keys       map[string]*rsa.PrivateKey
	jwksFetch  int
	tokenCalls []tokenCall
	failTokens bool
	// installs answers GET /repos/{owner}/{repo}/installation: what GitHub
	// knows when the service's own store does not.
	installs map[string]map[string]any
	// repos answers the repository API the service calls for its own work
	// (setup pull requests, buttons, commands), and records every call.
	repos *fakeRepos
	// gate, when set, holds every request to the repository API and the
	// token endpoint until it is closed.
	gate chan struct{}
	// instRepos answers GET /installation/repositories (nil: 404), in
	// pages; listPages counts the pages asked for.
	instRepos []map[string]any
	listPages int
}

type tokenCall struct {
	Path string
	Auth string
	Body struct {
		RepositoryIDs []int64           `json:"repository_ids"`
		Permissions   map[string]string `json:"permissions"`
	}
}

func newFakeGitHub(t *testing.T) *fakeGitHub {
	t.Helper()
	f := &fakeGitHub{keys: map[string]*rsa.PrivateKey{"k1": newKey(t)}, installs: map[string]map[string]any{}, repos: newFakeRepos()}
	installPath := regexp.MustCompile(`^/repos/([^/]+/[^/]+)/installation$`)
	tokenPath := regexp.MustCompile(`^/app/installations/(\d+)/access_tokens$`)
	f.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		gate := f.gate
		f.mu.Unlock()
		if gate != nil && !strings.HasPrefix(r.URL.Path, "/.well-known/") {
			<-gate
		}
		f.mu.Lock()
		defer f.mu.Unlock()
		switch {
		case r.URL.Path == "/.well-known/openid-configuration":
			json.NewEncoder(w).Encode(map[string]string{"issuer": f.URL, "jwks_uri": f.URL + "/.well-known/jwks"})
		case r.URL.Path == "/.well-known/jwks":
			f.jwksFetch++
			var keys []map[string]string
			for kid, k := range f.keys {
				keys = append(keys, map[string]string{"kty": "RSA", "kid": kid, "use": "sig", "alg": "RS256",
					"n": base64.RawURLEncoding.EncodeToString(k.N.Bytes()),
					"e": base64.RawURLEncoding.EncodeToString(big.NewInt(int64(k.E)).Bytes())})
			}
			json.NewEncoder(w).Encode(map[string]any{"keys": keys})
		case r.Method == http.MethodGet && installPath.MatchString(r.URL.Path):
			in, ok := f.installs[installPath.FindStringSubmatch(r.URL.Path)[1]]
			if !ok {
				http.NotFound(w, r)
				return
			}
			json.NewEncoder(w).Encode(in)
		case r.Method == http.MethodPost && tokenPath.MatchString(r.URL.Path):
			var c tokenCall
			c.Path, c.Auth = r.URL.Path, r.Header.Get("Authorization")
			b, _ := io.ReadAll(r.Body)
			json.Unmarshal(b, &c.Body)
			f.tokenCalls = append(f.tokenCalls, c)
			if f.failTokens {
				w.WriteHeader(http.StatusUnprocessableEntity)
				io.WriteString(w, `{"message":"The permissions requested are not granted to this installation."}`)
				return
			}
			var repos []map[string]any
			for _, id := range c.Body.RepositoryIDs {
				repos = append(repos, map[string]any{"id": id, "full_name": fmt.Sprintf("acme/repo-%d", id)})
			}
			w.WriteHeader(http.StatusCreated)
			json.NewEncoder(w).Encode(map[string]any{"token": "ghs_test_token", "expires_at": "2030-01-01T00:00:00Z",
				"permissions": c.Body.Permissions, "repositories": repos})
		case r.Method == http.MethodGet && r.URL.Path == "/installation/repositories":
			f.listPages++
			if f.instRepos == nil || r.Header.Get("Authorization") != "Bearer ghs_test_token" {
				http.NotFound(w, r)
				return
			}
			per, _ := strconv.Atoi(r.URL.Query().Get("per_page"))
			page, _ := strconv.Atoi(r.URL.Query().Get("page"))
			if per <= 0 || page <= 0 {
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			from, to := min((page-1)*per, len(f.instRepos)), min(page*per, len(f.instRepos))
			json.NewEncoder(w).Encode(map[string]any{"total_count": len(f.instRepos), "repositories": f.instRepos[from:to]})
		case strings.HasPrefix(r.URL.Path, "/repos/"):
			f.repos.serve(w, r)
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(f.Close)
	return f
}

func (f *fakeGitHub) calls() []tokenCall {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]tokenCall(nil), f.tokenCalls...)
}

func (f *fakeGitHub) fetches() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.jwksFetch
}

func newKey(t *testing.T) *rsa.PrivateKey {
	t.Helper()
	k, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	return k
}

// clock is a settable time for the service and the tokens.
type clock struct {
	mu sync.Mutex
	t  time.Time
}

func (c *clock) Now() time.Time { c.mu.Lock(); defer c.mu.Unlock(); return c.t }
func (c *clock) Add(d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.t = c.t.Add(d)
}

type env struct {
	t     *testing.T
	gh    *fakeGitHub
	srv   *Server
	http  *httptest.Server
	clock *clock
	n     int
}

func newEnv(t *testing.T, mod ...func(*Config)) *env {
	t.Helper()
	gh := newFakeGitHub(t)
	appKey := newKey(t)
	clk := &clock{t: time.Now().Truncate(time.Second)}
	cfg := Config{
		AppID:         "4242",
		PrivateKeyPEM: string(pem.EncodeToMemory(&pem.Block{Type: "RSA PRIVATE KEY", Bytes: x509.MarshalPKCS1PrivateKey(appKey)})),
		WebhookSecret: []byte(testSecret),
		DataDir:       t.TempDir(),
		GitHubAPI:     gh.URL,
		Issuer:        gh.URL,
		Audience:      testAudience,
		TokenRate:     6000, TokenBurst: 1000,
		Now: clk.Now,
	}
	for _, m := range mod {
		m(&cfg)
	}
	s, err := New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	hs := httptest.NewServer(s.Handler())
	t.Cleanup(hs.Close)
	return &env{t: t, gh: gh, srv: s, http: hs, clock: clk}
}

func sign(secret, body []byte) string {
	m := hmac.New(sha256.New, secret)
	m.Write(body)
	return "sha256=" + hex.EncodeToString(m.Sum(nil))
}

// webhook sends a signed event with a fresh delivery id (or the one given).
func (e *env) webhook(event string, payload any, delivery ...string) (int, string) {
	e.t.Helper()
	b, _ := json.Marshal(payload)
	e.n++
	id := fmt.Sprintf("delivery-%d", e.n)
	if len(delivery) > 0 {
		id = delivery[0]
	}
	return e.post("/webhook", b, map[string]string{"X-GitHub-Event": event, "X-GitHub-Delivery": id,
		"X-Hub-Signature-256": sign([]byte(testSecret), b), "Content-Type": "application/json"})
}

func (e *env) post(path string, body []byte, headers map[string]string) (int, string) {
	e.t.Helper()
	req, _ := http.NewRequest(http.MethodPost, e.http.URL+path, bytes.NewReader(body))
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		e.t.Fatal(err)
	}
	defer res.Body.Close()
	b, _ := io.ReadAll(res.Body)
	return res.StatusCode, string(b)
}

func installation(id, account int64, login string) map[string]any {
	return map[string]any{"id": id, "account": map[string]any{"login": login, "id": account, "type": "Organization"},
		"repository_selection": "selected", "suspended_at": nil}
}

func repo(id int64, name string) map[string]any { return map[string]any{"id": id, "full_name": name} }

// install creates installation 7 on account acme with repositories A and B.
func (e *env) install() {
	e.t.Helper()
	code, body := e.webhook("installation", map[string]any{"action": "created", "installation": installation(7, ownerID, "acme"),
		"repositories": []any{repo(repoA, "acme/shop"), repo(repoB, "acme/api")}})
	if code != http.StatusOK {
		e.t.Fatalf("install: %d %s", code, body)
	}
}

// oidc returns a GitHub Actions style token signed with the fake issuer's
// key kid, with claims changed by mod.
func (e *env) oidc(kid string, mod func(h, c map[string]any)) string {
	e.t.Helper()
	now := e.clock.Now()
	h := map[string]any{"alg": "RS256", "typ": "JWT", "kid": kid}
	c := map[string]any{
		"iss": e.gh.URL, "aud": testAudience, "iat": now.Unix(), "nbf": now.Unix(), "exp": now.Add(5 * time.Minute).Unix(),
		"repository_id": fmt.Sprint(repoA), "repository": "acme/shop", "repository_owner_id": fmt.Sprint(ownerID),
		"repository_owner": "acme", "event_name": "push", "ref": "refs/heads/main", "sub": "repo:acme/shop:ref:refs/heads/main",
	}
	if mod != nil {
		mod(h, c)
	}
	enc := base64.RawURLEncoding
	hb, _ := json.Marshal(h)
	cb, _ := json.Marshal(c)
	signing := enc.EncodeToString(hb) + "." + enc.EncodeToString(cb)
	e.gh.mu.Lock()
	key := e.gh.keys[kid]
	e.gh.mu.Unlock()
	if key == nil {
		key = newKey(e.t) // a key the issuer never published
	}
	sum := sha256.Sum256([]byte(signing))
	sig, err := rsa.SignPKCS1v15(rand.Reader, key, crypto.SHA256, sum[:])
	if err != nil {
		e.t.Fatal(err)
	}
	return signing + "." + enc.EncodeToString(sig)
}

func (e *env) token(jwt, body string) (int, string) {
	e.t.Helper()
	h := map[string]string{"Content-Type": "application/json"}
	if jwt != "" {
		h["Authorization"] = "Bearer " + jwt
	}
	return e.post("/token", []byte(body), h)
}

// --- webhooks ---

func TestWebhookSignature(t *testing.T) {
	e := newEnv(t)
	body := []byte(`{"zen":"Keep it logically awesome."}`)
	for name, sig := range map[string]string{
		"missing":      "",
		"not sha256":   "sha1=" + strings.Repeat("0", 40),
		"not hex":      "sha256=zz",
		"wrong secret": sign([]byte("another secret"), body),
		"other body":   sign([]byte(testSecret), []byte(`{}`)),
	} {
		h := map[string]string{"X-GitHub-Event": "ping", "X-GitHub-Delivery": "d-" + name}
		if sig != "" {
			h["X-Hub-Signature-256"] = sig
		}
		if code, b := e.post("/webhook", body, h); code != http.StatusUnauthorized {
			t.Errorf("%s signature: %d %s", name, code, b)
		}
	}
	if code, b := e.post("/webhook", body, map[string]string{"X-GitHub-Event": "ping", "X-GitHub-Delivery": "ok",
		"X-Hub-Signature-256": sign([]byte(testSecret), body)}); code != http.StatusOK {
		t.Errorf("ping: %d %s", code, b)
	}
	// An unsigned installation event changes nothing.
	b, _ := json.Marshal(map[string]any{"action": "created", "installation": installation(9, ownerID, "acme"), "repositories": []any{repo(repoA, "acme/shop")}})
	if code, _ := e.post("/webhook", b, map[string]string{"X-GitHub-Event": "installation", "X-GitHub-Delivery": "forged"}); code != http.StatusUnauthorized {
		t.Fatalf("unsigned installation: %d", code)
	}
	if in, _ := e.srv.Store().ForRepository(context.Background(), repoA); in != nil {
		t.Fatalf("an unsigned webhook was stored: %+v", in)
	}
}

func TestWebhookTooLarge(t *testing.T) {
	e := newEnv(t)
	body := bytes.Repeat([]byte("a"), maxWebhookBody+1)
	code, _ := e.post("/webhook", body, map[string]string{"X-GitHub-Event": "ping", "X-Hub-Signature-256": sign([]byte(testSecret), body)})
	if code != http.StatusRequestEntityTooLarge {
		t.Fatalf("oversized payload: %d", code)
	}
}

func TestSignatureVector(t *testing.T) {
	// GitHub's documented example: secret "It's a Secret to Everybody",
	// payload "Hello, World!".
	if !ValidSignature([]byte("It's a Secret to Everybody"), []byte("Hello, World!"),
		"sha256=757107ea0eb2509fc211221cce984b8a37570b6d7586c22c46f4379c8b043e17") {
		t.Fatal("GitHub's example signature does not verify")
	}
	if ValidSignature(nil, []byte("x"), sign(nil, []byte("x"))) {
		t.Fatal("an empty secret must verify nothing")
	}
}

func TestInstallationLifecycle(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	st := e.srv.Store()
	e.install()
	in, err := st.ForRepository(ctx, repoA)
	if err != nil || in == nil || in.ID != 7 || in.AccountID != ownerID || in.Login != "acme" || in.AccountType != "Organization" || in.Suspended {
		t.Fatalf("after created: %+v %v", in, err)
	}
	ids := func() []int64 {
		rs, err := st.Repositories(ctx, 7)
		if err != nil {
			t.Fatal(err)
		}
		var out []int64
		for _, r := range rs {
			out = append(out, r.ID)
		}
		return out
	}
	if got := ids(); !reflect.DeepEqual(got, []int64{repoA, repoB}) {
		t.Fatalf("repositories: %v", got)
	}

	code, b := e.webhook("installation_repositories", map[string]any{"action": "added", "installation": installation(7, ownerID, "acme"),
		"repository_selection": "selected", "repositories_added": []any{repo(103, "acme/web")}, "repositories_removed": []any{}})
	if code != http.StatusOK {
		t.Fatalf("added: %d %s", code, b)
	}
	if got := ids(); !reflect.DeepEqual(got, []int64{repoA, repoB, 103}) {
		t.Fatalf("after added: %v", got)
	}
	e.webhook("installation_repositories", map[string]any{"action": "removed", "installation": installation(7, ownerID, "acme"),
		"repositories_added": []any{}, "repositories_removed": []any{repo(repoB, "acme/api")}})
	if got := ids(); !reflect.DeepEqual(got, []int64{repoA, 103}) {
		t.Fatalf("after removed: %v", got)
	}
	if in, _ := st.ForRepository(ctx, repoB); in != nil {
		t.Fatalf("a removed repository still has an installation: %+v", in)
	}

	e.webhook("installation", map[string]any{"action": "suspend", "installation": installation(7, ownerID, "acme")})
	if in, _ := st.Installation(ctx, 7); in == nil || !in.Suspended {
		t.Fatalf("after suspend: %+v", in)
	}
	if got := ids(); !reflect.DeepEqual(got, []int64{repoA, 103}) {
		t.Fatalf("suspend without a repository list must keep the list: %v", got)
	}
	e.webhook("installation", map[string]any{"action": "unsuspend", "installation": installation(7, ownerID, "acme")})
	if in, _ := st.Installation(ctx, 7); in == nil || in.Suspended {
		t.Fatalf("after unsuspend: %+v", in)
	}
	e.webhook("installation", map[string]any{"action": "new_permissions_accepted", "installation": installation(7, ownerID, "acme-renamed")})
	if in, _ := st.Installation(ctx, 7); in == nil || in.Login != "acme-renamed" {
		t.Fatalf("after new_permissions_accepted: %+v", in)
	}

	e.webhook("installation", map[string]any{"action": "deleted", "installation": installation(7, ownerID, "acme")})
	if in, _ := st.Installation(ctx, 7); in != nil {
		t.Fatalf("after deleted: %+v", in)
	}
	if got := ids(); len(got) != 0 {
		t.Fatalf("a deleted installation keeps repositories: %v", got)
	}

	// A payload without an installation is refused, not stored.
	if code, _ := e.webhook("installation", map[string]any{"action": "created"}); code != http.StatusBadRequest {
		t.Fatalf("no installation: %d", code)
	}
}

func TestDuplicateDeliveryIgnored(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	created := map[string]any{"action": "created", "installation": installation(7, ownerID, "acme"), "repositories": []any{repo(repoA, "acme/shop")}}
	if code, _ := e.webhook("installation", created, "same"); code != http.StatusOK {
		t.Fatal(code)
	}
	// The same delivery id again, even with another payload, changes nothing.
	deleted := map[string]any{"action": "deleted", "installation": installation(7, ownerID, "acme")}
	code, body := e.webhook("installation", deleted, "same")
	if code != http.StatusOK || !strings.Contains(body, "duplicate") {
		t.Fatalf("duplicate: %d %s", code, body)
	}
	if in, _ := e.srv.Store().Installation(ctx, 7); in == nil {
		t.Fatal("a duplicate delivery was applied")
	}
	// Remembered for three days, then forgotten.
	e.clock.Add(deliveryMemory + time.Hour)
	e.webhook("installation", created) // prunes old ids
	if code, body := e.webhook("installation", deleted, "same"); code != http.StatusOK || strings.Contains(body, "duplicate") {
		t.Fatalf("after three days: %d %s", code, body)
	}
}

func TestLaterPhaseEventsAcknowledged(t *testing.T) {
	e := newEnv(t)
	for _, ev := range []string{"pull_request", "check_run", "issue_comment", "push", "some_new_event"} {
		if code, b := e.webhook(ev, map[string]any{"action": "opened"}); code != http.StatusAccepted {
			t.Errorf("%s: %d %s", ev, code, b)
		}
	}
}

// --- tokens ---

// The issue's "done when": a workflow in repository A gets a token whose
// request to GitHub named repository A only, with only the scan permissions.
func TestTokenForItsOwnRepositoryOnly(t *testing.T) {
	e := newEnv(t)
	e.install()
	code, body := e.token(e.oidc("k1", nil), `{"step":"scan"}`)
	if code != http.StatusOK {
		t.Fatalf("token: %d %s", code, body)
	}
	var r TokenReply
	if err := json.Unmarshal([]byte(body), &r); err != nil {
		t.Fatal(err)
	}
	if r.Token != "ghs_test_token" || r.Repository != "acme/shop" || r.ExpiresAt.IsZero() {
		t.Fatalf("reply: %+v", r)
	}
	calls := e.gh.calls()
	if len(calls) != 1 {
		t.Fatalf("%d token requests to GitHub", len(calls))
	}
	c := calls[0]
	if c.Path != "/app/installations/7/access_tokens" || !strings.HasPrefix(c.Auth, "Bearer ") {
		t.Fatalf("request: %s %q", c.Path, c.Auth)
	}
	if !reflect.DeepEqual(c.Body.RepositoryIDs, []int64{repoA}) {
		t.Fatalf("repository_ids sent to GitHub: %v, want only [%d]", c.Body.RepositoryIDs, repoA)
	}
	if !reflect.DeepEqual(c.Body.Permissions, StepPermissions["scan"]) {
		t.Fatalf("permissions sent to GitHub: %v", c.Body.Permissions)
	}
	if !reflect.DeepEqual(r.Permissions, StepPermissions["scan"]) {
		t.Fatalf("permissions in the reply: %v", r.Permissions)
	}
	// No body means scan.
	if code, _ := e.token(e.oidc("k1", nil), ""); code != http.StatusOK {
		t.Fatalf("no body: %d", code)
	}
	if got := e.gh.calls()[1].Body.Permissions; !reflect.DeepEqual(got, StepPermissions["scan"]) {
		t.Fatalf("default step: %v", got)
	}
}

func TestTokenFixStep(t *testing.T) {
	e := newEnv(t)
	e.install()
	fromDispatch := func(h, c map[string]any) { c["event_name"] = "workflow_dispatch" }
	if code, body := e.token(e.oidc("k1", nil), `{"step":"fix"}`); code != http.StatusForbidden {
		t.Fatalf("a fix token from a push run: %d %s", code, body)
	}
	if code, body := e.token(e.oidc("k1", fromDispatch), `{"step":"fix"}`); code != http.StatusOK {
		t.Fatalf("fix: %d %s", code, body)
	}
	c := e.gh.calls()[0]
	if !reflect.DeepEqual(c.Body.Permissions, map[string]string{"contents": "write", "pull_requests": "write", "metadata": "read"}) {
		t.Fatalf("fix permissions: %v", c.Body.Permissions)
	}
	if !reflect.DeepEqual(c.Body.RepositoryIDs, []int64{repoA}) {
		t.Fatalf("fix repositories: %v", c.Body.RepositoryIDs)
	}
}

func TestTokenBadRequests(t *testing.T) {
	e := newEnv(t)
	e.install()
	for _, body := range []string{`{"step":"admin"}`, `{"step":"SCAN"}`, `not json`} {
		if code, b := e.token(e.oidc("k1", nil), body); code != http.StatusBadRequest {
			t.Errorf("%s: %d %s", body, code, b)
		}
	}
	if n := len(e.gh.calls()); n != 0 {
		t.Fatalf("a bad request reached GitHub %d times", n)
	}
}

func TestTokenRefused(t *testing.T) {
	e := newEnv(t)
	e.install()
	// Installation 8 is on another account and covers repository 201.
	e.webhook("installation", map[string]any{"action": "created", "installation": installation(8, 99, "other"),
		"repositories": []any{repo(201, "other/thing")}})
	// Installation 9 is suspended and covers repository 301.
	e.webhook("installation", map[string]any{"action": "created", "installation": installation(9, 33, "sleepy"),
		"repositories": []any{repo(301, "sleepy/app")}})
	e.webhook("installation", map[string]any{"action": "suspend", "installation": installation(9, 33, "sleepy")})

	for _, tc := range []struct {
		name string
		mod  func(h, c map[string]any)
	}{
		{"repository not installed", func(h, c map[string]any) { c["repository_id"] = "999"; c["repository"] = "acme/unknown" }},
		{"suspended installation", func(h, c map[string]any) {
			c["repository_id"], c["repository_owner_id"], c["repository"] = "301", "33", "sleepy/app"
		}},
		{"owner is not the installation's account", func(h, c map[string]any) { c["repository_owner_id"] = "12345" }},
		{"owner missing", func(h, c map[string]any) { delete(c, "repository_owner_id") }},
		{"another account's repository", func(h, c map[string]any) { c["repository_id"] = "201" }},
		{"pull_request_target", func(h, c map[string]any) { c["event_name"] = "pull_request_target" }},
		{"workflow_run", func(h, c map[string]any) { c["event_name"] = "workflow_run" }},
		{"no repository_id", func(h, c map[string]any) { delete(c, "repository_id") }},
	} {
		if code, body := e.token(e.oidc("k1", tc.mod), `{"step":"scan"}`); code != http.StatusForbidden {
			t.Errorf("%s: %d %s", tc.name, code, body)
		}
	}
	if n := len(e.gh.calls()); n != 0 {
		t.Fatalf("refused requests reached GitHub %d times", n)
	}
}

func TestTokenUnauthenticated(t *testing.T) {
	e := newEnv(t)
	e.install()
	now := e.clock.Now()
	for _, tc := range []struct {
		name string
		kid  string
		mod  func(h, c map[string]any)
	}{
		{"wrong audience", "k1", func(h, c map[string]any) { c["aud"] = "https://someone-else.example.test" }},
		{"audience list without ours", "k1", func(h, c map[string]any) { c["aud"] = []string{"a", "b"} }},
		{"no audience", "k1", func(h, c map[string]any) { delete(c, "aud") }},
		{"wrong issuer", "k1", func(h, c map[string]any) { c["iss"] = "https://token.actions.example.test" }},
		{"expired", "k1", func(h, c map[string]any) {
			c["iat"], c["nbf"], c["exp"] = now.Add(-10*time.Minute).Unix(), now.Add(-10*time.Minute).Unix(), now.Add(-2*time.Minute).Unix()
		}},
		{"not valid yet", "k1", func(h, c map[string]any) { c["nbf"] = now.Add(5 * time.Minute).Unix() }},
		{"issued in the future", "k1", func(h, c map[string]any) { c["iat"] = now.Add(3 * time.Minute).Unix() }},
		{"no exp", "k1", func(h, c map[string]any) { delete(c, "exp") }},
		{"lives too long", "k1", func(h, c map[string]any) { c["exp"] = now.Add(48 * time.Hour).Unix() }},
		{"alg none", "k1", func(h, c map[string]any) { h["alg"] = "none" }},
		{"alg HS256", "k1", func(h, c map[string]any) { h["alg"] = "HS256" }},
		{"alg RS512", "k1", func(h, c map[string]any) { h["alg"] = "RS512" }},
		{"no kid", "k1", func(h, c map[string]any) { delete(h, "kid") }},
		{"unknown kid", "nobody", nil},
	} {
		if code, body := e.token(e.oidc(tc.kid, tc.mod), `{"step":"scan"}`); code != http.StatusUnauthorized {
			t.Errorf("%s: %d %s", tc.name, code, body)
		}
	}

	good := e.oidc("k1", nil)
	parts := strings.Split(good, ".")
	// The claims of a valid token with someone else's signature.
	other := e.oidc("k1", func(h, c map[string]any) { c["repository_id"] = "102" })
	forged := parts[0] + "." + strings.Split(other, ".")[1] + "." + parts[2]
	// "none" with the signature stripped.
	hNone := base64.RawURLEncoding.EncodeToString([]byte(`{"alg":"none","typ":"JWT"}`))
	for name, tok := range map[string]string{
		"bad signature":     forged,
		"alg none unsigned": hNone + "." + parts[1] + ".",
		"not a JWT":         "abc",
		"no token":          "",
	} {
		if code, body := e.token(tok, `{"step":"scan"}`); code != http.StatusUnauthorized {
			t.Errorf("%s: %d %s", name, code, body)
		}
	}
	// A wrong scheme is refused too.
	if code, _ := e.post("/token", []byte(`{}`), map[string]string{"Authorization": "Basic " + good}); code != http.StatusUnauthorized {
		t.Errorf("basic auth: %d", code)
	}
	if n := len(e.gh.calls()); n != 0 {
		t.Fatalf("unauthenticated requests reached GitHub %d times", n)
	}
	// An audience list that includes ours, and the clock skew allowance.
	ok := e.oidc("k1", func(h, c map[string]any) {
		c["aud"] = []string{"other", testAudience}
		c["exp"] = now.Add(-30 * time.Second).Unix()
		c["iat"], c["nbf"] = now.Add(-5*time.Minute).Unix(), now.Add(-5*time.Minute).Unix()
	})
	if code, body := e.token(ok, ""); code != http.StatusOK {
		t.Fatalf("audience list and skew: %d %s", code, body)
	}
}

// Keys are fetched once, refetched at most once a minute on an unknown key
// id, and a rotated-in key is picked up.
func TestKeyRotationAndRefetchLimit(t *testing.T) {
	e := newEnv(t)
	e.install()
	if code, _ := e.token(e.oidc("k1", nil), ""); code != http.StatusOK {
		t.Fatal(code)
	}
	if n := e.gh.fetches(); n != 1 {
		t.Fatalf("key set fetched %d times, want 1", n)
	}
	for i := 0; i < 5; i++ {
		e.token(e.oidc("made-up", nil), "")
	}
	if n := e.gh.fetches(); n != 1 {
		t.Fatalf("unknown key ids made the service fetch %d times within a minute", n)
	}
	// The issuer rotates in k2.
	e.gh.mu.Lock()
	e.gh.keys["k2"] = newKey(t)
	e.gh.mu.Unlock()
	if code, _ := e.token(e.oidc("k2", nil), ""); code != http.StatusUnauthorized {
		t.Fatalf("k2 within the minute: %d", code)
	}
	e.clock.Add(61 * time.Second)
	if code, body := e.token(e.oidc("k2", nil), ""); code != http.StatusOK {
		t.Fatalf("k2 after a minute: %d %s", code, body)
	}
	if n := e.gh.fetches(); n != 2 {
		t.Fatalf("key set fetched %d times, want 2", n)
	}
}

func TestTokenGitHubRefuses(t *testing.T) {
	e := newEnv(t)
	e.install()
	e.gh.mu.Lock()
	e.gh.failTokens = true
	e.gh.mu.Unlock()
	code, body := e.token(e.oidc("k1", nil), "")
	if code != http.StatusBadGateway || strings.Contains(body, "ghs_") {
		t.Fatalf("GitHub refusing: %d %s", code, body)
	}
}

func TestTokenRateLimit(t *testing.T) {
	e := newEnv(t, func(c *Config) { c.TokenRate, c.TokenBurst = 60, 3 })
	e.install()
	tok := e.oidc("k1", nil)
	var codes []int
	for i := 0; i < 4; i++ {
		c, _ := e.token(tok, "")
		codes = append(codes, c)
	}
	if !reflect.DeepEqual(codes, []int{200, 200, 200, 429}) {
		t.Fatalf("codes: %v", codes)
	}
	e.clock.Add(2 * time.Second)
	if c, _ := e.token(tok, ""); c != http.StatusOK {
		t.Fatalf("after refill: %d", c)
	}
}

func TestClientIP(t *testing.T) {
	r := httptest.NewRequest(http.MethodPost, "/token", nil)
	r.RemoteAddr = "10.0.0.1:5555"
	r.Header.Set("X-Forwarded-For", "1.1.1.1, 2.2.2.2")
	if ip := clientIP(r, false); ip != "10.0.0.1" {
		t.Fatalf("without a proxy: %s", ip)
	}
	if ip := clientIP(r, true); ip != "2.2.2.2" {
		t.Fatalf("behind a proxy, the last hop: %s", ip)
	}
}

func TestHealthz(t *testing.T) {
	e := newEnv(t)
	res, err := http.Get(e.http.URL + "/healthz")
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	if res.StatusCode != http.StatusOK {
		t.Fatal(res.StatusCode)
	}
}

func TestConfigRequired(t *testing.T) {
	gh := newFakeGitHub(t)
	key := string(pem.EncodeToMemory(&pem.Block{Type: "RSA PRIVATE KEY", Bytes: x509.MarshalPKCS1PrivateKey(newKey(t))}))
	base := Config{AppID: "1", PrivateKeyPEM: key, WebhookSecret: []byte("s"), DataDir: t.TempDir(), GitHubAPI: gh.URL, Audience: "aud"}
	for name, mod := range map[string]func(*Config){
		"webhook secret": func(c *Config) { c.WebhookSecret = nil },
		"audience":       func(c *Config) { c.Audience = " " },
		"app id":         func(c *Config) { c.AppID = "" },
		"private key":    func(c *Config) { c.PrivateKeyPEM = "" },
		"unreadable key": func(c *Config) { c.PrivateKeyPEM = "not a key" },
	} {
		c := base
		mod(&c)
		if _, err := New(c); err == nil {
			t.Errorf("no %s: started anyway", name)
		}
	}
	s, err := New(base)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if s.cfg.Issuer != DefaultIssuer {
		t.Fatalf("default issuer: %s", s.cfg.Issuer)
	}
	// The store is private to the user.
	for _, p := range []string{filepath.Dir(s.Store().Path()), s.Store().Path()} {
		fi, err := os.Stat(p)
		if err != nil {
			t.Fatal(err)
		}
		if fi.Mode().Perm()&0o077 != 0 {
			t.Errorf("%s is %v", p, fi.Mode().Perm())
		}
	}
}

// Serve stops when its context ends.
func TestServeShutsDown(t *testing.T) {
	e := newEnv(t)
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- e.srv.Serve(ctx, ln) }()
	res, err := http.Get("http://" + ln.Addr().String() + "/healthz")
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	cancel()
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("Serve did not stop")
	}
}

// A missed webhook (or a new repository under an "all repositories"
// installation) does not lock a repository out: the service asks GitHub
// which installation covers it, and still scopes the token to that one
// repository.
func TestTokenWhenTheStoreMissedAWebhook(t *testing.T) {
	e := newEnv(t) // nothing installed through webhooks
	e.gh.mu.Lock()
	e.gh.installs["acme/shop"] = map[string]any{"id": 9, "account": map[string]any{"id": ownerID, "login": "acme", "type": "Organization"}}
	e.gh.installs["acme/paused"] = map[string]any{"id": 10, "account": map[string]any{"id": ownerID, "login": "acme"}, "suspended_at": "2026-12-01T00:00:00Z"}
	e.gh.installs["other/shop"] = map[string]any{"id": 11, "account": map[string]any{"id": 999, "login": "other"}}
	e.gh.mu.Unlock()

	if code, body := e.token(e.oidc("k1", nil), `{"step":"scan"}`); code != http.StatusOK {
		t.Fatalf("token: %d %s", code, body)
	}
	c := e.gh.calls()
	if len(c) != 1 || c[0].Path != "/app/installations/9/access_tokens" || !reflect.DeepEqual(c[0].Body.RepositoryIDs, []int64{repoA}) {
		t.Fatalf("token request: %+v", c)
	}
	for name, mod := range map[string]func(h, c map[string]any){
		"suspended on GitHub":  func(h, c map[string]any) { c["repository"] = "acme/paused"; c["repository_id"] = "103" },
		"another account":      func(h, c map[string]any) { c["repository"] = "other/shop"; c["repository_id"] = "104" },
		"not installed at all": func(h, c map[string]any) { c["repository"] = "acme/none"; c["repository_id"] = "105" },
	} {
		if code, body := e.token(e.oidc("k1", mod), `{"step":"scan"}`); code != http.StatusForbidden {
			t.Errorf("%s: %d %s", name, code, body)
		}
	}
	if n := len(e.gh.calls()); n != 1 {
		t.Fatalf("refused requests reached the token endpoint: %d", n)
	}
}
