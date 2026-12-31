// Copyright 2026 Tomosu AI Inc and the Tomosu contributors
// SPDX-License-Identifier: AGPL-3.0-only
// Additional terms under AGPL section 7 apply: see ADDITIONAL-TERMS.md.

package main

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"

	"github.com/tomosuai/tomosu/engine/apprun"
	"github.com/tomosuai/tomosu/engine/finding"
	"github.com/tomosuai/tomosu/engine/internal/brand"
)

const appTestToken = "ghs_app-test-token-never-printed"

type ghCall struct {
	method, path, auth string
	body               map[string]any
}

type fakeComment struct {
	ID    int64
	Issue int
	Body  string
}

// fakeAppWorld stands in for GitHub Actions' OIDC endpoint, the app service,
// GitHub's REST API (under /gh) and Tomosu cloud's badge calls.
type fakeAppWorld struct {
	*httptest.Server
	t           *testing.T
	mu          sync.Mutex
	gh          []ghCall
	tokenSteps  []string
	tokenStatus int
	audiences   []string
	preview     []ghCall
	publish     int
	pulls       map[int]map[string]any
	comments    []fakeComment
	nextComment int64
}

func newFakeAppWorld(t *testing.T) *fakeAppWorld {
	f := &fakeAppWorld{t: t, pulls: map[int]map[string]any{}, nextComment: 1}
	f.Server = httptest.NewServer(http.HandlerFunc(f.serve))
	t.Cleanup(f.Close)
	t.Setenv(brand.Env("CLOUD_URL"), f.URL)
	return f
}

func (f *fakeAppWorld) serve(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	var body map[string]any
	_ = json.NewDecoder(r.Body).Decode(&body)
	f.mu.Lock()
	defer f.mu.Unlock()
	reply := func(status int, v any) {
		w.WriteHeader(status)
		_ = json.NewEncoder(w).Encode(v)
	}
	switch {
	case r.URL.Path == "/oidc":
		aud := r.URL.Query().Get("audience")
		f.audiences = append(f.audiences, aud)
		reply(200, map[string]string{"value": "oidc-for-" + aud})
		return
	case r.URL.Path == "/app/token":
		step, _ := body["step"].(string)
		f.tokenSteps = append(f.tokenSteps, step)
		if r.Header.Get("Authorization") != "Bearer oidc-for-"+f.URL+"/app" {
			reply(401, map[string]string{"error": "wrong audience"})
			return
		}
		if f.tokenStatus != 0 {
			reply(f.tokenStatus, map[string]string{"error": "the app is not installed on this repository"})
			return
		}
		reply(200, map[string]any{"token": appTestToken, "repository": "Octo/Widget", "permissions": map[string]string{"checks": "write"}})
		return
	case r.URL.Path == "/api/v1/badge/preview":
		f.preview = append(f.preview, ghCall{method: r.Method, path: r.URL.Path, auth: r.Header.Get("Authorization"), body: body})
		reply(200, map[string]any{"base": map[string]any{"pri": 71, "band": "Good", "color": "amber"}, "head": map[string]any{"pri": 69, "band": "Good", "color": "amber"}})
		return
	case r.URL.Path == "/api/v1/badge/publish":
		f.publish++
		reply(200, map[string]any{"repository": "Octo/Widget", "pri": 71, "band": "Good", "color": "amber", "label": "verified",
			"report_url": "https://site.test/report/Octo/Widget", "markdown": "[![PRI](https://site.test/badge/Octo/Widget.svg)](https://site.test/report/Octo/Widget)"})
		return
	}
	rest, ok := strings.CutPrefix(r.URL.Path, "/gh/repos/Octo/Widget/")
	if !ok {
		reply(404, map[string]string{"message": "Not Found"})
		return
	}
	path := rest
	if r.URL.RawQuery != "" {
		path += "?" + r.URL.RawQuery
	}
	f.gh = append(f.gh, ghCall{method: r.Method, path: path, auth: r.Header.Get("Authorization"), body: body})
	if r.Header.Get("Authorization") != "Bearer "+appTestToken {
		reply(401, map[string]string{"message": "Bad credentials"})
		return
	}
	parts := strings.Split(rest, "/")
	switch {
	case r.Method == "GET" && len(parts) == 2 && parts[0] == "pulls":
		n, _ := strconv.Atoi(parts[1])
		if p, ok := f.pulls[n]; ok {
			reply(200, p)
			return
		}
	case r.Method == "POST" && rest == "check-runs":
		reply(201, map[string]any{"id": 99, "html_url": f.URL + "/checks/99"})
		return
	case r.Method == "PATCH" && rest == "check-runs/99":
		reply(200, map[string]any{"id": 99})
		return
	case r.Method == "GET" && len(parts) == 3 && parts[0] == "issues" && parts[2] == "comments":
		n, _ := strconv.Atoi(parts[1])
		out := []map[string]any{}
		if r.URL.Query().Get("page") == "1" {
			for _, c := range f.comments {
				if c.Issue == n {
					out = append(out, map[string]any{"id": c.ID, "body": c.Body, "html_url": fmt.Sprintf("%s/c/%d", f.URL, c.ID), "user": map[string]string{"type": "Bot"}})
				}
			}
		}
		reply(200, out)
		return
	case r.Method == "POST" && len(parts) == 3 && parts[0] == "issues" && parts[2] == "comments":
		n, _ := strconv.Atoi(parts[1])
		c := fakeComment{ID: f.nextComment, Issue: n, Body: body["body"].(string)}
		f.nextComment++
		f.comments = append(f.comments, c)
		reply(201, map[string]any{"id": c.ID, "html_url": fmt.Sprintf("%s/c/%d", f.URL, c.ID)})
		return
	case r.Method == "PATCH" && len(parts) == 3 && parts[0] == "issues" && parts[1] == "comments":
		id, _ := strconv.ParseInt(parts[2], 10, 64)
		for i := range f.comments {
			if f.comments[i].ID == id {
				f.comments[i].Body = body["body"].(string)
				reply(200, map[string]any{"id": id, "html_url": fmt.Sprintf("%s/c/%d", f.URL, id)})
				return
			}
		}
	case r.Method == "POST" && rest == "git/blobs":
		reply(201, map[string]string{"sha": "b10b"})
		return
	case r.Method == "POST" && rest == "git/trees":
		reply(201, map[string]string{"sha": "7ree"})
		return
	case r.Method == "POST" && rest == "git/commits":
		reply(201, map[string]string{"sha": "c0ffee1234567890c0ffee1234567890c0ffee12"})
		return
	case r.Method == "POST" && rest == "git/refs":
		reply(201, map[string]string{"ref": body["ref"].(string)})
		return
	case r.Method == "POST" && rest == "pulls":
		reply(201, map[string]any{"number": 8, "html_url": f.URL + "/pull/8"})
		return
	}
	reply(404, map[string]string{"message": "Not Found"})
}

