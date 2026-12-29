// Copyright 2026 Tomosu AI Inc and the Tomosu contributors
// SPDX-License-Identifier: AGPL-3.0-only
// Additional terms under AGPL section 7 apply: see ADDITIONAL-TERMS.md.

package ui

import (
	"io"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/tomosuai/tomosu/engine/ghapp"
	"github.com/tomosuai/tomosu/engine/ghapp/ghtest"
)

// Security review S2: push access to one repository must not let someone
// change findings in another, and a repository missing from the person's
// list is refused, even for an admin.
func TestCanWriteRefusesRepositoriesOutsideTheList(t *testing.T) {
	admins := []string{"boss"}
	s := &server{cfg: Config{GitHub: &GitHub{Admins: func() []string { return admins }}}}
	dev := &session{user: ghapp.User{Login: "dev"}, repos: map[string]ghapp.Repo{
		"acme/a":    {FullName: "acme/a", Push: true},
		"acme/read": {FullName: "acme/read", Push: false},
	}}
	boss := &session{user: ghapp.User{Login: "boss"}, repos: map[string]ghapp.Repo{
		"acme/a": {FullName: "acme/a", Push: true},
	}}
	cases := []struct {
		se   *session
		repo string
		want bool
	}{
		{dev, "acme/a", true},
		{dev, "https://github.com/acme/a.git", true},
		{dev, "git@github.com:Acme/A.git", true},
		{dev, "acme/b", false},                              // not in the list
		{dev, "acme/read", false},                           // read only
		{dev, "https://gitlab.com/acme/a", false},           // same name, other host
		{dev, "gitlab.example.com/acme/a/sub", false},       // other host
		{dev, "my-service", false},                          // local code, not an admin
		{boss, "acme/b", false},                             // admins don't widen GitHub's answer
		{boss, "https://bitbucket.org/acme/a", false},       // other host
		{boss, "my-service", true},                          // local code, admin
		{dev, "", true},                                     // no repository: push somewhere
		{&session{user: ghapp.User{Login: "x"}}, "", false}, // no push anywhere
		{&session{key: true}, "acme/b", true},               // key-unlocked browser
	}
	for _, c := range cases {
		if got := s.canWrite(c.se, c.repo); got != c.want {
			t.Errorf("%s on %q: got %v, want %v", c.se.user.Login, c.repo, got, c.want)
		}
	}
}

// GitLab sessions keep their own list: nested groups work, and a GitHub
// address with the same path is refused.
func TestCanWriteForGitLabSessions(t *testing.T) {
	s := &server{cfg: Config{}}
	se := &session{host: "gitlab", user: ghapp.User{Login: "dev"}, repos: map[string]ghapp.Repo{
		"group/sub/api": {FullName: "group/sub/api", Push: true},
	}}
	for repo, want := range map[string]bool{
		"group/sub/api":                    true,
		"https://gitlab.com/group/sub/api": true,
		"group/sub/other":                  false,
		"https://github.com/group/sub":     false,
	} {
		if got := s.canWrite(se, repo); got != want {
			t.Errorf("%q: got %v, want %v", repo, got, want)
		}
	}
}

// Security review S3: access removed on GitHub stops working for changes
// without the person loading a page, and if GitHub cannot be asked the
// change is refused rather than allowed on the old list.
func TestChangesUseCurrentAccess(t *testing.T) {
	old := permsMaxAge
	permsMaxAge = time.Nanosecond // every change re-reads the list
	t.Cleanup(func() { permsMaxAge = old })

	rig := newAuthRig(t)
	rig.gh.Repos = []ghtest.Repo{{FullName: "demo/shop", Push: true}}
	id := findingID(t, rig.srv, "01.retry-backoff", "checkout")
	rid := findingID(t, rig.srv, "24.expiry-stampede", "top_products")
	rig.connect(t)
	c := rig.signIn(t)
	csrf := csrfOf(c, rig.srv.URL)
	post := func(fid string) (int, string) {
		resp, err := c.PostForm(rig.srv.URL+"/api/findings/"+fid+"/reject", url.Values{"reason": {"false-positive"}, "csrf": {csrf}})
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		b, _ := io.ReadAll(resp.Body)
		return resp.StatusCode, string(b)
	}
	if code, b := post(id); code != http.StatusOK {
		t.Fatalf("with push access: %d %s", code, b)
	}
	// Push access removed on GitHub; the next change, straight to the API,
	// is refused.
	rig.gh.Repos = []ghtest.Repo{{FullName: "demo/shop"}}
	if code, b := post(rid); code != http.StatusUnauthorized || !strings.Contains(b, "no write access") {
		t.Fatalf("after access was removed: %d %s", code, b)
	}
	// GitHub cannot be reached: refused, never decided on the old list.
	rig.gh.Repos = []ghtest.Repo{{FullName: "demo/shop", Push: true}}
	rig.gh.Close()
	if code, b := post(rid); code != http.StatusUnauthorized || !strings.Contains(b, "could not be checked") {
		t.Fatalf("with GitHub down: %d %s", code, b)
	}
}
