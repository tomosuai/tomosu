// Copyright 2026 Tomosu AI Inc and the Tomosu contributors
// SPDX-License-Identifier: AGPL-3.0-only
// Additional terms under AGPL section 7 apply: see ADDITIONAL-TERMS.md.

package main

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/tomosuai/tomosu/engine/ghapp"
	"github.com/tomosuai/tomosu/engine/ui"
)

func TestContributionsUseTheRulesFolderNames(t *testing.T) {
	if got := ruleFolder("23", "File handle leaks on error"); got != "23.file-handle-leaks-on-error" {
		t.Fatalf("folder: %s", got)
	}
	d := inRulesLayout(ui.ContributionDraft{Files: map[string]string{
		"contributions/23.proposed-file-handle-leaks-on-error/check.yaml":          "checks:\n  - id: 23.proposed-file-handle-leaks-on-error\n    name: File handle leaks on error\n",
		"contributions/23.proposed-file-handle-leaks-on-error/tests/negative/a.py": "x = 1\n",
	}}, "23.file-handle-leaks-on-error")
	check := d.Files["rules/v1/pre-merge/python/23.file-handle-leaks-on-error/check.yaml"]
	if !strings.Contains(check, "id: 23.file-handle-leaks-on-error\n") || strings.Contains(check, "proposed") {
		t.Fatalf("the rule takes its folder's name as its id:\n%s", check)
	}
	if _, ok := d.Files["rules/v1/pre-merge/python/23.file-handle-leaks-on-error/tests/negative/a.py"]; !ok {
		t.Fatalf("examples go under the rule's folder: %v", d.Files)
	}
}

// A proposal is one file straight in the contributions folder, and its
// commit message carries the contribution id GitHub copies into the pull
// request.
func TestProposalFileAndID(t *testing.T) {
	d := ui.ContributionDraft{Kind: "rule", Title: "New rule", Source: "rule:23.client-per-request.custom", SignOff: "Ana B <ana@example.com>",
		Files: map[string]string{"contributions/23.client-per-request.custom/check.yaml": "checks: []\n"}}
	link, err := proposeLink("tomosuai/tomosu", d, "23.new-client-or-pool-created-per-request", "c-1234abcd")
	if err != nil {
		t.Fatal(err)
	}
	u, _ := url.Parse(link)
	name := u.Query().Get("filename")
	if name != "contributions/23.new-client-or-pool-created-per-request-rule-c-1234abcd.md" || strings.Count(name, "/") != 1 {
		t.Fatalf("file: %s", name)
	}
	if msg := u.Query().Get("message"); !strings.Contains(msg, "contribution c-1234abcd") || !strings.Contains(msg, "Signed-off-by: Ana B <ana@example.com>") {
		t.Fatalf("message: %s", msg)
	}
}

// A proposal is followed to the pull request it became: merged shows as
// finished; one with no pull request yet stays as it was.
func TestRefreshProposals(t *testing.T) {
	gh := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query().Get("q")
		w.Header().Set("Content-Type", "application/json")
		if r.URL.Path == "/search/issues" && strings.Contains(q, `"c-merged1"`) && strings.Contains(q, "repo:tomosuai/tomosu") {
			fmt.Fprint(w, `{"items":[{"number":42,"state":"closed","html_url":"https://github.com/tomosuai/tomosu/pull/42","pull_request":{"merged_at":"2026-11-15T10:00:00Z"}}]}`)
			return
		}
		fmt.Fprint(w, `{"items":[]}`)
	}))
	defer gh.Close()
	dir := t.TempDir()
	for _, id := range []string{"c-merged1", "c-waiting"} {
		_ = saveContrib(dir, contribRecord{Contribution: ui.Contribution{ID: id, Kind: "rule", Title: id, Status: "pull request started on GitHub",
			Target: "tomosuai/tomosu", URL: "https://github.com/tomosuai/tomosu/new/main?x"}})
	}
	c := &console{dataDir: dir}
	c.RefreshProposals(context.Background(), "", ghapp.HostsFor(gh.URL, gh.URL))
	got := map[string]contribRecord{}
	for _, r := range loadContribs(dir) {
		got[r.ID] = r
	}
	if r := got["c-merged1"]; r.Status != proposalMerged || r.Contribution.PR != 42 || r.URL != "https://github.com/tomosuai/tomosu/pull/42" {
		t.Fatalf("merged proposal: %+v", r)
	}
	if r := got["c-waiting"]; r.Status != "pull request started on GitHub" {
		t.Fatalf("a proposal with no pull request yet changed: %+v", r)
	}
}

// A contributed rule lands under rules/v1 by kind and language.
func TestContributionLayoutByKindAndLanguage(t *testing.T) {
	for check, want := range map[string]string{
		"checks:\n  - id: x\n": "pre-merge/python",
		"checks:\n  - id: x\n    kind: pre-merge\n    scope: {languages: [go]}\n": "pre-merge/go",
		"checks:\n  - id: x\n    scope: {languages: [typescript]}\n":              "pre-merge/javascript",
		"checks:\n  - id: x\n    scope:\n      languages:\n        - rust\n":      "pre-merge/rust",
		"checks:\n  - id: R11.x\n    kind: runtime\n":                             "runtime",
	} {
		if got := layoutDir(check); got != want {
			t.Errorf("layoutDir(%q) = %s, want %s", check, got, want)
		}
	}
}
