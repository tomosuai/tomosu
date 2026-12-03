// Copyright 2026 Tomosu AI Inc and the Tomosu contributors
// SPDX-License-Identifier: AGPL-3.0-only
// Additional terms under AGPL section 7 apply: see ADDITIONAL-TERMS.md.

package main

import (
	"bytes"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"strings"
	"testing"
	"time"
)

// The terminal keeps one session per engine, readable only by this user,
// and sends it the way the console does: the session cookie, and the
// anti-forgery value on every request. A key given with --token wins.
func TestTerminalSessionIsSentLikeTheConsoles(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("TOMOSU_UI_TOKEN", "")
	var cookie, csrf, bearer string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		cookie, csrf, bearer = "", r.Header.Get("X-CSRF-Token"), r.Header.Get("Authorization")
		if c, err := r.Cookie("eng_session"); err == nil {
			cookie = c.Value
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"message":"ok"}`))
	}))
	defer srv.Close()

	if newEngineClient(srv.URL, "").signedIn() {
		t.Fatal("no session stored yet")
	}
	if err := putEngineSession(srv.URL+"/", engineSession{Session: "s1", CSRF: "c1", Host: "gitlab", Login: "ana", Expires: time.Now().Add(time.Hour)}); err != nil {
		t.Fatal(err)
	}
	fi, err := os.Stat(engineSessionsPath())
	if err != nil || fi.Mode().Perm() != 0o600 {
		t.Fatalf("the sessions file is private to this user: %v %v", fi.Mode().Perm(), err)
	}
	c := newEngineClient(strings.ToUpper(srv.URL[:4])+srv.URL[4:], "")
	if !c.signedIn() {
		t.Fatal("the session is found whatever the case of the address")
	}
	var resp map[string]any
	if err := c.post("/x", url.Values{}, &resp); err != nil {
		t.Fatal(err)
	}
	if cookie != "s1" || csrf != "c1" || bearer != "" {
		t.Fatalf("session sent as the console sends it: cookie %q csrf %q bearer %q", cookie, csrf, bearer)
	}
	if err := newEngineClient(srv.URL, "key-123").get("/x", &resp); err != nil {
		t.Fatal(err)
	}
	if bearer != "Bearer key-123" || cookie != "" {
		t.Fatalf("a key given wins over the session: bearer %q cookie %q", bearer, cookie)
	}

	// An expired session is not used.
	_ = putEngineSession(srv.URL, engineSession{Session: "old", Expires: time.Now().Add(-time.Minute)})
	if newEngineClient(srv.URL, "").signedIn() {
		t.Fatal("an expired session is not used")
	}

	// logout --engine forgets it here (and asks the engine to end it).
	_ = putEngineSession(srv.URL, engineSession{Session: "s2", CSRF: "c2", Host: "github", Login: "ana", Expires: time.Now().Add(time.Hour)})
	var out bytes.Buffer
	if err := run([]string{"logout", "--engine", srv.URL}, &out, &out); err != nil {
		t.Fatalf("logout: %v (%s)", err, out.String())
	}
	if _, ok := engineSessionFor(srv.URL); ok || !strings.Contains(out.String(), "Signed out of") {
		t.Fatalf("logout forgets the session: %s", out.String())
	}
}
