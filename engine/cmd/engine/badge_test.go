// Copyright 2026 Tomosu AI Inc and the Tomosu contributors
// SPDX-License-Identifier: AGPL-3.0-only
// Additional terms under AGPL section 7 apply: see ADDITIONAL-TERMS.md.

package main

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/tomosuai/tomosu/engine/finding"
	"github.com/tomosuai/tomosu/engine/internal/brand"
	"github.com/tomosuai/tomosu/engine/rules"
)

// badgeCheckout is the scan fixture as a clean git checkout of a GitHub
// repository, with its commit.
func badgeCheckout(t *testing.T) (rulesDir, src, commit string) {
	t.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("no git")
	}
	rulesDir, src = scanFixture(t)
	// These tests score with rules from a folder; a real badge refuses them.
	badgeLocalRulesOK = true
	t.Cleanup(func() { badgeLocalRulesOK = false })
	// A rule that counts for PRI says what it is about (detect.applies).
	scored := strings.Replace(markerCheck, "      condition: |-", "      applies: site.callee.matches(params.LOGICMARKER_PARAM)\n      condition: |-", 1)
	if err := os.WriteFile(filepath.Join(rulesDir, "checks", "01.marker", "check.yaml"), []byte(scored), 0o644); err != nil {
		t.Fatal(err)
	}
	g := func(args ...string) string {
		cmd := exec.Command("git", append([]string{"-C", src, "-c", "user.email=t@example.com", "-c", "user.name=t", "-c", "commit.gpgsign=false"}, args...)...)
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
		return strings.TrimSpace(string(out))
	}
	g("init", "-q", "-b", "main")
	g("add", ".")
	g("commit", "-qm", "init")
	g("remote", "add", "origin", "https://github.com/Octo/Widget.git")
	return rulesDir, src, g("rev-parse", "HEAD")
}

type publishCall struct {
	auth string
	body map[string]any
}

// fakeBadgeCloud stands in for Tomosu cloud (the pass and publish calls) and
// for GitHub Actions' token endpoint.
type fakeBadgeCloud struct {
	*httptest.Server
	mu       sync.Mutex
	publish  []publishCall
	commit   string
	refuse   string // a refusal code for publish, "" to accept
	tokenAud string
}

func newFakeBadgeCloud(t *testing.T, commit string) *fakeBadgeCloud {
	f := &fakeBadgeCloud{commit: commit}
	f.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/oidc":
			f.mu.Lock()
			f.tokenAud = r.URL.Query().Get("audience")
			f.mu.Unlock()
			_ = json.NewEncoder(w).Encode(map[string]string{"value": "actions-oidc-token"})
		case "/api/v1/badge/pass":
			_ = json.NewEncoder(w).Encode(map[string]string{"pass": "laptop-pass", "action": "publish", "repository": "Octo/Widget",
				"repository_id": "42", "default_branch": "main", "commit": f.commit})
		case "/api/v1/badge/publish":
			var b map[string]any
			_ = json.NewDecoder(r.Body).Decode(&b)
			f.mu.Lock()
			f.publish = append(f.publish, publishCall{auth: r.Header.Get("Authorization"), body: b})
			refuse := f.refuse
			f.mu.Unlock()
			if refuse != "" {
				w.WriteHeader(http.StatusForbidden)
				_ = json.NewEncoder(w).Encode(map[string]string{"message": refuse})
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"repository": "Octo/Widget", "pri": 71, "band": "Good", "color": "amber", "label": "self-reported",
				"badge_url": "https://site.test/badge/Octo/Widget.svg", "report_url": "https://site.test/report/Octo/Widget",
				"markdown": "[![PRI](https://site.test/badge/Octo/Widget.svg)](https://site.test/report/Octo/Widget)"})
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(f.Close)
	t.Setenv(brand.Env("CLOUD_URL"), f.URL)
	return f
}

// fakeBadgeBrowser plays the person's browser: it records the sign-in address and
// goes straight back to the CLI's listener with a code, as GitHub and the
// cloud would after a successful sign-in.
func fakeBadgeBrowser(t *testing.T) *[]string {
	var started []string
	old := browserOpener
	browserOpener = func(start string) {
		started = append(started, start)
		u, _ := url.Parse(start)
		q := u.Query()
		go func() {
			resp, err := http.Get(q.Get("return") + "?" + url.Values{"code": {"one-time"}, "state": {q.Get("state")}}.Encode())
			if err == nil {
				_, _ = io.Copy(io.Discard, resp.Body)
				resp.Body.Close()
			}
		}()
	}
	t.Cleanup(func() { browserOpener = old })
	return &started
}

