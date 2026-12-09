// Copyright 2026 Tomosu AI Inc and the Tomosu contributors
// SPDX-License-Identifier: AGPL-3.0-only
// Additional terms under AGPL section 7 apply: see ADDITIONAL-TERMS.md.

package ui

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"regexp"
	"strings"
	"testing"

	"github.com/tomosuai/tomosu/engine/accesskeys"
	"github.com/tomosuai/tomosu/engine/internal/booktest"
)

func meOf(t *testing.T, c *http.Client, base string) map[string]any {
	t.Helper()
	var me map[string]any
	r, err := c.Get(base + "/api/auth/me")
	if err != nil {
		t.Fatal(err)
	}
	defer r.Body.Close()
	_ = json.NewDecoder(r.Body).Decode(&me)
	return me
}

func TestFirstTimeSetupWithoutAKey(t *testing.T) {
	b, _, _ := booktest.Setup(t, "../..", true)
	keys := accesskeys.Open(t.TempDir())
	h, err := Handler(Config{Recs: b, Runtime: stubRuntime{}, Token: testToken, Keys: keys})
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(h) // reached from 127.0.0.1
	defer srv.Close()

	c := browser()
	if me := meOf(t, c, srv.URL); me["setup_open"] != true || me["can_change"] != false {
		t.Fatalf("before setup: %v", me)
	}
	if !strings.Contains(get(t, srv.URL+"/unlock"), "Start setup") {
		t.Fatal("the unlock page must offer setup on this computer")
	}
	// Another web site cannot start setup in this browser.
	req, _ := http.NewRequest("POST", srv.URL+"/setup", strings.NewReader(""))
	req.Header.Set("Origin", "https://evil.example")
	if r, _ := c.Do(req); r.StatusCode != http.StatusForbidden {
		t.Fatalf("cross-site setup: %s", r.Status)
	}
	// Through a proxy (not this computer) setup is not offered.
	req, _ = http.NewRequest("POST", srv.URL+"/setup", nil)
	req.Header.Set("X-Forwarded-For", "203.0.113.9")
	c2 := browser()
	if r, _ := c2.Do(req); r.Request.URL.Query().Get("problem") == "" {
		t.Fatalf("proxied setup must be refused: %s", r.Request.URL)
	}
	// On this computer: one click, no key.
	r, _ := c.PostForm(srv.URL+"/setup", url.Values{"next": {"/settings/keys"}})
	if r.Request.URL.Path != "/settings/keys" {
		t.Fatalf("setup goes on: %s", r.Request.URL)
	}
	if me := meOf(t, c, srv.URL); me["can_change"] != true || me["user"] != "first-time setup" {
		t.Fatalf("after setup: %v", me)
	}
	// It can create an access key, shown once.
	r, _ = c.PostForm(srv.URL+"/settings/keys", url.Values{"format": {"html"}, "name": {"installer"}, "csrf": {csrfOf(c, srv.URL)}})
	page := readAll(r.Body)
	if r.StatusCode != http.StatusOK || !strings.Contains(page, `id="newkey"`) || !strings.Contains(page, "ak_") {
		t.Fatalf("create key page: %s", r.Status)
	}
	// Copying or Done folds the box away, and the page swaps its address so
	// a reload does not post again and create a second key.
	for _, want := range []string{`data-copy="newkey" data-then="newkeybox"`, `data-dismiss="newkeybox"`, `data-once="/settings/keys"`, "data-after-copy="} {
		if !strings.Contains(page, want) {
			t.Fatalf("the new key's box lacks %s", want)
		}
	}
	// With a key, setup without a key closes for everyone.
	if me := meOf(t, browser(), srv.URL); me["setup_open"] != false {
		t.Fatalf("setup must close once a key exists: %v", me)
	}
	if r, _ := browser().PostForm(srv.URL+"/setup", nil); r.Request.URL.Query().Get("problem") == "" {
		t.Fatal("setup reopened")
	}
}

