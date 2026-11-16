package ui

import (
	"html"
	"regexp"
	"strings"
	"testing"
)

// PRI is a locked preview: a partly filled ring with a blurred sample,
// the three bands and the way to unlock it, never a real score.
func TestPRIPreviewIsLocked(t *testing.T) {
	srv, _ := recsServer(t)
	repo := firstRepo(t, srv)
	if all := get(t, srv.URL+"/findings"); !strings.Contains(all, `class="pricard"`) || strings.Contains(all, `class="prifor"`) {
		t.Error("with no repository chosen the card is still there, locked, naming none")
	}
	page := get(t, srv.URL+"/findings?repo="+repo)
	for _, want := range []string{`class="pricard"`, "Fragile", "Good", "Reliable", "Locked", `class="priblur" aria-hidden="true"`, `href="/pri?`} {
		if !strings.Contains(page, want) {
			t.Errorf("findings page lacks %q", want)
		}
	}
	pri := get(t, srv.URL+"/pri?for="+repo)
	for _, want := range []string{"Production Reliability Index", "Continue with Google", "Continue with GitHub", "not open yet", repo} {
		if !strings.Contains(pri, want) {
			t.Errorf("PRI page lacks %q", want)
		}
	}
	if strings.Contains(pri, `href="https://cloud.example.invalid`) {
		t.Error("with the placeholder cloud address the sign-up buttons are not links")
	}
}

func TestPRIColumnOnRuntime(t *testing.T) {
	h, err := Handler(Config{Runtime: reportRuntime{}, Token: testToken})
	if err != nil {
		t.Fatal(err)
	}
	page := getPage(t, h, "/runtime")
	if !strings.Contains(page, "<th>Code index</th><th>PRI</th>") || !strings.Contains(page, `class="primini"`) {
		t.Fatal("Runtime has a locked PRI column next to Code index")
	}
	svc := getPage(t, h, "/services/7")
	if !strings.Contains(svc, `class="pricard"`) {
		t.Fatal("the service page shows the PRI card")
	}
}

// The PRI card is on the Findings page for a repository, for a branch and for
// all findings, and its Back button returns to the view it was opened from.
func TestPRICardSurvivesTheRoundTrip(t *testing.T) {
	srv, _ := recsServer(t)
	repo := firstRepo(t, srv)
	for _, from := range []string{"/findings", "/findings?repo=" + repo, "/findings?repo=" + repo + "&branch=main&done=scanned&n=3"} {
		page := get(t, srv.URL+from)
		m := regexp.MustCompile(`href="(/pri\?[^"]*)"`).FindStringSubmatch(page)
		if m == nil {
			t.Fatalf("%s has no PRI card", from)
		}
		pri := get(t, srv.URL+html.UnescapeString(m[1]))
		b := regexp.MustCompile(`<p><a href="([^"]*)">← Back`).FindStringSubmatch(pri)
		if b == nil {
			t.Fatalf("%s: the PRI page has no Back link", from)
		}
		back := html.UnescapeString(b[1])
		if strings.Contains(back, "done=") || !strings.Contains(get(t, srv.URL+back), `class="pricard"`) {
			t.Errorf("%s: Back goes to %s, which must show the card and no one-time banner", from, back)
		}
		if strings.Contains(from, "branch=main") && !strings.Contains(back, "branch=main") {
			t.Errorf("Back must keep the branch, got %s", back)
		}
	}
	// No back address: Findings, not the dashboard.
	if pri := get(t, srv.URL+"/pri"); !strings.Contains(pri, `href="/findings"`) {
		t.Error("with no back address Back goes to Findings")
	}
}
