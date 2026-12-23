// Copyright 2026 Tomosu AI Inc and the Tomosu contributors
// SPDX-License-Identifier: AGPL-3.0-only
// Additional terms under AGPL section 7 apply: see ADDITIONAL-TERMS.md.

package ui

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/tomosuai/tomosu/engine/book"
	"github.com/tomosuai/tomosu/engine/finding"
	"github.com/tomosuai/tomosu/engine/ghapp"
	"github.com/tomosuai/tomosu/engine/ghapp/ghtest"
	"github.com/tomosuai/tomosu/engine/ghscan"
	"github.com/tomosuai/tomosu/engine/internal/booktest"
)

// scanRig is a console with one earlier and one newest scan of each of:
// a public repository nobody installed the app on, the signed-in person's own
// private one, and somebody else's private one.
func scanRig(t *testing.T) (*authRig, *ghscan.Store) {
	t.Helper()
	scans := ghscan.OpenStore(t.TempDir())
	b, _, _ := booktest.SetupWith(t, "../..", true, func(c *book.Config) { c.Branches = scans.Findings })
	t0 := time.Now().Add(-3 * time.Hour)
	for _, x := range []struct{ repo, vis string }{{"else/open", "public"}, {"acme/mine", "private"}, {"else/secret", "private"}} {
		for i := 0; i < 2; i++ {
			if err := scans.Put(ghscan.Scan{Repo: x.repo, Branch: "main", At: t0.Add(time.Duration(i) * time.Hour), By: "octo", Visibility: x.vis,
				Findings: []finding.Finding{{ID: "fb-" + strings.ReplaceAll(x.repo, "/", "-"), CheckID: "01.external-call-timeouts", CheckVersion: 1, Category: "01",
					Origin: finding.OriginPreMerge, Weight: 0.8, Risk: "Waits forever.",
					Location: finding.Location{Repo: x.repo, File: "app.py", StartLine: 4, Symbol: "pay", Branch: "main"},
					Fix:      &finding.Fix{Kind: finding.FixGuidance, Guidance: "Add a timeout."}}}}); err != nil {
				t.Fatal(err)
			}
		}
	}
	gh := ghtest.New()
	t.Cleanup(gh.Close)
	rig := &authRig{gh: gh, store: ghapp.OpenStore(t.TempDir())}
	h, err := Handler(Config{Recs: b, Runtime: stubRuntime{}, Token: testToken, Branches: &testScanner{gh: gh, store: scans},
		GitHub: &GitHub{Store: rig.store, Hosts: gh.Hosts, Admins: func() []string { return nil }}})
	if err != nil {
		t.Fatal(err)
	}
	rig.srv = httptest.NewServer(h)
	t.Cleanup(rig.srv.Close)
	return rig, scans
}

// Signed in, View and Report open for the person's own private repository and
// for any public one, and for nobody else's private one.
func TestSignedInViewAndReportOfScans(t *testing.T) {
	rig, scans := scanRig(t)
	rig.gh.Repos = []ghtest.Repo{{FullName: "acme/mine", Push: true, Private: true}, {FullName: "else/open", NoApp: true}, {FullName: "else/secret", Private: true, NoApp: true}}
	rig.connect(t)
	c := rig.signIn(t)
	fetch := func(p string) (int, string) {
		t.Helper()
		r, err := c.Get(rig.srv.URL + p)
		if err != nil {
			t.Fatal(err)
		}
		defer r.Body.Close()
		return r.StatusCode, readAll(r.Body)
	}
	for repo, want := range map[string]bool{"else/open": true, "acme/mine": true, "else/secret": false} {
		id := "fb-" + strings.ReplaceAll(repo, "/", "-")
		q := url.Values{"repo": {repo}, "branch": {"main"}}.Encode()
		_, page := fetch("/findings?" + q)
		if got := strings.Contains(page, `href="/findings/`+id+`"`); got != want {
			t.Errorf("%s on Findings: %v, want %v", repo, got, want)
		}
		if got := strings.Contains(page, "that sign-in does not reach"); got == want {
			t.Errorf("%s: the empty page must say why, and only then", repo)
		}
		if code, _ := fetch("/findings/" + id); (code == http.StatusOK) != want {
			t.Errorf("%s finding page: %d, want visible %v", repo, code, want)
		}
		for _, sc := range scans.List() {
			if sc.Repo != repo {
				continue
			}
			for _, p := range []string{"/scan/report?id=", "/scan/findings?id="} {
				if code, _ := fetch(p + sc.ID); (code == http.StatusOK) != want {
					t.Errorf("%s %s: %d, want visible %v", repo, p, code, want)
				}
			}
		}
		if code, _ := fetch("/scan/report?" + q); (code == http.StatusOK) != want {
			t.Errorf("%s report by name: %d, want visible %v", repo, code, want)
		}
		for _, p := range []string{"/scan", "/api/scans"} {
			if _, body := fetch(p); strings.Contains(body, repo) != want {
				t.Errorf("%s listed on %s: want %v", repo, p, want)
			}
		}
	}
	// Seeing a public repository's findings is not permission to act on them.
	r, err := c.PostForm(rig.srv.URL+"/api/findings/fb-else-open/reject", url.Values{"csrf": {csrfOf(c, rig.srv.URL)}})
	if err != nil {
		t.Fatal(err)
	}
	r.Body.Close()
	if r.StatusCode != http.StatusUnauthorized {
		t.Errorf("rejecting a finding of a repository without write access: %d", r.StatusCode)
	}
}