func TestSetupNotFromAnotherComputer(t *testing.T) {
	b, _, _ := booktest.Setup(t, "../..", true)
	h, _ := Handler(Config{Recs: b, Runtime: stubRuntime{}, Token: testToken, Keys: accesskeys.Open(t.TempDir())})
	req := httptest.NewRequest("POST", "/setup", nil)
	req.RemoteAddr = "198.51.100.7:5555"
	w := httptest.NewRecorder()
	h.ServeHTTP(w, req)
	if loc := w.Header().Get("Location"); !strings.Contains(loc, "problem=") || len(w.Result().Cookies()) > 0 {
		t.Fatalf("remote setup: %d %s", w.Code, loc)
	}
	// A console only declared local (--local-console) does not hand out a
	// session without a key either (security review S5): it uses the
	// one-time unlock link the engine prints at start.
	h, _ = Handler(Config{Recs: b, Runtime: stubRuntime{}, Token: testToken, Keys: accesskeys.Open(t.TempDir()), LocalConsole: true, UnlockCode: "unlock-code-for-the-test"})
	req.Host = "localhost:7600"
	w = httptest.NewRecorder()
	h.ServeHTTP(w, req)
	if len(w.Result().Cookies()) > 0 {
		t.Fatalf("--local-console setup without the link: %d %s", w.Code, w.Header().Get("Location"))
	}
	link := httptest.NewRequest("GET", "/unlock/unlock-code-for-the-test", nil)
	link.RemoteAddr, link.Host = "172.17.0.1:5555", "localhost:7600"
	w = httptest.NewRecorder()
	h.ServeHTTP(w, link)
	if len(w.Result().Cookies()) == 0 {
		t.Fatalf("the unlock link must still work: %d %s", w.Code, w.Header().Get("Location"))
	}
}

// Security review S5: a web page whose own host name points at 127.0.0.1
// (DNS rebinding) gets neither first-time setup nor local reading.
func TestRebindingIsNotThisComputer(t *testing.T) {
	b, _, _ := booktest.Setup(t, "../..", true)
	hosts := []string{"tomosu.lan"}
	h, _ := Handler(Config{Recs: b, Runtime: stubRuntime{}, Token: testToken, Keys: accesskeys.Open(t.TempDir()),
		ConsoleHosts: func() []string { return hosts }})
	try := func(method, path, host string, hdr map[string]string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, path, nil)
		req.RemoteAddr, req.Host = "127.0.0.1:5555", host
		for k, v := range hdr {
			req.Header.Set(k, v)
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, req)
		return w
	}
	for _, host := range []string{"evil.example:7600", "attacker.test", "127.0.0.1.nip.io:7600", ""} {
		if w := try("POST", "/setup", host, map[string]string{"Origin": "http://" + host}); len(w.Result().Cookies()) > 0 {
			t.Errorf("setup with Host %q handed out a session", host)
		}
		if w := try("GET", "/api/findings", host, nil); w.Code != http.StatusUnauthorized {
			t.Errorf("reading with Host %q: %d", host, w.Code)
		}
	}
	for _, host := range []string{"localhost:7600", "127.0.0.1:7600", "[::1]:7600", "tomosu.lan:7600", "app.localhost"} {
		if w := try("GET", "/api/findings", host, nil); w.Code != http.StatusOK {
			t.Errorf("reading with local Host %q: %d", host, w.Code)
		}
	}
	if w := try("POST", "/setup", "localhost:7600", nil); len(w.Result().Cookies()) == 0 {
		t.Error("setup on localhost from this computer must still work")
	}
	// Forwarded through a proxy on this computer: not the person here.
	if w := try("POST", "/setup", "localhost:7600", map[string]string{"X-Forwarded-For": "203.0.113.9"}); len(w.Result().Cookies()) > 0 {
		t.Error("setup through a proxy handed out a session")
	}
}

