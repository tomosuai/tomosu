package ui

import (
	"strings"
	"testing"
)

// PRI is a locked preview: a partly filled ring with a blurred sample,
// the three bands and the way to unlock it, never a real score.
func TestPRIPreviewIsLocked(t *testing.T) {
	srv, _ := recsServer(t)
	repo := firstRepo(t, srv)
	if strings.Contains(get(t, srv.URL+"/findings"), `class="pricard"`) {
		t.Error("the PRI card is per repository: none without one chosen")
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
