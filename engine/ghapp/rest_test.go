// Copyright 2026 Tomosu AI Inc and the Tomosu contributors
// SPDX-License-Identifier: AGPL-3.0-only
// Additional terms under AGPL section 7 apply: see ADDITIONAL-TERMS.md.

package ghapp

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestRESTPaths(t *testing.T) {
	if p := RepoPath("o/r"); p != "/repos/o/r" {
		t.Errorf("RepoPath %q", p)
	}
	if p := EscapePath("release/1.0 rc#1"); p != "release/1.0%20rc%231" {
		t.Errorf("EscapePath %q", p)
	}
	if p := CommentPath("o/r", 7); p != "/repos/o/r/issues/7/comments" {
		t.Errorf("CommentPath %q", p)
	}
	for _, tc := range []struct {
		head *RepoRef
		want bool
	}{{&RepoRef{FullName: "O/R"}, false}, {&RepoRef{FullName: "x/r"}, true}, {nil, true}} {
		if FromFork(tc.head, "o/r") != tc.want {
			t.Errorf("FromFork(%+v) = %v", tc.head, !tc.want)
		}
	}
}

func TestPullFromForkAndComment(t *testing.T) {
	var got []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got = append(got, r.Method+" "+r.URL.Path+" "+r.Header.Get("Authorization"))
		switch r.URL.Path {
		case "/repos/o/r/pulls/1":
			_ = json.NewEncoder(w).Encode(map[string]any{"head": map[string]any{"repo": map[string]string{"full_name": "o/r"}}})
		case "/repos/o/r/pulls/2":
			_ = json.NewEncoder(w).Encode(map[string]any{"head": map[string]any{"repo": nil}})
		case "/repos/o/r/issues/1/comments":
			var b map[string]string
			_ = json.NewDecoder(r.Body).Decode(&b)
			if b["body"] != "hi" || len(b) != 1 {
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			w.WriteHeader(http.StatusCreated)
			_ = json.NewEncoder(w).Encode(map[string]any{"id": 5, "html_url": "https://x/c/5"})
		default:
			http.Error(w, `{"message":"Not Found"}`, http.StatusNotFound)
		}
	}))
	defer srv.Close()
	c := NewClient(HostsFor(srv.URL, ""))
	ctx := context.Background()
	if fork, err := c.PullFromFork(ctx, "tok", "o/r", 1); err != nil || fork {
		t.Errorf("same repository: %v %v", fork, err)
	}
	if fork, err := c.PullFromFork(ctx, "tok", "o/r", 2); err != nil || !fork {
		t.Errorf("deleted fork: %v %v", fork, err)
	}
	if _, err := c.PullFromFork(ctx, "tok", "o/r", 3); !IsStatus(err, http.StatusNotFound) {
		t.Errorf("missing pull request: %v", err)
	}
	if u, err := c.Comment(ctx, "tok", "o/r", 1, "hi"); err != nil || u != "https://x/c/5" {
		t.Errorf("comment: %q %v", u, err)
	}
	if len(got) != 4 || got[3] != "POST /repos/o/r/issues/1/comments Bearer tok" {
		t.Errorf("calls %v", got)
	}
}