// calls returns the GitHub calls so far, method and path ("POST check-runs").
func (f *fakeAppWorld) calls() []ghCall {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]ghCall(nil), f.gh...)
}

func (f *fakeAppWorld) find(method, path string) []ghCall {
	var out []ghCall
	for _, c := range f.calls() {
		if c.method == method && c.path == path {
			out = append(out, c)
		}
	}
	return out
}

func (f *fakeAppWorld) writes() []ghCall {
	var out []ghCall
	for _, c := range f.calls() {
		if c.method != "GET" {
			out = append(out, c)
		}
	}
	return out
}

// appRepo is a git checkout of Octo/Widget: main has svc/client.py (one
// finding in fetch), and branch feature fixes fetch and adds svc/new.py with
// a new finding. The marker rule has a drop-in fix and counts for PRI.
func appRepo(t *testing.T) (rulesDir, src, base, head string, g func(...string) string) {
	t.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("no git")
	}
	rulesDir, src = scanFixture(t)
	badgeLocalRulesOK = true
	t.Cleanup(func() { badgeLocalRulesOK = false })
	p := filepath.Join(rulesDir, "checks", "01.marker", "check.yaml")
	check := strings.Replace(markerCheck, "      condition: |-", "      applies: site.callee.matches(params.LOGICMARKER_PARAM)\n      condition: |-", 1)
	check = strings.Replace(check, "    remediation:\n      summary: Add a timeout.\n", markerFix, 1)
	if err := os.WriteFile(p, []byte(check), 0o644); err != nil {
		t.Fatal(err)
	}
	g = func(args ...string) string {
		t.Helper()
		cmd := exec.Command("git", append([]string{"-C", src, "-c", "user.email=t@example.com", "-c", "user.name=t", "-c", "commit.gpgsign=false"}, args...)...)
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
		return strings.TrimSpace(string(out))
	}
	g("init", "-q", "-b", "main")
	g("add", ".")
	g("commit", "-qm", "base")
	g("remote", "add", "origin", "https://github.com/Octo/Widget.git")
	base = g("rev-parse", "HEAD")
	g("checkout", "-qb", "feature")
	write := func(name, body string) {
		if err := os.WriteFile(filepath.Join(src, "svc", name), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write("client.py", "import requests\n\n\ndef fetch(u):\n    return requests.get(u, timeout=3)\n\n\ndef ok(u):\n    return requests.get(u, timeout=3)\n")
	write("new.py", "import requests\n\n\ndef pull(u):\n    return requests.get(u)\n")
	g("add", ".")
	g("commit", "-qm", "feature")
	return rulesDir, src, base, g("rev-parse", "HEAD"), g
}

func prJSON(n int, base, head, headRepo string) map[string]any {
	return map[string]any{"number": n, "state": "open", "html_url": "https://github.com/Octo/Widget/pull/" + strconv.Itoa(n),
		"head": map[string]any{"sha": head, "ref": "feature", "repo": map[string]string{"full_name": headRepo}},
		"base": map[string]any{"sha": base, "ref": "main", "repo": map[string]string{"full_name": "Octo/Widget"}}}
}

// appEnv is GitHub Actions' environment for an event, with the app service
// at the fake world. It returns the environment and the job summary file.
func appEnv(t *testing.T, f *fakeAppWorld, eventName, sha string, event map[string]any) (map[string]string, string) {
	t.Helper()
	dir := t.TempDir()
	event["repository"] = map[string]string{"full_name": "Octo/Widget", "default_branch": "main"}
	raw, _ := json.Marshal(event)
	if err := os.WriteFile(filepath.Join(dir, "event.json"), raw, 0o644); err != nil {
		t.Fatal(err)
	}
	summary := filepath.Join(dir, "summary.md")
	env := map[string]string{"GITHUB_ACTIONS": "true", "GITHUB_REPOSITORY": "Octo/Widget", "GITHUB_EVENT_NAME": eventName,
		"GITHUB_EVENT_PATH": filepath.Join(dir, "event.json"), "GITHUB_SHA": sha, "GITHUB_REF_TYPE": "branch", "GITHUB_REF_NAME": "main",
		"GITHUB_STEP_SUMMARY": summary, "GITHUB_API_URL": f.URL + "/gh", "GITHUB_SERVER_URL": f.URL,
		"ACTIONS_ID_TOKEN_REQUEST_URL": f.URL + "/oidc?api-version=2.0", "ACTIONS_ID_TOKEN_REQUEST_TOKEN": "req",
		brand.Env("APP_URL"): f.URL + "/app"}
	withEnv(t, env)
	return env, summary
}

func readFile(t *testing.T, p string) string {
	t.Helper()
	b, _ := os.ReadFile(p)
	return string(b)
}

func noToken(t *testing.T, where, text string) {
	t.Helper()
	if strings.Contains(text, appTestToken) || strings.Contains(text, base64.StdEncoding.EncodeToString([]byte("x-access-token:"+appTestToken))) {
		t.Errorf("%s shows the app token", where)
	}
}

func worktrees(t *testing.T, g func(...string) string) int {
	return len(strings.Split(g("worktree", "list"), "\n"))
}

func TestAppRunPullRequestComparesWithTheMergeBase(t *testing.T) {
	rulesDir, src, base, head, g := appRepo(t)
	f := newFakeAppWorld(t)
	_, summary := appEnv(t, f, "pull_request", head, map[string]any{"pull_request": prJSON(7, base, head, "Octo/Widget")})
	data := t.TempDir()
	args := []string{"app", "run", src, "--rules", rulesDir, "--data-dir", data, "--baseline", filepath.Join(t.TempDir(), "baseline.json")}
	out, err := cli(t, args...)
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	noToken(t, "the output", out)
	noToken(t, "the job summary", readFile(t, summary))
	if len(f.tokenSteps) != 1 || f.tokenSteps[0] != "scan" {
		t.Errorf("token steps %v", f.tokenSteps)
	}
	if !strings.Contains(out, "base: scanned the merge base") {
		t.Errorf("the merge base was not scanned:\n%s", out)
	}
	headline := "Tomosu: 1 new problem, 1 fixed · PRI if merged: 71 → 69"
	if brand.DisplayName != "Tomosu" {
		headline = strings.Replace(headline, "Tomosu", brand.DisplayName, 1)
	}

	// The check run: on the head, one annotation (the new finding, on a
	// changed line), and the Fix all button.
	crs := f.find("POST", "check-runs")
	if len(crs) != 1 {
		t.Fatalf("check runs: %+v", f.calls())
	}
	cr := crs[0].body
	output, _ := cr["output"].(map[string]any)
	anns, _ := output["annotations"].([]any)
	actions, _ := cr["actions"].([]any)
	if cr["head_sha"] != head || cr["status"] != "completed" || cr["conclusion"] != "neutral" || output["title"] != headline ||
		len(anns) != 1 || len(actions) != 1 {
		t.Fatalf("check run: %v", cr)
	}
	if a := anns[0].(map[string]any); a["path"] != "svc/new.py" || a["start_line"] != float64(5) || a["annotation_level"] != "warning" {
		t.Errorf("annotation: %v", a)
	}
	if a := actions[0].(map[string]any); a["identifier"] != "fix-all" || a["label"] != "Fix all" {
		t.Errorf("action: %v", a)
	}

	// One comment, with the headline first.
	if len(f.comments) != 1 {
		t.Fatalf("comments: %+v", f.comments)
	}
	c := f.comments[0].Body
	marker := apprun.Marker(brand.ProductName)
	if !strings.HasPrefix(c, marker+"\n**"+headline+"**") || !strings.Contains(c, "svc/new.py:5") || !strings.Contains(c, "(fix ready)") ||
		!strings.Contains(c, "/"+brand.ProductName+" fix <finding>") || !strings.Contains(c, "/"+brand.ProductName+" explain <finding>") ||
		!strings.Contains(c, "**Fix all**") {
		t.Errorf("comment:\n%s", c)
	}
	if strings.Contains(c, "LOGICMARKER") {
		t.Error("the comment shows detection logic")
	}

	// PRI if merged: the nameless facts of both sides, with GitHub's token for the cloud.
	if len(f.preview) != 1 {
		t.Fatalf("previews: %d", len(f.preview))
	}
	pv := f.preview[0]
	raw, _ := json.Marshal(pv.body)
	if pv.auth != "Bearer oidc-for-"+f.URL || pv.body["repository"] != "Octo/Widget" || pv.body["base"] == nil || pv.body["head"] == nil {
		t.Errorf("preview: %s auth %q", raw, pv.auth)
	}
	for _, leak := range []string{"svc/", "new.py", "client.py", "pull", "fetch", "01.marker", "Marker check", head, base, "feature"} {
		if strings.Contains(string(raw), leak) {
			t.Errorf("the preview sent %q: %s", leak, raw)
		}
	}
	if !strings.Contains(readFile(t, summary), headline) {
		t.Errorf("job summary:\n%s", readFile(t, summary))
	}
	if n := worktrees(t, g); n != 1 {
		t.Errorf("%d worktrees left", n)
	}

	// Run again: the same comment is updated, not a second one.
	if out, err := cli(t, args...); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if len(f.comments) != 1 || len(f.find("PATCH", "issues/comments/1")) != 1 {
		t.Fatalf("comments after a second run: %+v", f.comments)
	}
	for _, c := range f.calls() {
		if strings.Contains(c.path, "merge") || strings.HasPrefix(c.path, "git/") {
			t.Errorf("a scan called %s %s", c.method, c.path)
		}
	}

	// --fail-on-new: the one thing besides a scan error that fails the job.
	if _, err := cli(t, append(args, "--fail-on-new")...); err == nil {
		t.Error("--fail-on-new passed with a new problem")
	} else if ce, ok := err.(codeError); !ok || ce.code != exitFindings {
		t.Errorf("--fail-on-new: %v", err)
	}
}

func TestAppRunAnnotationsAreSentFiftyARequest(t *testing.T) {
	rulesDir, src, base, _, g := appRepo(t)
	var b strings.Builder
	b.WriteString("import requests\n")
	for i := range 60 {
		fmt.Fprintf(&b, "\n\ndef get%d(u):\n    return requests.get(u)\n", i)
	}
	if err := os.WriteFile(filepath.Join(src, "svc", "many.py"), []byte(b.String()), 0o644); err != nil {
		t.Fatal(err)
	}
	g("add", ".")
	g("commit", "-qm", "many")
	head := g("rev-parse", "HEAD")
	f := newFakeAppWorld(t)
	appEnv(t, f, "pull_request", head, map[string]any{"pull_request": prJSON(7, base, head, "Octo/Widget")})
	out, err := cli(t, "app", "run", src, "--rules", rulesDir, "--data-dir", t.TempDir(), "--baseline", filepath.Join(t.TempDir(), "b.json"))
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	created, patched := f.find("POST", "check-runs"), f.find("PATCH", "check-runs/99")
	if len(created) != 1 || len(patched) != 1 {
		t.Fatalf("created %d, patched %d", len(created), len(patched))
	}
	count := func(c ghCall) int {
		a, _ := c.body["output"].(map[string]any)["annotations"].([]any)
		return len(a)
	}
	if count(created[0]) != 50 || created[0].body["status"] != "in_progress" || count(patched[0]) != 11 ||
		patched[0].body["status"] != "completed" || patched[0].body["conclusion"] != "neutral" {
		t.Errorf("first %d (%v), then %d (%v)", count(created[0]), created[0].body["status"], count(patched[0]), patched[0].body["status"])
	}
	if c := f.comments[0].Body; !strings.Contains(c, "61 new problems") || !strings.Contains(c, "and 41 more") {
		t.Errorf("comment:\n%s", c)
	}
}

func TestAppRunPlainModeWritesNothingToGitHub(t *testing.T) {
	rulesDir, src, base, head, _ := appRepo(t)
	f := newFakeAppWorld(t)
	run := func(env map[string]string, summary string) string {
		t.Helper()
		out, err := cli(t, "app", "run", src, "--rules", rulesDir, "--data-dir", t.TempDir(), "--baseline", filepath.Join(t.TempDir(), "b.json"))
		if err != nil {
			t.Fatalf("%v\n%s", err, out)
		}
		if !strings.Contains(out, "::warning file=svc/new.py,line=5,") || !strings.Contains(out, "plain mode") {
			t.Errorf("no annotation or plain mode note:\n%s", out)
		}
		if s := readFile(t, summary); !strings.Contains(s, "1 new problem, 1 fixed") || !strings.Contains(s, "Plain mode") {
			t.Errorf("job summary:\n%s", s)
		}
		if len(f.calls()) != 0 || len(f.preview) != 0 {
			t.Errorf("plain mode called GitHub or the cloud: %+v, %d previews", f.calls(), len(f.preview))
		}
		return out
	}

	// A fork: no token is even asked for (GitHub gives forks no OIDC token anyway).
	env, summary := appEnv(t, f, "pull_request", head, map[string]any{"pull_request": prJSON(7, base, head, "Evil/Widget")})
	out := run(env, summary)
	if len(f.tokenSteps) != 0 || !strings.Contains(out, "forks") {
		t.Errorf("a fork asked for a token: %v\n%s", f.tokenSteps, out)
	}

	// The app service refuses (not installed): plain mode, and the job passes.
	f.tokenStatus = http.StatusForbidden
	env, summary = appEnv(t, f, "pull_request", head, map[string]any{"pull_request": prJSON(7, base, head, "Octo/Widget")})
	out = run(env, summary)
	if len(f.tokenSteps) != 1 || !strings.Contains(out, "the app is not installed on this repository") {
		t.Errorf("refusal: %v\n%s", f.tokenSteps, out)
	}

	// A build with no app address (go build): plain mode, nothing asked.
	f.tokenStatus = 0
	env, summary = appEnv(t, f, "pull_request", head, map[string]any{"pull_request": prJSON(7, base, head, "Octo/Widget")})
	delete(env, brand.Env("APP_URL"))
	out = run(env, summary)
	if len(f.tokenSteps) != 1 || !strings.Contains(out, "no GitHub App service address") {
		t.Errorf("placeholder: %v\n%s", f.tokenSteps, out)
	}
}

func TestAppRunPushWritesTheBaselineThatPullRequestsUse(t *testing.T) {
	rulesDir, src, base, head, g := appRepo(t)
	g("checkout", "-q", "main")
	f := newFakeAppWorld(t)
	baseline := filepath.Join(t.TempDir(), "cache", "baseline.json")
	appEnv(t, f, "push", base, map[string]any{"ref": "refs/heads/main", "after": base})
	out, err := cli(t, "app", "run", src, "--rules", rulesDir, "--data-dir", t.TempDir(), "--baseline", baseline, "--publish-badge")
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	var b apprun.Baseline
	if err := json.Unmarshal([]byte(readFile(t, baseline)), &b); err != nil {
		t.Fatalf("baseline: %v", err)
	}
	if b.Commit != base || len(b.Findings) != 1 || b.Findings[0].File != "svc/client.py" || b.PRI == nil || b.RulesVersion == "" {
		t.Fatalf("baseline: %+v", b)
	}
	crs := f.find("POST", "check-runs")
	if len(crs) != 1 || crs[0].body["head_sha"] != base || crs[0].body["conclusion"] != "neutral" {
		t.Fatalf("check runs: %+v", crs)
	}
	if out, _ := crs[0].body["output"].(map[string]any); out["annotations"] != nil {
		t.Error("a push check run has annotations")
	}
	if f.publish != 1 || !strings.Contains(out, "PRI badge refreshed") || !strings.Contains(out, "README line: [![PRI]") {
		t.Errorf("badge: %d publishes\n%s", f.publish, out)
	}
	if len(f.comments) != 0 {
		t.Error("a push commented")
	}
	// Rules from a folder never back a public score, as with scan --publish-badge.
	badgeLocalRulesOK = false
	out, err = cli(t, "app", "run", src, "--rules", rulesDir, "--data-dir", t.TempDir(), "--baseline", baseline, "--publish-badge")
	badgeLocalRulesOK = true
	if err != nil || f.publish != 1 || !strings.Contains(out, "signed rules") {
		t.Errorf("a badge from local rules: %v, %d publishes\n%s", err, f.publish, out)
	}

	// A pull request whose merge base is that commit reads the baseline.
	g("checkout", "-q", "feature")
	appEnv(t, f, "pull_request", head, map[string]any{"pull_request": prJSON(7, base, head, "Octo/Widget")})
	out, err = cli(t, "app", "run", src, "--rules", rulesDir, "--data-dir", t.TempDir(), "--baseline", baseline)
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if !strings.Contains(out, "base: the baseline of") || strings.Contains(out, "scanned the merge base") {
		t.Errorf("the baseline was not used:\n%s", out)
	}
	if len(f.comments) != 1 || !strings.Contains(f.comments[0].Body, "1 new problem, 1 fixed") {
		t.Errorf("comments: %+v", f.comments)
	}
	if pv := f.preview; len(pv) != 1 || pv[0].body["base"] == nil {
		t.Errorf("the baseline's PRI facts were not the base: %+v", pv)
	}
}

func dispatchEvent(command, pr, findingID string) map[string]any {
	return map[string]any{"inputs": map[string]any{"command": command, "pr": pr, "finding": findingID, "requested_by": "octocat"}}
}

func TestAppRunFixOpensAPullRequestIntoTheHeadBranch(t *testing.T) {
	rulesDir, src, base, head, g := appRepo(t)
	g("checkout", "-q", "main") // a workflow_dispatch run checks out the default branch
	f := newFakeAppWorld(t)
	f.pulls[7] = prJSON(7, base, head, "Octo/Widget")
	appEnv(t, f, "workflow_dispatch", base, dispatchEvent("fix", "7", "all"))
	out, err := cli(t, "app", "run", src, "--rules", rulesDir, "--data-dir", t.TempDir(), "--baseline", filepath.Join(t.TempDir(), "b.json"))
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	noToken(t, "the output", out)
	if len(f.tokenSteps) != 1 || f.tokenSteps[0] != "fix" {
		t.Errorf("token steps %v", f.tokenSteps)
	}
	blobs := f.find("POST", "git/blobs")
	if len(blobs) != 1 {
		t.Fatalf("blobs: %+v", f.calls())
	}
	content, _ := base64.StdEncoding.DecodeString(blobs[0].body["content"].(string))
	if !strings.HasPrefix(string(content), "import requests\n\n\ndef pull(u):\n    return requests.get(u, timeout=5)") {
		t.Errorf("fixed file:\n%s", content)
	}
	trees := f.find("POST", "git/trees")
	if len(trees) != 1 || trees[0].body["base_tree"] != g("rev-parse", head+"^{tree}") {
		t.Fatalf("trees: %+v", trees)
	}
	if e := trees[0].body["tree"].([]any)[0].(map[string]any); e["path"] != "svc/new.py" || e["mode"] != "100644" || e["sha"] != "b10b" {
		t.Errorf("tree entry: %v", e)
	}
	commits := f.find("POST", "git/commits")
	if len(commits) != 1 || fmt.Sprint(commits[0].body["parents"]) != "["+head+"]" || commits[0].body["tree"] != "7ree" {
		t.Fatalf("commits: %+v", commits)
	}
	refs := f.find("POST", "git/refs")
	if len(refs) != 1 || refs[0].body["ref"] != "refs/heads/"+brand.ProductName+"/fix-7-c0ffee1" || refs[0].body["sha"] != "c0ffee1234567890c0ffee1234567890c0ffee12" {
		t.Fatalf("refs: %+v", refs)
	}
	pulls := f.find("POST", "pulls")
	if len(pulls) != 1 {
		t.Fatalf("pulls: %+v", pulls)
	}
	p := pulls[0].body
	if p["base"] != "feature" || p["head"] != brand.ProductName+"/fix-7-c0ffee1" || p["title"] != brand.DisplayName+" fix: Marker check in svc/new.py" ||
		!strings.Contains(p["body"].(string), "Requested by @octocat on #7") || !strings.Contains(p["body"].(string), "never merges") {
		t.Errorf("pull request: %v", p)
	}
	if len(f.comments) != 1 || f.comments[0].Issue != 7 || !strings.Contains(f.comments[0].Body, f.URL+"/pull/8") ||
		!strings.HasPrefix(f.comments[0].Body, "@octocat ") {
		t.Errorf("reply: %+v", f.comments)
	}
	// Proposals only: nothing merged, no existing ref moved, nothing else written.
	for _, c := range f.writes() {
		switch {
		case c.method != "POST", strings.Contains(c.path, "merge"):
			t.Errorf("fix called %s %s", c.method, c.path)
		}
	}
	if n := worktrees(t, g); n != 1 {
		t.Errorf("%d worktrees left", n)
	}
	if st := g("status", "--porcelain"); st != "" {
		t.Errorf("the checkout was changed:\n%s", st)
	}
}

func TestAppRunFixRefusesForksAndUnknownFindings(t *testing.T) {
	rulesDir, src, base, head, g := appRepo(t)
	g("checkout", "-q", "main")
	f := newFakeAppWorld(t)
	f.pulls[7] = prJSON(7, base, head, "Evil/Widget")
	appEnv(t, f, "workflow_dispatch", base, dispatchEvent("fix", "7", "all"))
	args := []string{"app", "run", src, "--rules", rulesDir, "--data-dir", t.TempDir(), "--baseline", filepath.Join(t.TempDir(), "b.json")}
	if out, err := cli(t, args...); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if len(f.comments) != 1 || !strings.Contains(f.comments[0].Body, "comes from a fork") {
		t.Fatalf("fork reply: %+v", f.comments)
	}
	if len(f.writes()) != 1 {
		t.Errorf("a fork's fix wrote %+v", f.writes())
	}

	f.pulls[7] = prJSON(7, base, head, "Octo/Widget")
	appEnv(t, f, "workflow_dispatch", base, dispatchEvent("fix", "7", "f-000000000000"))
	if out, err := cli(t, args...); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if len(f.comments) != 2 || !strings.Contains(f.comments[1].Body, "There is no finding `f-000000000000`") {
		t.Fatalf("unknown finding reply: %+v", f.comments)
	}
	if len(f.find("POST", "git/blobs")) != 0 {
		t.Error("an unknown finding made a commit")
	}
}

func TestAppRunFixNeverTouchesWorkflows(t *testing.T) {
	dir := t.TempDir()
	r := &appRunner{ctx: context.Background(), root: dir}
	fix := &finding.Fix{Kind: finding.FixTemplate, Patch: "+x", Edits: []finding.TextEdit{{Line: 1, Col: 1, Text: "x"}}}
	var fs []finding.Finding
	for i, p := range []string{".github/workflows/ci.py", "./.github/workflows/x/a.py", ".GitHub/Workflows/b.py"} {
		fs = append(fs, finding.Finding{ID: fmt.Sprintf("f-%d", i), Fix: fix, Location: finding.Location{File: p, StartLine: 1}})
	}
	plan := r.planFixes(dir, "HEAD", fs)
	if len(plan.files) != 0 || len(plan.refused) != 3 || !strings.Contains(plan.refused[0], ".github/workflows") {
		t.Fatalf("plan: %+v", plan)
	}
}

func TestAppRunExplainAndRescan(t *testing.T) {
	rulesDir, src, base, head, g := appRepo(t)
	g("checkout", "-q", "main")
	f := newFakeAppWorld(t)
	f.pulls[7] = prJSON(7, base, head, "Octo/Widget")
	args := []string{"app", "run", src, "--rules", rulesDir, "--data-dir", t.TempDir(), "--baseline", filepath.Join(t.TempDir(), "b.json")}

	// rescan: the pull request flow, at the pull request's current head.
	appEnv(t, f, "workflow_dispatch", base, dispatchEvent("rescan", "7", ""))
	if out, err := cli(t, args...); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	crs := f.find("POST", "check-runs")
	if len(crs) != 1 || crs[0].body["head_sha"] != head || len(f.comments) != 1 || !strings.Contains(f.comments[0].Body, "1 new problem, 1 fixed") {
		t.Fatalf("rescan: %+v %+v", crs, f.comments)
	}
	if n := worktrees(t, g); n != 1 {
		t.Errorf("%d worktrees left", n)
	}

	// explain: the reasoning of one finding, as a comment.
	g("checkout", "-q", "feature")
	out, err := cli(t, "scan", src, "--rules", rulesDir, "--format", "json")
	if err != nil {
		t.Fatal(err)
	}
	var rep struct {
		Findings []struct {
			ID       string
			Location struct{ File string }
		}
	}
	_ = json.Unmarshal([]byte(out), &rep)
	id := ""
	for _, fd := range rep.Findings {
		if fd.Location.File == "svc/new.py" {
			id = fd.ID
		}
	}
	g("checkout", "-q", "main")
	appEnv(t, f, "workflow_dispatch", base, dispatchEvent("explain", "7", id))
	if out, err := cli(t, args...); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	c := f.comments[len(f.comments)-1]
	if id == "" || c.Issue != 7 || !strings.Contains(c.Body, "why `"+id+"`") || !strings.Contains(c.Body, "1. What matched") ||
		!strings.Contains(c.Body, "timeout=5") || strings.Contains(c.Body, "LOGICMARKER") {
		t.Errorf("explain (%s):\n%s", id, c.Body)
	}
}

func TestAppRunDryRunPostsNothing(t *testing.T) {
	rulesDir, src, base, head, _ := appRepo(t)
	f := newFakeAppWorld(t)
	appEnv(t, f, "pull_request", head, map[string]any{"pull_request": prJSON(7, base, head, "Octo/Widget")})
	out, err := cli(t, "app", "run", src, "--rules", rulesDir, "--data-dir", t.TempDir(), "--baseline", filepath.Join(t.TempDir(), "b.json"), "--dry-run")
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if len(f.writes()) != 0 || len(f.preview) != 0 {
		t.Errorf("dry run wrote: %+v, %d previews", f.writes(), len(f.preview))
	}
	for _, want := range []string{"dry run: would POST " + "/repos/Octo/Widget/check-runs", "dry run: would ask", `"repository": "Octo/Widget"`} {
		if !strings.Contains(out, want) {
			t.Errorf("no %q in\n%s", want, out)
		}
	}
	noToken(t, "the dry run", out)
}

// cloud: false in the workflow sets TOMOSU_CLOUD_ENABLED=false: app run
// then sends nothing to the cloud (no PRI if merged, no badge, not even an
// OIDC token for it), while the app itself (the app service's token, the
// check run, the comment) still works.
func TestAppRunCloudOffSendsNothingToTheCloud(t *testing.T) {
	rulesDir, src, base, head, g := appRepo(t)
	f := newFakeAppWorld(t)
	t.Setenv(brand.Env("CLOUD_ENABLED"), "false")
	args := func(extra ...string) []string {
		return append([]string{"app", "run", src, "--rules", rulesDir, "--data-dir", t.TempDir(), "--baseline", filepath.Join(t.TempDir(), "b.json")}, extra...)
	}

	appEnv(t, f, "pull_request", head, map[string]any{"pull_request": prJSON(7, base, head, "Octo/Widget")})
	out, err := cli(t, args()...)
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if len(f.preview) != 0 || !strings.Contains(out, "PRI if merged is left out: nothing is sent") {
		t.Errorf("cloud off: %d previews\n%s", len(f.preview), out)
	}
	if len(f.tokenSteps) != 1 || len(f.find("POST", "check-runs")) != 1 || len(f.comments) != 1 || strings.Contains(f.comments[0].Body, "PRI if merged") {
		t.Errorf("the app's own work: tokens %v, comments %+v", f.tokenSteps, f.comments)
	}

	// A dry run does not pretend it would ask.
	out, err = cli(t, args("--dry-run")...)
	if err != nil || strings.Contains(out, "would ask") {
		t.Errorf("dry run with the cloud off: %v\n%s", err, out)
	}

	g("checkout", "-q", "main")
	appEnv(t, f, "push", base, map[string]any{"ref": "refs/heads/main", "after": base})
	out, err = cli(t, args("--publish-badge")...)
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if f.publish != 0 || !strings.Contains(out, "the PRI badge was not refreshed: nothing is sent") {
		t.Errorf("cloud off: %d publishes\n%s", f.publish, out)
	}
	for _, aud := range f.audiences {
		if aud != f.URL+"/app" {
			t.Errorf("an OIDC token was asked for %q with the cloud off", aud)
		}
	}
}

func TestAppRunOutsideActions(t *testing.T) {
	withEnv(t, map[string]string{})
	if _, err := cli(t, "app", "run"); err == nil || !strings.Contains(err.Error(), "GitHub Actions") {
		t.Errorf("outside Actions: %v", err)
	}
}
