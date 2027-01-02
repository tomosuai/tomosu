// Copyright 2026 Tomosu AI Inc and the Tomosu contributors
// SPDX-License-Identifier: AGPL-3.0-only
// Additional terms under AGPL section 7 apply: see ADDITIONAL-TERMS.md.

package badge

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/tomosuai/tomosu/engine/cloudclient"
	"github.com/tomosuai/tomosu/engine/pri"
)

func TestGitHubRepo(t *testing.T) {
	for in, want := range map[string]string{
		"https://github.com/Octo/Widget.git":     "Octo/Widget",
		"https://github.com/octo/widget":         "octo/widget",
		"https://github.com/octo/widget/":        "octo/widget",
		"git@github.com:octo/my.repo.git":        "octo/my.repo",
		"ssh://git@github.com/octo/widget.git":   "octo/widget",
		"https://token@github.com/octo/widget":   "octo/widget",
		"https://gitlab.com/octo/widget.git":     "",
		"https://github.com.evil.test/o/w":       "",
		"git@gitlab.com:octo/widget.git":         "",
		"https://github.com/octo":                "",
		"https://github.com/octo/widget/tree/x":  "",
		"file:///srv/github.com/octo/widget.git": "",
		"https://github.com/-bad/widget":         "",
	} {
		got, ok := GitHubRepo(in)
		if got != want || ok != (want != "") {
			t.Errorf("%s: got %q %v, want %q", in, got, ok, want)
		}
	}
}

// measurement is a repository with findings in named files, as the engine
// knows it before anything is sent.
func measurement() pri.Measurement {
	return pri.Collect(pri.Input{Kind: pri.KindRepo, Name: "acme/payments-secret", Scanned: true, Files: 12})
}

