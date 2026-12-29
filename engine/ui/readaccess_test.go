// Copyright 2026 Tomosu AI Inc and the Tomosu contributors
// SPDX-License-Identifier: AGPL-3.0-only
// Additional terms under AGPL section 7 apply: see ADDITIONAL-TERMS.md.

package ui

import (
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/tomosuai/tomosu/engine/book"
	"github.com/tomosuai/tomosu/engine/finding"
	"github.com/tomosuai/tomosu/engine/ghapp"
	"github.com/tomosuai/tomosu/engine/ghapp/ghtest"
)

func readRig(t *testing.T, mode string, local bool) http.Handler {
	t.Helper()
	recs := listRecs{items: []book.Item{{Name: "Retry without backoff", Finding: finding.Finding{ID: "f-1", CheckID: "01.retry-backoff",
		Location: finding.Location{Repo: "demo/shop", File: "app.py", Symbol: "charge"}}}}}
	h, err := Handler(Config{Runtime: reportRuntime{}, Token: testToken, Recs: recs, LocalConsole: local,
		ReadAccess: func() string { return mode }})
	if err != nil {
		t.Fatal(err)
	}
	return h
}

func read(h http.Handler, path, from string, hdr map[string]string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(http.MethodGet, path, nil)
	req.RemoteAddr, req.Host = from, "localhost:7600"
	for k, v := range hdr {
		req.Header.Set(k, v)
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

// Security review S1: findings, patches and reasoning need sign-in or a key
// unless the browser is on the engine's own computer.
func TestReadingNeedsSignInFromAnotherComputer(t *testing.T) {
	h := readRig(t, "", false)
	const remote = "203.0.113.9:5555"
	for _, p := range []string{"/api/findings", "/api/findings/f-1", "/api/findings/f-1/patch", "/api/graph/actions", "/api/runtime/services"} {
		if rec := read(h, p, remote, nil); rec.Code != http.StatusUnauthorized || !strings.Contains(rec.Body.String(), "sign in first") {
			t.Errorf("%s from another computer: %d %s", p, rec.Code, rec.Body.String())
		}
		if rec := read(h, p, remote, map[string]string{"Authorization": "Bearer " + testToken}); rec.Code == http.StatusUnauthorized {
			t.Errorf("%s with the machine key: %d", p, rec.Code)
		}
	}
	// Pages send the browser to sign in, then back.
	if rec := read(h, "/findings/f-1", remote, nil); rec.Code != http.StatusSeeOther || rec.Header().Get("Location") != "/unlock?next="+url.QueryEscape("/findings/f-1") {
		t.Errorf("page: %d %s", rec.Code, rec.Header().Get("Location"))
	}
	// Signing in and health stay reachable.
	for _, p := range []string{"/unlock", "/api/auth/me", "/api/runtime/status", "/favicon.svg"} {
		if rec := read(h, p, remote, nil); rec.Code == http.StatusUnauthorized || rec.Code == http.StatusSeeOther {
			t.Errorf("%s must stay open: %d", p, rec.Code)
		}
	}
	// Through a proxy on the same computer counts as another computer.
	if rec := read(h, "/api/findings", "127.0.0.1:5555", map[string]string{"X-Forwarded-For": "203.0.113.9"}); rec.Code != http.StatusUnauthorized {
		t.Errorf("behind a proxy: %d", rec.Code)
	}
	// The engine's own computer reads as before.
	if rec := read(h, "/api/findings", "127.0.0.1:5555", nil); rec.Code != http.StatusOK {
		t.Errorf("local: %d", rec.Code)
	}
}

func TestReadAccessSettings(t *testing.T) {
	if rec := read(readRig(t, "open", false), "/api/findings", "203.0.113.9:1", nil); rec.Code != http.StatusOK {
		t.Errorf("open: %d", rec.Code)
	}
	if rec := read(readRig(t, "sign-in", false), "/api/findings", "127.0.0.1:1", nil); rec.Code != http.StatusUnauthorized {
		t.Errorf("sign-in from this computer: %d", rec.Code)
	}
	if rec := read(readRig(t, "", true), "/api/findings", "172.17.0.1:1", nil); rec.Code != http.StatusOK {
		t.Errorf("--local-console: %d", rec.Code)
	}
}

// Someone signed in with GitHub sees only findings of repositories they
// can open there, and cannot act on the others.
func TestSignedInPeopleSeeTheirRepositoriesOnly(t *testing.T) {
	rig := newAuthRig(t)
	id := findingID(t, rig.srv, "01.retry-backoff", "checkout")
	rig.gh.Repos = []ghtest.Repo{{FullName: "acme/other", Push: true}}
	rig.connect(t)
	c := rig.signIn(t)
	get := func(p string) (int, string) {
		res, err := c.Get(rig.srv.URL + p)
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		b, _ := io.ReadAll(res.Body)
		return res.StatusCode, string(b)
	}
	if _, b := get("/api/findings?view=all"); strings.Contains(b, id) {
		t.Error("a finding of demo/shop is listed for someone who cannot open demo/shop")
	}
	if code, _ := get("/api/findings/" + id); code == http.StatusOK {
		t.Error("a hidden finding must read as not found")
	}
	resp, _ := c.PostForm(rig.srv.URL+"/api/findings/"+id+"/accept", url.Values{"csrf": {csrfOf(c, rig.srv.URL)}})
	if resp.StatusCode == http.StatusOK {
		t.Error("a hidden finding must not be accepted")
	}
	resp.Body.Close()
}

func TestCanRead(t *testing.T) {
	s := &server{cfg: Config{}}
	se := &session{user: ghapp.User{Login: "dev"}, repos: map[string]ghapp.Repo{"acme/a": {FullName: "acme/a"}}}
	for repo, want := range map[string]bool{"acme/a": true, "acme/b": false, "": true, "local-svc": true, "https://gitlab.com/acme/a": false} {
		if got := s.canRead(se, repo); got != want {
			t.Errorf("%q: %v, want %v", repo, got, want)
		}
	}
}