func TestAccessKeys(t *testing.T) {
	b, _, _ := booktest.Setup(t, "../..", true)
	keys := accesskeys.Open(t.TempDir())
	h, _ := Handler(Config{Recs: b, Runtime: stubRuntime{}, Token: testToken, Keys: keys})
	srv := httptest.NewServer(h)
	defer srv.Close()
	call := func(method, path, key string, form url.Values) (*http.Response, map[string]any) {
		var body *strings.Reader
		if form != nil {
			body = strings.NewReader(form.Encode())
		} else {
			body = strings.NewReader("")
		}
		req, _ := http.NewRequest(method, srv.URL+path, body)
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		if key != "" {
			req.Header.Set("Authorization", "Bearer "+key)
		}
		r, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		var v map[string]any
		_ = json.NewDecoder(r.Body).Decode(&v)
		r.Body.Close()
		return r, v
	}
	if r, _ := call("POST", "/api/keys", "", url.Values{"name": {"CI"}}); r.StatusCode != http.StatusUnauthorized {
		t.Fatalf("anonymous create: %s", r.Status)
	}
	if r, _ := call("GET", "/api/keys", "", nil); r.StatusCode != http.StatusUnauthorized {
		t.Fatalf("anonymous list: %s", r.Status)
	}
	if r, v := call("POST", "/api/keys", testToken, url.Values{"name": {""}}); r.StatusCode != http.StatusBadRequest {
		t.Fatalf("empty name: %s %v", r.Status, v)
	}
	_, v := call("POST", "/api/keys", testToken, url.Values{"name": {"CI"}})
	secret, _ := v["key"].(string)
	id, _ := v["id"].(string)
	if !strings.HasPrefix(secret, "ak_") || id == "" {
		t.Fatalf("create: %v", v)
	}
	// The key works like the start-up key, recorded under its name.
	r, list := call("GET", "/api/keys", secret, nil)
	if r.StatusCode != http.StatusOK || strings.Contains(func() string { b, _ := json.Marshal(list); return string(b) }(), secret) {
		t.Fatalf("list with key: %s", r.Status)
	}
	if ks, _ := list["keys"].([]any); len(ks) != 1 {
		t.Fatalf("list: %v", list)
	}
	if ks := list["keys"].([]any); ks[0].(map[string]any)["hash"] != nil {
		t.Fatal("the hash must not be listed")
	}
	// It unlocks a browser once, too.
	c := browser()
	resp, _ := c.PostForm(srv.URL+"/unlock", url.Values{"key": {secret}, "next": {"/findings"}})
	if resp.Request.URL.Path != "/findings" || meOf(t, c, srv.URL)["user"] != "key: CI" {
		t.Fatalf("unlock with access key: %s %v", resp.Request.URL, meOf(t, c, srv.URL))
	}
	if !strings.Contains(get(t, srv.URL+"/settings/keys"), "Only admins") {
		t.Fatal("the keys page must not list keys to visitors")
	}
	// Revoked: it stops working at once.
	if r, _ := call("DELETE", "/api/keys/"+id, testToken, nil); r.StatusCode != http.StatusOK {
		t.Fatalf("revoke: %s", r.Status)
	}
	if r, _ := call("GET", "/api/keys", secret, nil); r.StatusCode != http.StatusUnauthorized {
		t.Fatalf("revoked key still works: %s", r.Status)
	}
	if me := meOf(t, c, srv.URL); me["can_change"] != false {
		t.Fatalf("a browser unlocked with a revoked key must lock: %v", me)
	}
	if r, _ := call("DELETE", "/api/keys/"+id, testToken, nil); r.StatusCode != http.StatusNotFound {
		t.Fatalf("revoke twice: %s", r.Status)
	}
}

func TestNoInlineScriptsTheSecurityPolicyWouldBlock(t *testing.T) {
	// The console forbids inline scripts (script-src 'self'), so an
	// onclick= in a page silently does nothing: the Copy button on a new
	// key did exactly that.
	for _, f := range []string{"keys.go", "auth.go", "pages.go", "scan.go", "recs.go", "dashboard.go", "ghstatus.go", "unlock.go", "layout.go"} {
		b, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		if m := regexp.MustCompile(` on(click|change|submit|input|load)="`).Find(b); m != nil {
			t.Errorf("%s has an inline handler %q; use a data- attribute and static/console.js", f, m)
		}
	}
}

// Review C7: a read key reads but changes nothing; a write key acts on
// findings but cannot manage keys or settings.
func TestKeyScopesInTheConsole(t *testing.T) {
	b, _, _ := booktest.Setup(t, "../..", true)
	keys := accesskeys.Open(t.TempDir())
	h, _ := Handler(Config{Recs: b, Runtime: stubRuntime{}, Token: testToken, Keys: keys})
	srv := httptest.NewServer(h)
	defer srv.Close()
	readKey, _, _ := keys.CreateWith("viewer", "t", accesskeys.ScopeRead, nil)
	writeKey, _, _ := keys.CreateWith("ci", "t", accesskeys.ScopeWrite, nil)
	id := findingID(t, srv, "01.retry-backoff", "checkout")
	do := func(method, path, key string, form url.Values) int {
		req, _ := http.NewRequest(method, srv.URL+path, strings.NewReader(form.Encode()))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		req.Header.Set("Authorization", "Bearer "+key)
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		return resp.StatusCode
	}
	if c := do("GET", "/api/findings", readKey, nil); c != http.StatusOK {
		t.Errorf("read key reading: %d", c)
	}
	if c := do("POST", "/api/findings/"+id+"/reject", readKey, url.Values{"reason": {"false-positive"}}); c == http.StatusOK {
		t.Error("a read key must not reject findings")
	}
	if c := do("POST", "/api/keys", writeKey, url.Values{"name": {"sneaky"}}); c == http.StatusOK {
		t.Error("a write key must not create keys")
	}
	if c := do("GET", "/api/keys", writeKey, nil); c == http.StatusOK {
		t.Error("a write key must not list keys")
	}
	if c := do("POST", "/api/findings/"+id+"/reject", writeKey, url.Values{"reason": {"false-positive"}}); c != http.StatusOK {
		t.Errorf("a write key rejects findings: %d", c)
	}
	if c := do("POST", "/api/keys", testToken, url.Values{"name": {"ok"}, "scope": {"read"}, "expires": {"30d"}}); c != http.StatusOK && c != http.StatusCreated {
		t.Errorf("the start-up key creates scoped keys: %d", c)
	}
}