func TestBuildSendsOnlyTheRepositoryAndNamelessFacts(t *testing.T) {
	m := measurement()
	pre := 70.0
	m.Facts.Dev = &pri.Dev{
		Categories: []pri.Category{{Name: "Stability (Shield)", Passed: 3, Total: 5, Rules: []pri.Rule{
			{ID: "acme.internal-payments-check", Weight: 2, Passed: false, Source: pri.SourceRule}, {ID: "22.retry", Weight: 3, Passed: true, Source: pri.SourceRule}}}},
		RecFiles: []string{"x"}, FilesTotal: 12, PreAnalysisScore: &pre,
	}
	m.RecNames = []string{"acme/payments-secret\x00app/payments.py"}
	m.Facts.Prod = &pri.Prod{P95Ms: 120}
	m.Facts.Logs = &pri.Logs{Info: 1}
	at := time.Date(2026, 12, 30, 10, 0, 0, 0, time.UTC)
	co := Checkout{Repo: "Acme/payments-secret", Commit: strings.Repeat("a", 40), Branch: "main"}
	p, err := Build(m, co, "v1.2.3", "2026.12", at)
	if err != nil {
		t.Fatal(err)
	}
	b, _ := json.Marshal(p)
	var top map[string]json.RawMessage
	_ = json.Unmarshal(b, &top)
	var keys []string
	for k := range top {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	if strings.Join(keys, ",") != "branch,commit,engine_version,repository,rules_version,scanned_at,target" {
		t.Fatalf("top-level fields: %v", keys)
	}
	var target map[string]json.RawMessage
	_ = json.Unmarshal(top["target"], &target)
	if _, ok := target["prod"]; ok {
		t.Error("a badge covers code only: production facts were sent")
	}
	if _, ok := target["logs"]; ok {
		t.Error("a badge covers code only: log counts were sent")
	}
	// The repository's name is sent once, as itself; nothing else names anything.
	rest := strings.Replace(string(b), `"repository":"Acme/payments-secret"`, "", 1)
	for _, bad := range []string{"payments", "app/", ".py", "acme", "internal", "22.retry"} {
		if strings.Contains(strings.ToLower(rest), bad) {
			t.Errorf("payload holds %q: %s", bad, b)
		}
	}
	// A fresh salt each time: the handle matches nothing sent before.
	p2, _ := Build(m, co, "", "", at)
	if p.Target.Handle == p2.Target.Handle || p.Target.Handle == pri.Handle([]byte("x"), pri.KindRepo, m.Name) {
		t.Error("the handle is reused")
	}
	if p.ScannedAt != "2026-12-30T10:00:00Z" {
		t.Errorf("scanned_at %q", p.ScannedAt)
	}
	if s := Summary(p); !strings.Contains(s, "Not sent: code, findings, file names, who you are") || !strings.Contains(s, "1 open findings") ||
		!strings.Contains(s, `"handle": "`+p.Target.Handle+`"`) {
		t.Errorf("summary:\n%s", s)
	}
}

func TestBuildRefusesNothingToScore(t *testing.T) {
	m := measurement()
	m.Facts.Dev = nil
	if _, err := Build(m, Checkout{Repo: "o/r", Commit: strings.Repeat("a", 40), Branch: "main"}, "", "", time.Now()); err == nil {
		t.Fatal("built a badge with no code facts")
	}
}

func git(t *testing.T, dir string, args ...string) {
	t.Helper()
	cmd := exec.Command("git", append([]string{"-C", dir, "-c", "user.email=t@example.com", "-c", "user.name=t", "-c", "commit.gpgsign=false"}, args...)...)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
}

func TestInspect(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("no git")
	}
	dir := t.TempDir()
	git(t, dir, "init", "-q", "-b", "main")
	if err := os.WriteFile(filepath.Join(dir, "app.py"), []byte("print(1)\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := Inspect(dir, ""); err == nil || !strings.Contains(err.Error(), "untracked") {
		t.Fatalf("untracked file: %v", err)
	}
	git(t, dir, "add", ".")
	git(t, dir, "commit", "-qm", "x")
	if _, err := Inspect(dir, ""); err == nil || !strings.Contains(err.Error(), "origin") {
		t.Fatalf("no origin: %v", err)
	}
	git(t, dir, "remote", "add", "origin", "https://gitlab.com/octo/widget.git")
	if _, err := Inspect(dir, ""); err == nil || !strings.Contains(err.Error(), "github.com") {
		t.Fatalf("gitlab origin: %v", err)
	}
	git(t, dir, "remote", "set-url", "origin", "git@github.com:Octo/Widget.git")
	co, err := Inspect(dir, "")
	if err != nil {
		t.Fatal(err)
	}
	if co.Repo != "Octo/Widget" || len(co.Commit) != 40 || co.Branch != "main" {
		t.Fatalf("checkout: %+v", co)
	}
	if co, _ := Inspect(dir, "Octo/Other"); co.Repo != "Octo/Other" {
		t.Errorf("--repo is not used: %+v", co)
	}
	if _, err := Inspect(dir, "not a repo"); err == nil {
		t.Error("a bad owner/name was accepted")
	}
	if err := os.WriteFile(filepath.Join(dir, "app.py"), []byte("print(2)\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := Inspect(dir, ""); err == nil || !strings.Contains(err.Error(), "uncommitted") {
		t.Fatalf("changed file: %v", err)
	}
	git(t, dir, "checkout", "-q", "app.py")
	sub := filepath.Join(dir, "sub")
	_ = os.Mkdir(sub, 0o755)
	if _, err := Inspect(sub, ""); err == nil || !strings.Contains(err.Error(), "whole repository") {
		t.Fatalf("a folder inside: %v", err)
	}
	if _, err := Inspect(t.TempDir(), ""); err == nil || !strings.Contains(err.Error(), "not a git checkout") {
		t.Fatalf("not git: %v", err)
	}
}

func TestActionsToken(t *testing.T) {
	var gotAud, gotAuth string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotAud, gotAuth = r.URL.Query().Get("audience"), r.Header.Get("Authorization")
		_ = json.NewEncoder(w).Encode(map[string]string{"value": "signed.jwt.token"})
	}))
	defer srv.Close()
	env := map[string]string{"GITHUB_ACTIONS": "true", "GITHUB_REPOSITORY": "octo/widget", "GITHUB_SHA": strings.Repeat("b", 40),
		"GITHUB_EVENT_NAME": "push", "GITHUB_REF_TYPE": "branch", "GITHUB_REF_NAME": "main",
		"ACTIONS_ID_TOKEN_REQUEST_URL": srv.URL + "/token?api-version=2.0", "ACTIONS_ID_TOKEN_REQUEST_TOKEN": "req-tok"}
	run, ok := FromActions(func(k string) string { return env[k] })
	if !ok || run.Repo != "octo/widget" || run.Branch != "main" || run.Event != "push" || !run.CanSign() {
		t.Fatalf("run: %+v %v", run, ok)
	}
	tok, err := run.Token(context.Background(), srv.Client(), "https://cloud.test")
	if err != nil || tok != "signed.jwt.token" || gotAud != "https://cloud.test" || gotAuth != "Bearer req-tok" {
		t.Fatalf("token %q err %v aud %q auth %q", tok, err, gotAud, gotAuth)
	}
	env["GITHUB_REF_TYPE"] = "tag"
	if run, _ := FromActions(func(k string) string { return env[k] }); run.Branch != "" {
		t.Error("a tag run counted as a branch")
	}
	delete(env, "ACTIONS_ID_TOKEN_REQUEST_URL")
	if run, _ := FromActions(func(k string) string { return env[k] }); run.CanSign() {
		t.Error("CanSign without the request URL")
	}
	if _, ok := FromActions(func(string) string { return "" }); ok {
		t.Error("outside Actions")
	}
}

