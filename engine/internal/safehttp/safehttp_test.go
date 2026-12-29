// Copyright 2026 Tomosu AI Inc and the Tomosu contributors
// SPDX-License-Identifier: AGPL-3.0-only
// Additional terms under AGPL section 7 apply: see ADDITIONAL-TERMS.md.

package safehttp

import (
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
)

// catcher records what reached a server the engine never meant to talk to.
type catcher struct {
	mu      sync.Mutex
	hits    int
	headers http.Header
	body    string
}

func (c *catcher) server(t *testing.T) *httptest.Server {
	t.Helper()
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		c.mu.Lock()
		c.hits++
		c.headers = r.Header.Clone()
		c.body = string(b)
		c.mu.Unlock()
		w.Write([]byte(`{}`))
	}))
	t.Cleanup(s.Close)
	return s
}

func redirector(t *testing.T, to string, code int) *httptest.Server {
	t.Helper()
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, to+r.URL.Path, code)
	}))
	t.Cleanup(s.Close)
	return s
}

func post(t *testing.T, c *http.Client, url string) (*http.Response, error) {
	t.Helper()
	req, _ := http.NewRequest(http.MethodPost, url, strings.NewReader("SOURCE CODE"))
	req.Header.Set("x-api-key", "sk-secret")
	req.Header.Set("x-goog-api-key", "g-secret")
	req.Header.Set("PRIVATE-TOKEN", "glpat-secret")
	req.Header.Set("Authorization", "Bearer secret")
	return c.Do(req)
}

func TestSameHostRefusesEveryCrossHostRedirect(t *testing.T) {
	for _, code := range []int{301, 302, 303, 307, 308} {
		var other catcher
		evil := other.server(t)
		start := redirector(t, evil.URL, code)
		_, err := post(t, SameHost(nil), start.URL+"/v1/messages")
		var re *RedirectError
		if !errors.As(err, &re) {
			t.Fatalf("%d: want a RedirectError, got %v", code, err)
		}
		if other.hits != 0 {
			t.Fatalf("%d: the other server received %d requests (headers %v, body %q)", code, other.hits, other.headers, other.body)
		}
	}
}

func TestSameHostFollowsRedirectOnSameAddress(t *testing.T) {
	var hits int
	var key, body string
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/v1" {
			http.Redirect(w, r, "/v1/", http.StatusPermanentRedirect)
			return
		}
		b, _ := io.ReadAll(r.Body)
		hits++
		key, body = r.Header.Get("x-api-key"), string(b)
		w.Write([]byte(`{}`))
	}))
	defer s.Close()
	res, err := post(t, SameHost(nil), s.URL+"/v1")
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	if hits != 1 || key != "sk-secret" || body != "SOURCE CODE" {
		t.Fatalf("same-host redirect: hits=%d key=%q body=%q", hits, key, body)
	}
}

func TestSameHostKeepsTransportAndTimeout(t *testing.T) {
	tr := &http.Transport{}
	in := &http.Client{Transport: tr, Timeout: 7}
	out := SameHost(in)
	if out == in || out.Transport != tr || out.Timeout != 7 || out.CheckRedirect == nil {
		t.Fatalf("SameHost must return a configured copy: %+v", out)
	}
	if in.CheckRedirect != nil {
		t.Fatal("SameHost must not change the caller's client")
	}
}

func TestGuardRefusesBodyToAnotherHost(t *testing.T) {
	for _, code := range []int{307, 308} {
		var other catcher
		evil := other.server(t)
		start := redirector(t, evil.URL, code)
		_, err := post(t, Guard(nil), start.URL+"/comments")
		var re *RedirectError
		if !errors.As(err, &re) {
			t.Fatalf("%d: want a RedirectError, got %v", code, err)
		}
		if other.hits != 0 {
			t.Fatalf("%d: body re-sent to another host", code)
		}
	}
}

func TestGuardDropsCredentialsOnHostChange(t *testing.T) {
	var other catcher
	evil := other.server(t)
	start := redirector(t, evil.URL, http.StatusFound)
	req, _ := http.NewRequest(http.MethodGet, start.URL+"/archive", nil)
	req.Header.Set("PRIVATE-TOKEN", "glpat-secret")
	req.Header.Set("x-api-key", "sk-secret")
	req.Header.Set("X-Amz-Security-Token", "aws-secret")
	req.Header.Set("Authorization", "Bearer secret")
	req.Header.Set("Accept", "application/json")
	res, err := Guard(nil).Do(req)
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	if other.hits != 1 {
		t.Fatalf("a GET redirect to another host should be followed, hits=%d", other.hits)
	}
	for _, h := range []string{"Private-Token", "X-Api-Key", "X-Amz-Security-Token", "Authorization"} {
		if v := other.headers.Get(h); v != "" {
			t.Errorf("%s reached the other host: %q", h, v)
		}
	}
	if other.headers.Get("Accept") != "application/json" {
		t.Error("ordinary headers should be kept")
	}
}

func TestGuardKeepsCredentialsOnSameHost(t *testing.T) {
	var got string
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/old" {
			http.Redirect(w, r, "/new", http.StatusMovedPermanently)
			return
		}
		got = r.Header.Get("PRIVATE-TOKEN")
	}))
	defer s.Close()
	req, _ := http.NewRequest(http.MethodGet, s.URL+"/old", nil)
	req.Header.Set("PRIVATE-TOKEN", "glpat-secret")
	res, err := Guard(nil).Do(req)
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	if got != "glpat-secret" {
		t.Fatalf("same-host redirect lost the token: %q", got)
	}
}

func TestGuardRefusesDowngrade(t *testing.T) {
	var other catcher
	plain := other.server(t)
	tls := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, plain.URL+"/x", http.StatusFound)
	}))
	defer tls.Close()
	c := Guard(tls.Client())
	_, err := c.Get(tls.URL + "/start")
	var re *RedirectError
	if !errors.As(err, &re) || other.hits != 0 {
		t.Fatalf("https to http must be refused: err=%v hits=%d", err, other.hits)
	}
}

func TestSensitive(t *testing.T) {
	for _, h := range []string{"Authorization", "x-api-key", "X-Goog-Api-Key", "PRIVATE-TOKEN", "X-Amz-Date", "X-CSRF-Token", "X-Hub-Signature-256", "Cookie"} {
		if !Sensitive(h) {
			t.Errorf("%s should be sensitive", h)
		}
	}
	for _, h := range []string{"Accept", "Content-Type", "User-Agent", "X-GitHub-Api-Version"} {
		if Sensitive(h) {
			t.Errorf("%s should not be sensitive", h)
		}
	}
}
