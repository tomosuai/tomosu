// Copyright 2026 Tomosu AI Inc and the Tomosu contributors
// SPDX-License-Identifier: AGPL-3.0-only
// Additional terms under AGPL section 7 apply: see ADDITIONAL-TERMS.md.

package ui

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"html"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/tomosuai/tomosu/engine/cloudclient"
	"github.com/tomosuai/tomosu/engine/finding"
	"github.com/tomosuai/tomosu/engine/internal/booktest"
	"github.com/tomosuai/tomosu/engine/pri"
	"github.com/tomosuai/tomosu/engine/rules"
)

// A small stand-in for Tomosu cloud's engine routes: PKCE, one-time codes, a
// bearer token, and a fixed score of 71 for whatever is posted.
type priCloud struct {
	mu     sync.Mutex
	codes  map[string]string
	scores []cloudclient.Score
}

func (c *priCloud) handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("POST /api/v1/auth/engine/exchange", func(w http.ResponseWriter, r *http.Request) {
		var b map[string]string
		_ = json.NewDecoder(r.Body).Decode(&b)
		c.mu.Lock()
		ch, ok := c.codes[b["code"]]
		delete(c.codes, b["code"])
		c.mu.Unlock()
		sum := sha256.Sum256([]byte(b["verifier"]))
		if !ok || base64.RawURLEncoding.EncodeToString(sum[:]) != ch {
			w.WriteHeader(400)
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"token": "tok", "expires_at": time.Now().Add(24 * time.Hour).UTC().Format(time.RFC3339), "user": map[string]string{"email": "dev@example.com"}})
	})
	authed := func(h http.HandlerFunc) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) {
			if r.Header.Get("Authorization") != "Bearer tok" {
				w.WriteHeader(401)
				return
			}
			h(w, r)
		}
	}
	mux.HandleFunc("POST /api/v1/pri/measurements", authed(func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Targets []pri.TargetPayload `json:"targets"`
		}
		raw, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(raw, &body)
		var out []cloudclient.Score
		for _, t := range body.Targets {
			out = append(out, cloudclient.Score{Handle: t.Handle, Kind: t.Kind, PRI: 71, Band: "Good", ActiveIndices: 3, ComputedAt: time.Now()})
		}
		c.mu.Lock()
		c.scores = out
		c.mu.Unlock()
		_ = json.NewEncoder(w).Encode(map[string]any{"scores": out})
	}))
	mux.HandleFunc("GET /api/v1/pri/scores", authed(func(w http.ResponseWriter, r *http.Request) {
		c.mu.Lock()
		defer c.mu.Unlock()
		_ = json.NewEncoder(w).Encode(map[string]any{"scores": c.scores})
	}))
	return mux
}

type repoCollector struct{ repo string }

func (c repoCollector) Collect(context.Context) (cloudclient.Collection, error) {
	chk := []*rules.Check{{ID: "01.t", Category: "01", Kind: rules.KindPreMerge, Status: rules.StatusActive, Weight: 0.9, Detect: &rules.Detect{Applies: "true"}}}
	return cloudclient.Collection{RulesVersion: "v1", Measurements: []pri.Measurement{
		pri.Collect(pri.Input{Kind: pri.KindRepo, Name: c.repo, Scanned: true, Checks: chk, Files: 5, Findings: []finding.Finding{}}),
	}}, nil
}

func noRedirect() *http.Client {
	return &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
}

