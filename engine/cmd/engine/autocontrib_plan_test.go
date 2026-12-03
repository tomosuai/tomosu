// Copyright 2026 Tomosu AI Inc and the Tomosu contributors
// SPDX-License-Identifier: AGPL-3.0-only
// Additional terms under AGPL section 7 apply: see ADDITIONAL-TERMS.md.

package main

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/tomosuai/tomosu/engine/ui"
)

func planDrafts() []ui.ContributionDraft {
	diff := "--- a/app.py\n+++ b/app.py\n@@ -1,4 +1,4 @@\n def load(self, key):\n-    return value if expires > time.time() else None\n+    return value if expires > time.monotonic() else None\n"
	return []ui.ContributionDraft{
		// The engine had no copy of the code: nothing but the marker comment.
		{Source: "finding:f-empty", Kind: "negative-example", Title: "False positive: 01.timeout", Body: "safe",
			Files: map[string]string{"contributions/01.timeout/tests/negative/f-empty.py": "# Replace names before sending.\n# (The engine has no source folder for this repository; paste a minimal example here.)\n"}},
		// The same, but the accepted change gives the code back.
		{Source: "finding:f-a", Kind: "candidate-rule", Title: "New rule: Cache expiry uses wall clock (17.cache-expiry-uses-wall-clock)", Body: "The change that was accepted:\n\n" + diff,
			Files: map[string]string{"contributions/17.cache-expiry-uses-wall-clock/check.yaml": "id: 17.cache-expiry-uses-wall-clock\ntier: unassigned\n",
				"contributions/17.cache-expiry-uses-wall-clock/tests/positive/example.py": "# Replace names\n"}},
		// The same rule proposed under another name.
		{Source: "rule:17.proposed-cache-expiry-uses-wall-clock", Kind: "rule", Title: "New rule: Cache expiry uses wall clock (17.proposed-cache-expiry-uses-wall-clock)", Body: "b",
			Files: map[string]string{"contributions/17.proposed-cache-expiry-uses-wall-clock/check.yaml": "id: 17.proposed-cache-expiry-uses-wall-clock\ntier: pro\n",
				"contributions/17.proposed-cache-expiry-uses-wall-clock/tests/positive/example1.py": "import time\nok = expires > time.time()\n"}},
	}
}

// The plan leaves out what has no example, rebuilds an example from the
// accepted change, and merges the same rule proposed twice.
func TestPlanBatchDecides(t *testing.T) {
	c := &console{dataDir: t.TempDir()}
	pl, err := c.PlanBatch(context.Background(), planDrafts(), "dev", nil)
	if err != nil {
		t.Fatal(err)
	}
	if pl.Send != 1 || pl.Merge != 1 || pl.Leave != 1 {
		t.Fatalf("decisions: %+v", pl.Items)
	}
	for _, it := range pl.Items {
		switch it.Source {
		case "finding:f-empty":
			if it.Decision != "leave" || !strings.Contains(it.Reason, "no code example") {
				t.Errorf("empty example: %+v", it)
			}
		case "rule:17.proposed-cache-expiry-uses-wall-clock":
			if it.Decision != "merge" || it.Into == "" {
				t.Errorf("duplicate: %+v", it)
			}
		}
	}
	if c.ContribPlan(pl.ID) == nil {
		t.Fatal("the plan is kept for Apply plan")
	}
	// Without a GitHub token: links short enough for GitHub.
	parts, note, err := c.ApplyBatch(context.Background(), pl.ID, nil, "Dev One <dev@example.com>", "Dev", "dev", "", nil)
	if err != nil || len(parts) != 1 || parts[0].Pull || !strings.Contains(note, "Sign in with GitHub") {
		t.Fatalf("apply: %+v %q %v", parts, note, err)
	}
	if len(parts[0].URL) > maxProposeURL {
		t.Fatalf("link too long for GitHub: %d", len(parts[0].URL))
	}
	u, _ := url.Parse(parts[0].URL)
	body := u.Query().Get("value")
	if !strings.Contains(body, "time.time()") || !strings.Contains(body, "Merged with a duplicate") || strings.Contains(body, "tier: pro") || strings.Contains(body, "f-empty") {
		t.Fatalf("proposal:\n%s", body)
	}
	if _, _, err := c.ApplyBatch(context.Background(), pl.ID, nil, "Dev One <dev@example.com>", "", "dev", "", nil); err == nil {
		t.Fatal("a plan is applied once")
	}
}

