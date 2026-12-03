// Copyright 2026 Tomosu AI Inc and the Tomosu contributors
// SPDX-License-Identifier: AGPL-3.0-only
// Additional terms under AGPL section 7 apply: see ADDITIONAL-TERMS.md.

package ui

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/tomosuai/tomosu/engine/internal/booktest"
)

func TestUnlockOnceThenNoKeyInForms(t *testing.T) {
	b, _, _ := booktest.Setup(t, "../..", true)
	h, err := Handler(Config{Recs: b, Runtime: stubRuntime{}, Token: testToken, UnlockCode: "one-time-code-0123456789"})
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(h)
	defer srv.Close()
	id := findingID(t, srv, "01.retry-backoff", "checkout")

	if page := get(t, srv.URL+"/findings"); strings.Contains(page, `name="token"`) {
		t.Fatal("forms must not ask for the key any more")
	}
	// Locked: a change is refused and says how to unlock.
	resp, _ := http.PostForm(srv.URL+"/api/findings/"+id+"/accept", nil)
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("locked accept: %s", resp.Status)
	}
	// A wrong key does not unlock.
	c := browser()
	resp, _ = c.PostForm(srv.URL+"/unlock", url.Values{"key": {"nope-nope-nope-nope"}, "next": {"/findings"}})
	if resp.Request.URL.Query().Get("problem") == "" {
		t.Fatal("wrong key")
	}
	// The right key unlocks the browser; changes then need no key.
	resp, _ = c.PostForm(srv.URL+"/unlock", url.Values{"key": {testToken}, "next": {"/findings"}})
	if resp.Request.URL.Path != "/findings" {
		t.Fatalf("unlock goes to next: %s", resp.Request.URL)
	}
	var me map[string]any
	r, _ := c.Get(srv.URL + "/api/auth/me")
	json.NewDecoder(r.Body).Decode(&me)
	if me["can_change"] != true || me["unlocked"] != true {
		t.Fatalf("me: %v", me)
	}
	resp, _ = c.PostForm(srv.URL+"/api/findings/"+id+"/accept", url.Values{"csrf": {csrfOf(c, srv.URL)}})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("unlocked accept: %s", resp.Status)
	}
	// The printed one-time link works once.
	c2 := browser()
	resp, _ = c2.Get(srv.URL + "/unlock/one-time-code-0123456789?next=/audit")
	if resp.Request.URL.Path != "/audit" {
		t.Fatalf("link: %s", resp.Request.URL)
	}
	resp, _ = browser().Get(srv.URL + "/unlock/one-time-code-0123456789")
	if resp.Request.URL.Query().Get("problem") == "" {
		t.Fatal("a used link must not work again")
	}
	// Scripts can ask for a fresh link with the key.
	req, _ := http.NewRequest("POST", srv.URL+"/api/unlock-link", nil)
	req.Header.Set("Authorization", "Bearer "+testToken)
	r, _ = http.DefaultClient.Do(req)
	var link map[string]any
	json.NewDecoder(r.Body).Decode(&link)
	if p, _ := link["path"].(string); !strings.HasPrefix(p, "/unlock/") {
		t.Fatalf("unlock-link: %v", link)
	}
	// Next must stay on this site.
	resp, _ = browser().PostForm(srv.URL+"/unlock", url.Values{"key": {testToken}, "next": {"//evil.example"}})
	if resp.Request.URL.Host != strings.TrimPrefix(srv.URL, "http://") {
		t.Fatalf("open redirect: %s", resp.Request.URL)
	}
}

func TestFindingsListSeverityAndPages(t *testing.T) {
	b, _, _ := booktest.Setup(t, "../..", true)
	h, _ := Handler(Config{Recs: b, Runtime: stubRuntime{}, Token: testToken})
	srv := httptest.NewServer(h)
	defer srv.Close()
	page := get(t, srv.URL+"/findings")
	for _, want := range []string{`class="sev `, "Critical", "High", `aria-label="Accept"`, `aria-label="Reject"`} {
		if !strings.Contains(page, want) {
			t.Errorf("list lacks %q", want)
		}
	}
	var api struct {
		Findings []struct {
			Severity string `json:"severity"`
		} `json:"findings"`
	}
	json.Unmarshal([]byte(get(t, srv.URL+"/api/findings")), &api)
	for _, f := range api.Findings {
		if f.Severity != "Critical" && f.Severity != "High" && f.Severity != "Low" {
			t.Fatalf("severity %q", f.Severity)
		}
	}
	low := get(t, srv.URL+"/findings?sev=low")
	if strings.Contains(low, `class="sev critical"`) || strings.Contains(low, `class="sev high"`) {
		t.Fatal("the severity filter keeps only that severity")
	}
}

func TestPaginate(t *testing.T) {
	p := paginate(url.Values{"view": {"open"}, "page": {"3"}}, "page", 95, 20)
	if p.Page != 3 || p.Pages != 5 || p.From != 40 || p.To != 60 || !strings.Contains(p.Next, "page=4") || !strings.Contains(p.Next, "view=open") {
		t.Fatalf("%+v", p)
	}
	if q := paginate(url.Values{"page": {"99"}}, "page", 5, 20); q.Page != 1 || q.Pages != 1 || q.Next != "" {
		t.Fatalf("%+v", q)
	}
}