func postForm(t *testing.T, target string, form url.Values, bearer string, cookies ...*http.Cookie) *http.Response {
	t.Helper()
	req, _ := http.NewRequest(http.MethodPost, target, strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	if bearer != "" {
		req.Header.Set("Authorization", "Bearer "+bearer)
	}
	for _, c := range cookies {
		req.AddCookie(c)
	}
	resp, err := noRedirect().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	return resp
}

// priServer is the console wired to a real link and a fake cloud.
func priServer(t *testing.T) (console *httptest.Server, cloud *priCloud, link *cloudclient.Link, repo string) {
	t.Helper()
	b, _, _ := booktest.Setup(t, "../..", true)
	h0, err := Handler(Config{Recs: b, Runtime: stubRuntime{}, Token: testToken})
	if err != nil {
		t.Fatal(err)
	}
	probe := httptest.NewServer(h0)
	repo = firstRepo(t, probe)
	probe.Close()

	cloud = &priCloud{codes: map[string]string{}}
	cs := httptest.NewServer(cloud.handler())
	t.Cleanup(cs.Close)
	link = cloudclient.New(cloudclient.Config{Options: cloudclient.Options{URL: cs.URL, Timeout: 2 * time.Second}, SendPRI: true},
		cloudclient.OpenStore(t.TempDir()), repoCollector{repo})
	h, err := Handler(Config{Recs: b, Runtime: stubRuntime{}, Token: testToken, PRI: link})
	if err != nil {
		t.Fatal(err)
	}
	console = httptest.NewServer(h)
	t.Cleanup(console.Close)
	return console, cloud, link, repo
}

func TestPRIUnlocksAfterSignUpAndRelocksOnSignOut(t *testing.T) {
	srv, cloud, link, repo := priServer(t)
	cardURL := srv.URL + "/findings?repo=" + url.QueryEscape(repo)

	// Before: a locked card, and sign-up buttons that post to the engine.
	if page := get(t, cardURL); !strings.Contains(page, `class="pribanner locked"`) || strings.Contains(page, `class="pribanner band-`) {
		t.Fatal("the card is not locked before sign-up")
	}
	pg := get(t, srv.URL+"/pri?for="+url.QueryEscape(repo))
	if !strings.Contains(pg, `action="/pri/start"`) || !strings.Contains(pg, `value="google"`) || !strings.Contains(pg, `value="github"`) {
		t.Fatalf("the PRI page has no working sign-up form:\n%s", pg)
	}

	form := url.Values{"provider": {"google"}, "for": {repo}, "kind": {"repository"}, "back": {"/findings"}}

	// Starting a sign-up is an admin action: with no key it goes nowhere near the cloud.
	resp := postForm(t, srv.URL+"/pri/start", form, "")
	if loc := resp.Header.Get("Location"); resp.StatusCode != http.StatusSeeOther || strings.HasPrefix(loc, "http") || !strings.Contains(loc, "problem=") {
		t.Fatalf("an unauthorized start: %d %q", resp.StatusCode, loc)
	}

	resp, body := postFormBody(t, srv.URL+"/pri/start", form, testToken)
	// A page, not a redirect: the console's form-action 'self' policy would
	// silently refuse a 303 to another site.
	if resp.StatusCode != http.StatusOK || resp.Header.Get("Location") != "" {
		t.Fatalf("start must answer with a page, not a redirect: %d %q", resp.StatusCode, resp.Header.Get("Location"))
	}
	m := regexp.MustCompile(`<a class="btn prigo" href="([^"]+)"`).FindStringSubmatch(body)
	if m == nil || !strings.Contains(body, `http-equiv="refresh"`) {
		t.Fatalf("the page has no way on to the cloud:\n%s", body)
	}
	loc := html.UnescapeString(m[1])
	u, err := url.Parse(loc)
	if err != nil || !strings.HasPrefix(loc, "http") || u.Path != "/api/v1/auth/engine/start" {
		t.Fatalf("start did not lead to the cloud: %q", loc)
	}
	q := u.Query()
	if q.Get("return") != srv.URL+"/pri/callback" || q.Get("provider") != "google" || q.Get("state") == "" || q.Get("challenge") == "" {
		t.Fatalf("start parameters: %v", q)
	}
	var ret *http.Cookie
	for _, c := range resp.Cookies() {
		if c.Name == priReturnCookie {
			ret = c
		}
	}
	if ret == nil || !ret.HttpOnly {
		t.Fatal("the card to return to is not remembered")
	}

	// The cloud signs the person in and sends the browser back with a code.
	cloud.mu.Lock()
	cloud.codes["code-1"] = q.Get("challenge")
	cloud.mu.Unlock()

	// A callback for a state this engine never made is refused.
	bad := get2(t, srv.URL+"/pri/callback?state=forged&code=code-1", ret)
	if !strings.Contains(bad.Header.Get("Location"), "problem=") {
		t.Fatalf("a forged state was accepted: %q", bad.Header.Get("Location"))
	}

	cb := get2(t, srv.URL+"/pri/callback?state="+url.QueryEscape(q.Get("state"))+"&code=code-1", ret)
	back := cb.Header.Get("Location")
	if cb.StatusCode != http.StatusSeeOther || !strings.HasPrefix(back, "/pri?") || !strings.Contains(back, "done=") || !strings.Contains(back, "for=") {
		t.Fatalf("callback: %d %q", cb.StatusCode, back)
	}
	if again := get2(t, srv.URL+"/pri/callback?state="+url.QueryEscape(q.Get("state"))+"&code=code-1", nil); !strings.Contains(again.Header.Get("Location"), "problem=") {
		t.Error("a state worked twice")
	}

	// Signed in, before the first sync: a waiting card, not a score and not the lock.
	if page := get(t, cardURL); !strings.Contains(page, "pribanner pending") || strings.Contains(page, `class="pribanner locked"`) {
		t.Fatal("signed in but the card is not waiting for the first score")
	}

	if err := link.Sync(context.Background()); err != nil {
		t.Fatal(err)
	}
	page := get(t, cardURL)
	if !strings.Contains(page, "1 of 1 rules") {
		t.Errorf("the unlocked card must say how many rules the score is based on")
	}
	if !strings.Contains(page, `class="pribanner band-good"`) || !strings.Contains(page, "<b>71</b>") {
		t.Fatalf("the card did not unlock with the score:\n%s", page)
	}
	if strings.Contains(page, `class="priblur"`) {
		t.Error("the unlocked card still shows the blurred sample")
	}
	// The account lives on Profile; the PRI page shows the score and its trend.
	if pg := get(t, srv.URL+"/pri?for="+url.QueryEscape(repo)+"&kind=repository"); strings.Contains(pg, "Your account") || !strings.Contains(pg, `id="c-pri-score"`) || !strings.Contains(pg, `id="pri-data"`) {
		t.Errorf("the PRI page shows the trend, not the account:\n%s", pg)
	}
	// The Dashboard's PRI charts come from the engine's own score history.
	pc := (&server{cfg: Config{PRI: link}}).dashPRICharts(time.Now().AddDate(0, 0, -6), time.Now(), "", "")
	if !pc.Signed || len(pc.Days) != 7 || len(pc.Time) == 0 || len(pc.Now) == 0 || pc.Now[0].PRI != 71 {
		t.Errorf("dashboard PRI charts: %+v", pc)
	}
	if v := pc.Time[len(pc.Time)-1].Values; v[len(v)-1] == nil || *v[len(v)-1] != 71 {
		t.Errorf("PRI over time ends at today's score: %+v", pc.Time)
	}
	// The audit report lists what went to the cloud.
	if pg := get(t, srv.URL+"/audit"); !strings.Contains(pg, "Sent to Tomosu cloud") || !strings.Contains(pg, "PRI measurements") || !strings.Contains(pg, "Sign-in") {
		t.Errorf("audit: what went to the cloud:\n%s", pg)
	}
	if !strings.Contains(page, "updated just now") {
		t.Error("the card must say how fresh the score is")
	}
	// The profile shows the Tomosu account and its plan: Pro for any cloud account.
	if pf := get(t, srv.URL+"/profile"); !strings.Contains(pf, `class="planbadge plan-pro"`) || !strings.Contains(pf, "dev@example.com") || !strings.Contains(pf, "Signed up with") {
		t.Errorf("profile after sign-up:\n%s", pf)
	}
	// Changes are sent as they happen: there is nothing to press.
	if pg := get(t, srv.URL+"/pri?for="+url.QueryEscape(repo)+"&kind=repository"); strings.Contains(pg, "Sync now") || strings.Contains(pg, `action="/pri/sync"`) {
		t.Error("the PRI page must not ask people to sync by hand")
	}

	// Sign out locks it again.
	if r := postForm(t, srv.URL+"/pri/signout", url.Values{}, ""); !strings.Contains(r.Header.Get("Location"), "problem=") {
		t.Error("signing out needs an admin")
	}
	postForm(t, srv.URL+"/pri/signout", url.Values{}, testToken)
	if page := get(t, cardURL); !strings.Contains(page, `class="pribanner locked"`) || strings.Contains(page, `class="pribanner band-`) {
		t.Error("the card did not lock again after sign-out")
	}
}

func postFormBody(t *testing.T, target string, form url.Values, bearer string) (*http.Response, string) {
	t.Helper()
	req, _ := http.NewRequest(http.MethodPost, target, strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	if bearer != "" {
		req.Header.Set("Authorization", "Bearer "+bearer)
	}
	resp, err := noRedirect().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	return resp, string(b)
}

func get2(t *testing.T, target string, c *http.Cookie) *http.Response {
	t.Helper()
	req, _ := http.NewRequest(http.MethodGet, target, nil)
	if c != nil {
		req.AddCookie(c)
	}
	resp, err := noRedirect().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	return resp
}

// A cloud that is down, slow or refusing must not change a single finding:
// the link only feeds the card.
func TestFindingsIdenticalWhenTheCloudIsDown(t *testing.T) {
	b, _, _ := booktest.Setup(t, "../..", true)
	plain, err := Handler(Config{Recs: b, Runtime: stubRuntime{}, Token: testToken})
	if err != nil {
		t.Fatal(err)
	}
	baseSrv := httptest.NewServer(plain)
	defer baseSrv.Close()
	want := get(t, baseSrv.URL+"/api/findings")

	dead := httptest.NewServer(http.NotFoundHandler())
	deadURL := dead.URL
	dead.Close() // nothing listens any more

	store := cloudclient.OpenStore(t.TempDir())
	_ = store.SaveSession(cloudclient.Session{CloudURL: deadURL, Token: "tok", InstallID: "install-1234", Email: "dev@example.com", ExpiresAt: time.Now().Add(time.Hour)})
	link := cloudclient.New(cloudclient.Config{Options: cloudclient.Options{URL: deadURL, Timeout: 200 * time.Millisecond}, SendPRI: true}, store, repoCollector{"x"})

	start := time.Now()
	if err := link.Sync(context.Background()); err == nil {
		t.Fatal("a sync to a dead cloud reported success")
	}
	if time.Since(start) > 20*time.Second {
		t.Errorf("a dead cloud held things up for %v", time.Since(start))
	}
	if s := link.Status(); s.LastError == "" || !s.SignedIn {
		t.Errorf("the failure is not recorded, or it signed the person out: %+v", s)
	}

	h, err := Handler(Config{Recs: b, Runtime: stubRuntime{}, Token: testToken, PRI: link})
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(h)
	defer srv.Close()
	if got := get(t, srv.URL+"/api/findings"); got != want {
		t.Error("findings changed because the cloud is down")
	}
	if page := get(t, srv.URL+"/findings"); !strings.Contains(page, "pribanner") {
		t.Error("the page failed to render with the cloud down")
	}
}