func withEnv(t *testing.T, env map[string]string) {
	old := getenv
	getenv = func(k string) string { return env[k] }
	t.Cleanup(func() { getenv = old })
}

func TestScanPublishBadgeFromActionsRefreshesAndOnlyWarns(t *testing.T) {
	rulesDir, src, commit := badgeCheckout(t)
	f := newFakeBadgeCloud(t, commit)
	env := map[string]string{"GITHUB_ACTIONS": "true", "GITHUB_REPOSITORY": "Octo/Widget", "GITHUB_SHA": commit, "GITHUB_EVENT_NAME": "push",
		"GITHUB_REF_TYPE": "branch", "GITHUB_REF_NAME": "main", "ACTIONS_ID_TOKEN_REQUEST_URL": f.URL + "/oidc?api-version=2.0",
		"ACTIONS_ID_TOKEN_REQUEST_TOKEN": "req"}
	withEnv(t, env)

	out, err := cli(t, "scan", src, "--rules", rulesDir, "--publish-badge")
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if !strings.Contains(out, "PRI badge refreshed: Octo/Widget scores 71") {
		t.Errorf("output:\n%s", out)
	}
	if len(f.publish) != 1 {
		t.Fatalf("publish calls: %d", len(f.publish))
	}
	p := f.publish[0]
	if p.auth != "Bearer actions-oidc-token" || f.tokenAud != f.URL {
		t.Errorf("auth %q, audience %q", p.auth, f.tokenAud)
	}
	if p.body["repository"] != "Octo/Widget" || p.body["commit"] != commit || p.body["branch"] != "main" {
		t.Errorf("body: %v", p.body)
	}
	target, _ := p.body["target"].(map[string]any)
	if target == nil || target["kind"] != "repo" || target["dev"] == nil || target["prod"] != nil {
		t.Errorf("target: %v", target)
	}
	raw, _ := json.Marshal(p.body)
	for _, leak := range []string{"svc/client.py", "client.py", "fetch", "01.marker", "Marker check"} {
		if strings.Contains(string(raw), leak) {
			t.Errorf("the badge sent %q: %s", leak, raw)
		}
	}

	// Refused by the cloud, or a pull request run: a warning, and the scan's own result stands.
	f.refuse = "not_published"
	out, err = cli(t, "scan", src, "--rules", rulesDir, "--publish-badge", "--exit-code")
	if code, ok := err.(codeError); !ok || code.code != exitFindings {
		t.Fatalf("the scan's own exit code changed: %v", err)
	}
	if !strings.Contains(out, "warning: the PRI badge was not refreshed: this repository has no published badge") {
		t.Errorf("output:\n%s", out)
	}
	env["GITHUB_EVENT_NAME"] = "pull_request"
	before := len(f.publish)
	out, err = cli(t, "scan", src, "--rules", rulesDir, "--publish-badge")
	if err != nil || len(f.publish) != before || !strings.Contains(out, "never a pull request") {
		t.Fatalf("a pull request run sent a badge: %v\n%s", err, out)
	}
}

func TestScanPublishBadgeFromTerminalAsksOnceAndPrintsTheLine(t *testing.T) {
	rulesDir, src, commit := badgeCheckout(t)
	f := newFakeBadgeCloud(t, commit)
	withEnv(t, map[string]string{})
	startedP := fakeBadgeBrowser(t)

	// "no" sends nothing
	confirmInput = strings.NewReader("n\n")
	out, err := cli(t, "scan", src, "--rules", rulesDir, "--publish-badge")
	if err == nil || len(f.publish) != 0 || len(*startedP) != 0 || !strings.Contains(out, "Not sent: code, findings, file names, who you are") ||
		!strings.Contains(out, "Exactly this request body:") {
		t.Fatalf("declined: %v, %d publishes\n%s", err, len(f.publish), out)
	}

	confirmInput = strings.NewReader("y\n")
	out, err = cli(t, "scan", src, "--rules", rulesDir, "--publish-badge")
	confirmInput = nil
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if !strings.Contains(out, "[![PRI](https://site.test/badge/Octo/Widget.svg)](https://site.test/report/Octo/Widget)") {
		t.Errorf("no Markdown line:\n%s", out)
	}
	if started := *startedP; len(started) != 1 || !strings.Contains(started[0], "/api/v1/badge/auth/start?") || !strings.Contains(started[0], "commit="+commit) {
		t.Errorf("sign-in: %v", started)
	}
	if len(f.publish) != 1 || f.publish[0].auth != "Bearer laptop-pass" || f.publish[0].body["branch"] != "main" {
		t.Fatalf("publish: %+v", f.publish)
	}

	// Asked once per repository: the next publish needs no answer.
	out, err = cli(t, "scan", src, "--rules", rulesDir, "--publish-badge")
	if err != nil || len(f.publish) != 2 {
		t.Fatalf("second publish: %v\n%s", err, out)
	}
}