// Without a sign-in, on the engine's own computer, everything shows as before.
func TestLocalReaderSeesEveryScan(t *testing.T) {
	rig, _ := scanRig(t)
	for _, repo := range []string{"else/open", "acme/mine", "else/secret"} {
		if page := get(t, rig.srv.URL+"/findings?branch=main&repo="+url.QueryEscape(repo)); !strings.Contains(page, "1 matching finding<") {
			t.Errorf("%s is hidden from the engine's own computer", repo)
		}
	}
}

func publicServer(t *testing.T, scans ...ghscan.Scan) (*server, *ghtest.Fake, context.Context) {
	t.Helper()
	gh := ghtest.New()
	t.Cleanup(gh.Close)
	store := ghscan.OpenStore(t.TempDir())
	for _, sc := range scans {
		if err := store.Put(sc); err != nil {
			t.Fatal(err)
		}
	}
	s := &server{cfg: Config{Branches: &testScanner{gh: gh, store: store}, GitHub: &GitHub{Hosts: gh.Hosts}}}
	return s, gh, context.WithValue(context.Background(), readFilterKey{}, &reader{s: s, se: &session{user: ghapp.User{Login: "dev"}}})
}

func (s *server) forgetPublicAge() {
	for k, a := range s.public.m {
		a.next = time.Time{}
		s.public.m[k] = a
	}
}

// A repository made private after its scan is hidden once GitHub says so, and
// an outage neither hides a public one nor brings a private one back.
func TestPublicIsAskedAgain(t *testing.T) {
	s, gh, ctx := publicServer(t, ghscan.Scan{Repo: "else/open", Branch: "main", At: time.Now(), Visibility: "public"})
	gh.Repos = []ghtest.Repo{{FullName: "else/open"}}
	if !s.publicScanned(ctx, "Else/Open") {
		t.Fatal("a public repository's scan is hidden")
	}
	gh.Repos[0].Private = true
	if !s.publicScanned(ctx, "else/open") {
		t.Fatal("a fresh answer is used without asking again")
	}
	s.forgetPublicAge()
	if s.publicScanned(ctx, "else/open") {
		t.Fatal("made private, its scan must be hidden")
	}
	gh.Close()
	s.forgetPublicAge()
	if s.publicScanned(ctx, "else/open") {
		t.Fatal("GitHub out of reach must not show it again")
	}
}

func TestPublicWhenGitHubCannotAnswer(t *testing.T) {
	s, gh, ctx := publicServer(t, ghscan.Scan{Repo: "else/open", Branch: "main", At: time.Now(), Visibility: "public"})
	gh.Close()
	if !s.publicScanned(ctx, "else/open") {
		t.Fatal("GitHub out of reach: the scan's own answer stands")
	}
}

// The exception is only for what a scan of a public GitHub repository found.
func TestPublicScanKeepsOtherFindingsHidden(t *testing.T) {
	now := time.Now()
	_, gh, ctx := publicServer(t,
		ghscan.Scan{Repo: "else/open", Branch: "main", At: now, Visibility: "public"},
		ghscan.Scan{Repo: "else/twin", Branch: "main", At: now, Visibility: "public"},
		ghscan.Scan{Repo: "else/twin", Branch: "main", At: now.Add(-time.Hour), Visibility: "private", Host: "gitlab"},
		ghscan.Scan{Repo: "else/old", Branch: "main", At: now})
	gh.Repos = []ghtest.Repo{{FullName: "else/open"}, {FullName: "else/twin"}, {FullName: "else/old"}, {FullName: "else/never"}}
	for _, x := range []struct {
		repo, branch string
		want         bool
	}{
		{"else/open", "main", true},
		{"else/open", "", false},      // from a code index: may hold production evidence
		{"else/twin", "main", false},  // the same name on GitLab
		{"else/old", "main", false},   // scanned before visibility was recorded
		{"else/never", "main", false}, // never scanned
	} {
		it := &book.Item{Finding: finding.Finding{Location: finding.Location{Repo: x.repo, Branch: x.branch}}}
		if got := readable(ctx, it); got != x.want {
			t.Errorf("%s at %q: %v, want %v", x.repo, x.branch, got, x.want)
		}
	}
}
