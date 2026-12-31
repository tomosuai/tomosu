// Copyright 2026 Tomosu AI Inc and the Tomosu contributors
// SPDX-License-Identifier: AGPL-3.0-only
// Additional terms under AGPL section 7 apply: see ADDITIONAL-TERMS.md.

package apprun

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"github.com/tomosuai/tomosu/engine/finding"
	"github.com/tomosuai/tomosu/engine/ghapp"
)

func TestDispatchInputs(t *testing.T) {
	for _, tc := range []struct {
		in   map[string]any
		want Dispatch
		err  string
	}{
		{map[string]any{}, Dispatch{Command: "rescan"}, ""},
		{map[string]any{"command": "fix", "pr": "#7", "finding": "ALL", "requested_by": "@octocat"}, Dispatch{Command: "fix", PR: 7, Finding: "all", RequestedBy: "octocat"}, ""},
		{map[string]any{"command": "explain", "pr": float64(3), "finding": "f-0123456789ab", "requested_by": "x\n@evil"}, Dispatch{Command: "explain", PR: 3, Finding: "f-0123456789ab"}, ""},
		{map[string]any{"command": "fix", "pr": "7", "requested_by": "dependabot[bot]", "finding": "f-00000000000a"}, Dispatch{Command: "fix", PR: 7, Finding: "f-00000000000a", RequestedBy: "dependabot[bot]"}, ""},
		// Finding ids are "f-" and 12 hex digits (engine/premerge), as the app service checks.
		{map[string]any{"command": "fix", "pr": "7", "finding": "f-1"}, Dispatch{}, "not a finding id"},
		{map[string]any{"command": "explain", "pr": "7", "finding": "anything-else"}, Dispatch{}, "not a finding id"},
		{map[string]any{"command": "merge", "pr": "7"}, Dispatch{}, "unknown command"},
		{map[string]any{"command": "fix", "pr": "-1", "finding": "all"}, Dispatch{}, "not a pull request number"},
		{map[string]any{"command": "fix", "pr": "7"}, Dispatch{}, "needs a finding"},
		{map[string]any{"command": "fix", "finding": "all"}, Dispatch{}, "needs a pull request"},
		{map[string]any{"command": "explain", "pr": "7", "finding": "all"}, Dispatch{}, "one finding"},
		{map[string]any{"command": "fix", "pr": "7", "finding": "f-1; rm -rf /"}, Dispatch{}, "not a finding id"},
	} {
		got, err := (&Event{Inputs: tc.in}).Dispatch()
		if tc.err != "" {
			if err == nil || !strings.Contains(err.Error(), tc.err) {
				t.Errorf("%v: err %v, want %q", tc.in, err, tc.err)
			}
			continue
		}
		if err != nil || got != tc.want {
			t.Errorf("%v: %+v %v, want %+v", tc.in, got, err, tc.want)
		}
	}
}

func TestHeadlineAndReport(t *testing.T) {
	base := 71
	if h := Headline("Tomosu", 2, 1, &PRIChange{Base: &base, Head: 69}); h != "Tomosu: 2 new problems, 1 fixed · PRI if merged: 71 → 69" {
		t.Errorf("headline %q", h)
	}
	if h := Headline("Tomosu", 1, 0, &PRIChange{Head: 69}); h != "Tomosu: 1 new problem, 0 fixed · PRI if merged: 69" {
		t.Errorf("headline %q", h)
	}
	if h := Headline("Tomosu", 0, 0, nil); h != "Tomosu: 0 new problems, 0 fixed" {
		t.Errorf("headline %q", h)
	}
	var fs []finding.Finding
	for i := range 25 {
		fs = append(fs, finding.Finding{ID: "f-" + strings.Repeat("a", i+1), CheckID: "c", Risk: "Hangs | forever\nsecond line",
			Location: finding.Location{File: "a.py", StartLine: i + 1}})
	}
	md := Report{Display: "Tomosu", Command: "/tomosu", New: fs, Name: func(string) string { return "Check" }, CheckURL: "https://x/checks/1"}.Markdown()
	if strings.Count(md, "| `f-") != DefaultLimit || !strings.Contains(md, "[and 5 more](https://x/checks/1)") || !strings.Contains(md, `Hangs \| forever |`) ||
		strings.Contains(md, "second line") {
		t.Errorf("report:\n%s", md)
	}
	fork := Report{Display: "Tomosu", Command: "/tomosu", New: fs[:1], Fork: true}.Markdown()
	if strings.Contains(fork, "/tomosu fix") || !strings.Contains(fork, "/tomosu explain") || !strings.Contains(fork, "fork") {
		t.Errorf("fork report:\n%s", fork)
	}
}

func TestCompareByID(t *testing.T) {
	base := []Known{{ID: "a"}, {ID: "b"}}
	head := []finding.Finding{{ID: "b", Location: finding.Location{StartLine: 40}}, {ID: "c"}}
	added, fixed := Compare(base, head)
	if len(added) != 1 || added[0].ID != "c" || len(fixed) != 1 || fixed[0].ID != "a" {
		t.Errorf("added %v fixed %v", added, fixed)
	}
}

