// Copyright 2026 Tomosu AI Inc and the Tomosu contributors
// SPDX-License-Identifier: AGPL-3.0-only
// Additional terms under AGPL section 7 apply: see ADDITIONAL-TERMS.md.

package ui

import (
	"encoding/json"
	"github.com/tomosuai/tomosu/engine/ghapp/ghtest"
	"io"
	"net/http"
	"net/url"
	"strings"
	"testing"
)

func cookieValue(c *http.Client, u, name string) string {
	pu, _ := url.Parse(u)
	for _, k := range c.Jar.Cookies(pu) {
		if k.Name == name {
			return k.Value
		}
	}
	return ""
}

func postJSON(t *testing.T, u string, form url.Values, hdr map[string]string) (int, map[string]any) {
	t.Helper()
	req, _ := http.NewRequest(http.MethodPost, u, strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Accept", "application/json")
	for k, v := range hdr {
		req.Header.Set(k, v)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	var out map[string]any
	_ = json.NewDecoder(resp.Body).Decode(&out)
	return resp.StatusCode, out
}

// A terminal signs in through the engine: it gets a session of its own,
// once, the browser that approved it keeps its own, and the terminal's
// session then acts like the console (changes need its anti-forgery value).
func TestTerminalSignInThroughTheEngine(t *testing.T) {
	rig := newAuthRig(t)
	rig.connect(t)

	// Hosts that are not connected, or unknown, are refused up front.
	if code, out := postJSON(t, rig.srv.URL+"/api/cli/login/start", url.Values{"host": {"gitlab"}}, nil); code != http.StatusConflict || !strings.Contains(out["error"].(string), "connect gitlab") {
		t.Fatalf("gitlab not connected: %d %v", code, out)
	}
	if code, _ := postJSON(t, rig.srv.URL+"/api/cli/login/start", url.Values{"host": {"svn"}}, nil); code != http.StatusBadRequest {
		t.Fatalf("unknown host should be refused, got %d", code)
	}

	code, start := postJSON(t, rig.srv.URL+"/api/cli/login/start", url.Values{"host": {"github"}}, nil)
	if code != http.StatusOK {
		t.Fatalf("start: %d %v", code, start)
	}
	device, user, verify := start["device_code"].(string), start["user_code"].(string), start["verify_url"].(string)
	if len(device) < 40 || len(user) != 9 || !strings.HasPrefix(verify, rig.srv.URL+"/cli/login?code=") {
		t.Fatalf("start answer: %v", start)
	}
	if _, out := postJSON(t, rig.srv.URL+"/api/cli/login/poll", url.Values{"device_code": {device}}, nil); out["status"] != "pending" {
		t.Fatalf("before the sign-in the terminal waits, got %v", out)
	}

	// The person, already signed in to the console in a browser, opens the page.
	rig.gh.Repos = []ghtest.Repo{{FullName: "demo/shop", Push: true}} // the findings' repository
	bc := rig.signIn(t)
	before := cookieValue(bc, rig.srv.URL, sessionCookie)
	resp, err := bc.Get(verify)
	if err != nil {
		t.Fatal(err)
	}
	page, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if !strings.Contains(string(page), user) || !strings.Contains(string(page), "Continue with GitHub") {
		t.Fatalf("the page shows the code and the way on: %s", page)
	}
	link := htmlUnescape(between(string(page), `class="btn" href="`, `"`))
	resp, err = bc.Get(rig.srv.URL + link)
	if err != nil {
		t.Fatal(err)
	}
	page, _ = io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.Request.URL.Path != cliLoginDonePath || !strings.Contains(string(page), "Your terminal is signed in") {
		t.Fatalf("after GitHub the browser lands on the done page, got %s: %s", resp.Request.URL, page)
	}
	if after := cookieValue(bc, rig.srv.URL, sessionCookie); after != before || after == "" {
		t.Fatal("the browser keeps its own session")
	}

	code, done := postJSON(t, rig.srv.URL+"/api/cli/login/poll", url.Values{"device_code": {device}}, nil)
	sess, csrf := done["session"].(string), done["csrf"].(string)
	if code != http.StatusOK || done["status"] != "done" || sess == "" || sess == before || done["host"] != "github" || done["login"] == "" {
		t.Fatalf("poll after sign-in: %d %v", code, done)
	}
	if code, _ := postJSON(t, rig.srv.URL+"/api/cli/login/poll", url.Values{"device_code": {device}}, nil); code != http.StatusGone {
		t.Fatalf("the session is handed out once, got %d", code)
	}

	// The terminal's session works like the console's, with its own anti-forgery value.
	req, _ := http.NewRequest(http.MethodGet, rig.srv.URL+"/api/auth/me", nil)
	req.AddCookie(&http.Cookie{Name: sessionCookie, Value: sess})
	resp, err = http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	var me map[string]any
	_ = json.NewDecoder(resp.Body).Decode(&me)
	resp.Body.Close()
	if me["signed_in"] != true || me["user"] != done["login"] {
		t.Fatalf("the terminal is signed in as the person: %v", me)
	}
	id := findingID(t, rig.srv, "24.expiry-stampede", "top_products")
	cookie := sessionCookie + "=" + sess
	if code, _ := postJSON(t, rig.srv.URL+"/api/findings/"+id+"/reject", url.Values{"reason": {"false-positive"}}, map[string]string{"Cookie": cookie}); code != http.StatusUnauthorized {
		t.Fatalf("a change without the anti-forgery value is refused, got %d", code)
	}
	if code, out := postJSON(t, rig.srv.URL+"/api/findings/"+id+"/reject", url.Values{"reason": {"false-positive"}}, map[string]string{"Cookie": cookie, "X-CSRF-Token": csrf}); code != http.StatusOK {
		t.Fatalf("a change with it works: %d %v", code, out)
	}

	// Signing the terminal out answers in JSON and ends only its session.
	if code, _ := postJSON(t, rig.srv.URL+"/auth/logout", url.Values{}, map[string]string{"Cookie": cookie, "X-CSRF-Token": csrf}); code != http.StatusOK {
		t.Fatalf("logout from a terminal answers JSON, got %d", code)
	}
	if rig.srvSession(sess) {
		t.Fatal("the terminal's session ended")
	}
	if !rig.srvSessionOf(bc) {
		t.Fatal("the browser is still signed in")
	}

	// An unknown or used code says so.
	resp, _ = bc.Get(rig.srv.URL + "/cli/login?code=" + url.QueryEscape(user))
	page, _ = io.ReadAll(resp.Body)
	resp.Body.Close()
	if !strings.Contains(string(page), "unknown, expired or already used") {
		t.Fatalf("a used code is refused: %s", page)
	}
}

func (rig *authRig) srvSession(id string) bool {
	req, _ := http.NewRequest(http.MethodGet, rig.srv.URL+"/api/auth/me", nil)
	req.AddCookie(&http.Cookie{Name: sessionCookie, Value: id})
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return false
	}
	defer resp.Body.Close()
	var me map[string]any
	_ = json.NewDecoder(resp.Body).Decode(&me)
	return me["signed_in"] == true
}

func (rig *authRig) srvSessionOf(c *http.Client) bool {
	return rig.srvSession(cookieValue(c, rig.srv.URL, sessionCookie))
}

// Console actions that answer a browser with a redirect answer a terminal
// with JSON, and browsers exactly as before.
func TestRedirectActionsAnswerJSON(t *testing.T) {
	rig := newAuthRig(t)
	code, out := postJSON(t, rig.srv.URL+"/auth/logout", url.Values{}, nil)
	if code != http.StatusOK {
		t.Fatalf("JSON answer for a redirect action: %d %v", code, out)
	}
	c := browser()
	c.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	resp, err := c.PostForm(rig.srv.URL+"/auth/logout", url.Values{})
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusSeeOther {
		t.Fatalf("a browser still gets the redirect, got %d", resp.StatusCode)
	}
}