func TestPublishBadgeNeedsAFullScanOfACleanCheckout(t *testing.T) {
	rulesDir, src, _ := badgeCheckout(t)
	newFakeBadgeCloud(t, "")
	withEnv(t, map[string]string{})
	for _, extra := range [][]string{{"--diff", "HEAD"}, {"--report-shadow"}, {"--exclude", "svc"}, {"--exclude-third-party"}, {"--github", "octo/widget"}} {
		args := append([]string{"scan", src, "--rules", rulesDir, "--publish-badge"}, extra...)
		if extra[0] == "--github" {
			args = []string{"scan", "--rules", rulesDir, "--publish-badge", "--github", "octo/widget"}
		}
		if _, err := cli(t, args...); err == nil || !strings.Contains(err.Error(), "--publish-badge needs a full scan") {
			t.Errorf("%v: %v", extra, err)
		}
	}
	// Rules from a folder are not the rules everyone has.
	badgeLocalRulesOK = false
	if _, err := cli(t, "scan", src, "--rules", rulesDir, "--publish-badge"); err == nil || !strings.Contains(err.Error(), "signed rules") {
		t.Errorf("local rules: %v", err)
	}
	badgeLocalRulesOK = true
	// An uncommitted change: the scan runs, the badge is refused.
	if err := exec.Command("sh", "-c", "echo x >> "+src+"/svc/client.py").Run(); err != nil {
		t.Fatal(err)
	}
	out, err := cli(t, "scan", src, "--rules", rulesDir, "--publish-badge", "--badge-yes")
	if err == nil || !strings.Contains(out+err.Error(), "uncommitted") {
		t.Fatalf("dirty checkout: %v\n%s", err, out)
	}
}

func TestBadgeRemove(t *testing.T) {
	_, src, _ := badgeCheckout(t)
	var unpublished []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/v1/badge/pass":
			_ = json.NewEncoder(w).Encode(map[string]string{"pass": "un-pass", "action": "unpublish", "repository": "Octo/Widget", "default_branch": "main"})
		case "/api/v1/badge/unpublish":
			var b map[string]string
			_ = json.NewDecoder(r.Body).Decode(&b)
			unpublished = append(unpublished, r.Header.Get("Authorization")+" "+b["repository"])
			_, _ = w.Write([]byte(`{"published":false}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	t.Setenv(brand.Env("CLOUD_URL"), srv.URL)
	startedP := fakeBadgeBrowser(t)
	out, err := cli(t, "badge", "remove", src)
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if started := *startedP; len(unpublished) != 1 || unpublished[0] != "Bearer un-pass Octo/Widget" || len(started) != 1 ||
		!strings.Contains(started[0], "action=unpublish") || strings.Contains(started[0], "commit=") {
		t.Fatalf("unpublish: %v, start %v", unpublished, started)
	}
	if !strings.Contains(out, "is removed") {
		t.Errorf("output:\n%s", out)
	}
	if _, err := cli(t, "badge", "remove", "--repo", "not a repo"); err == nil {
		t.Error("a bad --repo was accepted")
	}
}

func TestBadgeLeavesProRulesOut(t *testing.T) {
	checks := []*rules.Check{{ID: "01.community"}, {ID: "01.pro", Tier: rules.TierPro}}
	fs := []finding.Finding{{CheckID: "01.community"}, {CheckID: "01.pro"}}
	keep, kept := badgeRules(checks, fs)
	if len(keep) != 1 || keep[0].ID != "01.community" || len(kept) != 1 || kept[0].CheckID != "01.community" {
		t.Fatalf("checks %v, findings %v", keep, kept)
	}
}