func TestBaselineRoundTrip(t *testing.T) {
	p := filepath.Join(t.TempDir(), "x", "baseline.json")
	b := Baseline{Commit: "c1", EngineVersion: "v1", RulesVersion: "r1", IndexRepo: "https://github.com/o/r", Findings: []Known{{ID: "f-1"}}}
	if err := b.Write(p); err != nil {
		t.Fatal(err)
	}
	got, err := ReadBaseline(p)
	if err != nil || !got.Matches("c1", "v1", "r1", "https://github.com/o/r") || got.Matches("c2", "v1", "r1", "https://github.com/o/r") ||
		got.Matches("c1", "v2", "r1", "https://github.com/o/r") || got.Matches("c1", "v1", "r2", "https://github.com/o/r") {
		t.Fatalf("%+v %v", got, err)
	}
	if b, err := ReadBaseline(filepath.Join(t.TempDir(), "none.json")); b != nil || err != nil || b.Matches("c1", "", "", "") {
		t.Errorf("missing baseline: %v %v", b, err)
	}
}

func TestProtected(t *testing.T) {
	for p, want := range map[string]bool{".github/workflows/ci.yml": true, "./.github/workflows/a/b.py": true, ".GitHub/Workflows/x": true,
		".github/workflows/../workflows/x": true, ".github/actions/x.py": false, "src/.github/workflows/x": false, "github/workflows/x": false} {
		if Protected(p) != want {
			t.Errorf("Protected(%q) = %v", p, !want)
		}
	}
}

func TestWorkflowCommandsEscape(t *testing.T) {
	var b bytes.Buffer
	WorkflowCommands(&b, []Annotation{{Path: "a,b:c.py", StartLine: 3, EndLine: 3, Title: "High: x", Message: "100% bad\nreally"}})
	if got := b.String(); got != "::warning file=a%2Cb%3Ac.py,line=3,endLine=3,title=High%3A x::100%25 bad%0Areally\n" {
		t.Errorf("%q", got)
	}
	if f := Fence("a\n```\nb"); !strings.HasPrefix(f, "````text\n") || !strings.HasSuffix(f, "\n````\n") {
		t.Errorf("fence %q", f)
	}
}

func TestGitHubDryRunSendsNoWrites(t *testing.T) {
	var got []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got = append(got, r.Method+" "+r.URL.Path)
		_ = json.NewEncoder(w).Encode(map[string]any{"number": 1, "head": map[string]any{"repo": map[string]string{"full_name": "o/r"}}})
	}))
	defer srv.Close()
	var dry bytes.Buffer
	g := NewGitHub(srv.URL, "secret-token", nil)
	g.DryRun = &dry
	ctx := context.Background()
	p, err := g.PullRequest(ctx, "o/r", 1)
	if err != nil || p.FromFork("o/r") || !p.FromFork("x/r") {
		t.Fatalf("%+v %v", p, err)
	}
	if _, err := g.Comment(ctx, "o/r", 1, "hi"); err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || !strings.Contains(dry.String(), "would POST /repos/o/r/issues/1/comments") || strings.Contains(dry.String(), "secret-token") {
		t.Errorf("sent %v, printed %q", got, dry.String())
	}
}

// Every client follows redirects through safehttp.Guard, whatever HTTP
// client it is given: the token never reaches another host.
func TestGitHubClientIsGuarded(t *testing.T) {
	for _, hc := range []*http.Client{nil, {}, http.DefaultClient} {
		g := NewGitHub("", "t", hc)
		if g.Client.HTTP == nil || g.Client.HTTP.CheckRedirect == nil || g.Client.HTTP == http.DefaultClient {
			t.Errorf("client for %v is not guarded", hc)
		}
		if g.Client.Hosts.API != "https://api.github.com" {
			t.Errorf("API %q", g.Client.Hosts.API)
		}
	}
	if http.DefaultClient.CheckRedirect != nil {
		t.Error("the default client was changed")
	}
}

// CreateBranch reports ErrBranchExists only for GitHub's "Reference already
// exists"; any other 422 is an error of its own, never taken as "exists".
func TestCreateBranchExistsOnlyOnGitHubsMessage(t *testing.T) {
	answers := map[string]string{
		"taken":   `{"message":"Reference already exists","status":"422"}`,
		"bad-sha": `{"message":"Object does not exist","status":"422"}`,
		"spammed": `{"message":"Validation Failed","status":"422"}`,
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var in struct{ Ref string }
		_ = json.NewDecoder(r.Body).Decode(&in)
		if r.Method != http.MethodPost || r.URL.Path != "/repos/o/r/git/refs" {
			http.NotFound(w, r)
			return
		}
		if body, ok := answers[strings.TrimPrefix(in.Ref, "refs/heads/")]; ok {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusUnprocessableEntity)
			_, _ = w.Write([]byte(body))
			return
		}
		w.WriteHeader(http.StatusCreated)
		_, _ = w.Write([]byte(`{"ref":"` + in.Ref + `"}`))
	}))
	defer srv.Close()
	g := NewGitHub(srv.URL, "t", nil)
	ctx := context.Background()
	if err := g.CreateBranch(ctx, "o/r", "fresh", "abc"); err != nil {
		t.Errorf("fresh: %v", err)
	}
	if err := g.CreateBranch(ctx, "o/r", "taken", "abc"); !errors.Is(err, ErrBranchExists) {
		t.Errorf("taken: %v", err)
	}
	for _, b := range []string{"bad-sha", "spammed"} {
		err := g.CreateBranch(ctx, "o/r", b, "abc")
		if err == nil || errors.Is(err, ErrBranchExists) || !ghapp.IsStatus(err, http.StatusUnprocessableEntity) {
			t.Errorf("%s: %v", b, err)
		}
	}
}
