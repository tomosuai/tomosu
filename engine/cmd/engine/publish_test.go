// Copyright 2026 Tomosu AI Inc and the Tomosu contributors
// SPDX-License-Identifier: AGPL-3.0-only
// Additional terms under AGPL section 7 apply: see ADDITIONAL-TERMS.md.

package main

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
)

// fakeHost is a minimal GitHub/GitLab/Bitbucket API that stores comments.
type fakeHost struct {
	mu       sync.Mutex
	comments map[int]string
	next     int
	public   bool
	reports  int
	annots   int
}

func (f *fakeHost) serve(t *testing.T, kind string) *httptest.Server {
	f.comments = map[int]string{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		defer f.mu.Unlock()
		b, _ := io.ReadAll(r.Body)
		var in map[string]any
		json.Unmarshal(b, &in)
		body := func() string {
			if s, ok := in["body"].(string); ok {
				return s
			}
			if c, ok := in["content"].(map[string]any); ok {
				return c["raw"].(string)
			}
			return ""
		}
		p := r.URL.Path
		switch {
		case r.Method == "GET" && (strings.HasSuffix(p, "/comments") || strings.HasSuffix(p, "/notes")):
			var list []map[string]any
			for id, c := range f.comments {
				list = append(list, map[string]any{"id": id, "body": c, "content": map[string]string{"raw": c}})
			}
			if kind == "bitbucket" {
				json.NewEncoder(w).Encode(map[string]any{"values": list})
				return
			}
			json.NewEncoder(w).Encode(list)
		case r.Method == "POST" && strings.HasSuffix(p, "/annotations"):
			var a []any
			json.Unmarshal(b, &a)
			f.annots += len(a)
		case r.Method == "POST":
			f.next++
			f.comments[f.next] = body()
			json.NewEncoder(w).Encode(map[string]any{"id": f.next, "html_url": "http://x/c"})
		case r.Method == "PATCH" || r.Method == "PUT" && !strings.Contains(p, "/reports/"):
			parts := strings.Split(p, "/")
			var id int
			json.Unmarshal([]byte(parts[len(parts)-1]), &id)
			f.comments[id] = body()
			json.NewEncoder(w).Encode(map[string]any{"id": id})
		case r.Method == "PUT":
			f.reports++
		case r.Method == "GET":
			json.NewEncoder(w).Encode(map[string]any{"full_name": "acme/shop", "path_with_namespace": "acme/shop", "private": !f.public, "is_private": !f.public,
				"visibility": map[bool]string{true: "public", false: "private"}[f.public], "default_branch": "main"})
		}
	}))
	t.Cleanup(srv.Close)
	return srv
}

func TestPublishUpdatesOneCommentPerHost(t *testing.T) {
	rulesDir, src := scanFixture(t)
	rep := filepath.Join(t.TempDir(), "r.json")
	mustCLI(t, "scan", src, "--rules", rulesDir, "--data-dir", t.TempDir(), "--format", "json", "--out", rep)
	for _, kind := range []string{"github", "gitlab", "bitbucket"} {
		f := &fakeHost{}
		srv := f.serve(t, kind)
		t.Setenv("GITHUB_TOKEN", "t")
		t.Setenv("GITLAB_TOKEN", "t")
		t.Setenv("BITBUCKET_TOKEN", "t")
		t.Setenv("BITBUCKET_COMMIT", "abc123")
		for i := 0; i < 2; i++ {
			out, err := cli(t, "publish", "--to", kind, "--report", rep, "--repo", "acme/shop", "--api", srv.URL, "--pr", "7", "--data-dir", t.TempDir())
			if err != nil {
				t.Fatalf("%s: %v\n%s", kind, err, out)
			}
		}
		if len(f.comments) != 1 {
			t.Errorf("%s: want one comment updated in place, got %d", kind, len(f.comments))
		}
		for _, c := range f.comments {
			if !strings.Contains(c, "01.marker") || !strings.Contains(c, "reliability-scan-summary") {
				t.Errorf("%s comment: %s", kind, c)
			}
		}
		if kind == "bitbucket" && (f.reports != 2 || f.annots == 0) {
			t.Errorf("bitbucket insights: reports=%d annotations=%d", f.reports, f.annots)
		}
	}
}

func TestPublicRepositoriesGetNoRuntimeEvidence(t *testing.T) {
	rep := filepath.Join(t.TempDir(), "r.json")
	os.WriteFile(rep, []byte(`{"findings":[{"id":"f-1","check_id":"01.x","origin":"pre-merge+runtime","risk":"r","location":{"file":"a.py","start_line":3},
	  "evidence":[{"signal_id":"R11.x","summary":"p99 9s on POST /pay"}]}]}`), 0o644)
	f := &fakeHost{public: true}
	srv := f.serve(t, "github")
	t.Setenv("GITHUB_TOKEN", "t")
	out := mustCLI(t, "publish", "--to", "github", "--report", rep, "--repo", "acme/shop", "--api", srv.URL, "--pr", "1", "--data-dir", t.TempDir())
	if !strings.Contains(out, "public") {
		t.Errorf("must say the repository is public:\n%s", out)
	}
	for _, c := range f.comments {
		if strings.Contains(c, "Runtime") || strings.Contains(c, "p99") {
			t.Fatalf("a public repository got runtime evidence:\n%s", c)
		}
	}
}

func TestScanWritesGitLabCodeQuality(t *testing.T) {
	rulesDir, src := scanFixture(t)
	out, _ := cli(t, "scan", src, "--rules", rulesDir, "--data-dir", t.TempDir(), "--format", "gitlab")
	var issues []struct {
		CheckName   string `json:"check_name"`
		Fingerprint string
		Location    struct {
			Path  string
			Lines struct{ Begin int }
		}
	}
	if err := json.Unmarshal([]byte(out[:strings.LastIndex(out, "]")+1]), &issues); err != nil || len(issues) != 1 || issues[0].CheckName != "01.marker" || issues[0].Location.Lines.Begin == 0 {
		t.Fatalf("code quality report: %v\n%s", err, out)
	}
}