// fakeCloud stands in for the cloud's two sign-in calls.
type fakeCloud struct {
	gotCode, gotVerifier string
}

func (f *fakeCloud) BadgeStartURL(action, repo, commit, state, challenge, ret string) string {
	q := url.Values{"action": {action}, "repo": {repo}, "commit": {commit}, "state": {state}, "challenge": {challenge}, "return": {ret}}
	return "https://cloud.test/start?" + q.Encode()
}

func (f *fakeCloud) BadgeExchange(_ context.Context, code, verifier string) (cloudclient.BadgePass, error) {
	f.gotCode, f.gotVerifier = code, verifier
	return cloudclient.BadgePass{Pass: "the-pass", Repository: "Octo/Widget", DefaultBranch: "main"}, nil
}

// browser plays GitHub and the cloud: it goes back to the return address
// with what extra adds to the state.
func browser(t *testing.T, extra url.Values, keepState bool) func(string) {
	return func(start string) {
		u, _ := url.Parse(start)
		q := u.Query()
		if q.Get("challenge") == "" || !strings.HasPrefix(q.Get("return"), "http://127.0.0.1:") {
			t.Errorf("start url: %s", start)
		}
		back := url.Values{}
		for k, v := range extra {
			back[k] = v
		}
		if keepState {
			back.Set("state", q.Get("state"))
		} else {
			back.Set("state", "someone-else")
		}
		go func() {
			resp, err := http.Get(q.Get("return") + "?" + back.Encode())
			if err == nil {
				resp.Body.Close()
			}
		}()
	}
}

func TestSignIn(t *testing.T) {
	f := &fakeCloud{}
	var out strings.Builder
	p, err := SignIn(context.Background(), f, Publish, "Octo/Widget", strings.Repeat("a", 40), browser(t, url.Values{"code": {"one-time"}}, true), &out)
	if err != nil || p.Pass != "the-pass" || f.gotCode != "one-time" || len(f.gotVerifier) < 43 {
		t.Fatalf("pass %+v err %v cloud %+v", p, err, f)
	}

	_, err = SignIn(context.Background(), &fakeCloud{}, Publish, "Octo/Widget", strings.Repeat("a", 40), browser(t, url.Values{"error": {"not_maintainer"}}, true), &out)
	if err == nil || !strings.Contains(err.Error(), "admin or maintain") {
		t.Fatalf("refused sign-in: %v", err)
	}

	// A callback with another state is ignored: the sign-in waits, then times out.
	ctx, cancel := context.WithTimeout(context.Background(), 500*time.Millisecond)
	defer cancel()
	_, err = SignIn(ctx, &fakeCloud{}, Publish, "Octo/Widget", strings.Repeat("a", 40), browser(t, url.Values{"code": {"stolen"}}, false), &out)
	if err == nil || !strings.Contains(err.Error(), "did not finish") {
		t.Fatalf("a foreign state was accepted: %v", err)
	}
}