// Many items: every link stays under GitHub's limit, each part with its
// own summary.
func TestBatchLinksStayUnderGitHubLimit(t *testing.T) {
	c := &console{dataDir: t.TempDir()}
	var ds []ui.ContributionDraft
	code := strings.Repeat("import requests\nrequests.get(url, timeout=3)\n", 40)
	for i := 0; i < 12; i++ {
		ds = append(ds, ui.ContributionDraft{Source: fmt.Sprintf("finding:f-%d", i), Kind: "negative-example", Title: fmt.Sprintf("False positive: 01.check-%d", i), Body: "safe",
			Files: map[string]string{fmt.Sprintf("contributions/01.check-%d/tests/negative/f.py", i): code}})
	}
	pl, err := c.PlanBatch(context.Background(), ds, "dev", nil)
	if err != nil {
		t.Fatal(err)
	}
	parts, _, err := c.ApplyBatch(context.Background(), pl.ID, nil, "Dev One <dev@example.com>", "", "dev", "", nil)
	if err != nil || len(parts) < 2 {
		t.Fatalf("parts: %d %v", len(parts), err)
	}
	n := 0
	for _, p := range parts {
		n += p.Items
		if len(p.URL) > maxProposeURL {
			t.Fatalf("link %d long", len(p.URL))
		}
		u, _ := url.Parse(p.URL)
		if !strings.Contains(u.Query().Get("value"), fmt.Sprintf("%d contribution", p.Items)) {
			t.Error("each part's summary covers that part only")
		}
	}
	if n != 12 {
		t.Fatalf("items sent: %d", n)
	}
}

// With a GitHub token that can write, Apply plan opens one pull request
// with every file under contributions/auto-<id>/.
func TestApplyBatchOpensOnePullRequest(t *testing.T) {
	var mu sync.Mutex
	files := map[string]bool{}
	gh := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.Method == "GET" && r.URL.Path == "/repos/tomosuai/tomosu":
			fmt.Fprint(w, `{"full_name":"tomosuai/tomosu","private":true,"default_branch":"main"}`)
		case r.Method == "GET" && strings.HasPrefix(r.URL.Path, "/repos/tomosuai/tomosu/git/ref/"):
			fmt.Fprint(w, `{"object":{"sha":"abc"}}`)
		case r.Method == "POST" && r.URL.Path == "/repos/tomosuai/tomosu/git/refs":
			fmt.Fprint(w, `{}`)
		case r.Method == "PUT" && strings.HasPrefix(r.URL.Path, "/repos/tomosuai/tomosu/contents/"):
			mu.Lock()
			files[strings.TrimPrefix(r.URL.Path, "/repos/tomosuai/tomosu/contents/")] = true
			mu.Unlock()
			fmt.Fprint(w, `{}`)
		case r.Method == "POST" && r.URL.Path == "/repos/tomosuai/tomosu/pulls":
			var in map[string]any
			_ = json.NewDecoder(r.Body).Decode(&in)
			if !strings.Contains(fmt.Sprint(in["body"]), "Signed-off-by: Dev One <dev@example.com>") {
				w.WriteHeader(422)
				return
			}
			fmt.Fprint(w, `{"html_url":"https://github.com/tomosuai/tomosu/pull/7","number":7}`)
		default:
			w.WriteHeader(404)
		}
	}))
	defer gh.Close()
	dir := t.TempDir()
	cfgFile := filepath.Join(dir, "config.yaml")
	if err := os.WriteFile(cfgFile, []byte("version: 1\ncontrib:\n  api: "+gh.URL+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	c := &console{dataDir: dir, cfgFile: cfgFile}
	pl, err := c.PlanBatch(context.Background(), planDrafts(), "dev", nil)
	if err != nil {
		t.Fatal(err)
	}
	parts, note, err := c.ApplyBatch(context.Background(), pl.ID, nil, "Dev One <dev@example.com>", "Dev", "dev", "user-token", nil)
	if err != nil || len(parts) != 1 || !parts[0].Pull || parts[0].URL != "https://github.com/tomosuai/tomosu/pull/7" || note != "" {
		t.Fatalf("apply: %+v %q %v", parts, note, err)
	}
	readme := false
	for f := range files {
		if !strings.HasPrefix(f, "contributions/auto-") {
			t.Errorf("file outside the contributions folder: %s", f)
		}
		if strings.HasSuffix(f, "/README.md") {
			readme = true
		}
	}
	if !readme || len(files) < 3 {
		t.Fatalf("files: %v", files)
	}
	cs := c.Contributions()
	if len(cs) != 1 || cs[0].PR != 7 || cs[0].Status != "pull request open" {
		t.Fatalf("recorded: %+v", cs)
	}
}
