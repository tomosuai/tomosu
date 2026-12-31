// Copyright 2026 Tomosu AI Inc and the Tomosu contributors
// SPDX-License-Identifier: AGPL-3.0-only
// Additional terms under AGPL section 7 apply: see ADDITIONAL-TERMS.md.

package appsvc

import (
	"net/http"
	"reflect"
	"testing"

	"github.com/tomosuai/tomosu/engine/appcontract"
)

// fromPull makes the OIDC token a run's for event at refs/pull/<ref>/merge.
func fromPull(event, ref string) func(h, c map[string]any) {
	return func(h, c map[string]any) { c["event_name"], c["ref"] = event, ref }
}

// pullEnv is installation 7 with acme/shop, whose pull requests are #17
// (same repository), #18 (a fork) and #19 (a deleted fork), with its
// token events sent to k.
func pullEnv(t *testing.T, k *testSink) *env {
	t.Helper()
	var e *env
	if k != nil {
		e = newEnv(t, withEvents(k, nil, nil))
	} else {
		e = newEnv(t)
	}
	e.install()
	shop := e.gh.repos.add(repoA, "acme/shop")
	e.gh.repos.do(func() {
		shop.pulls = append(shop.pulls,
			&fakePull{Number: 17, Head: "feature", Base: "main", HeadRepo: "acme/shop", Open: true},
			&fakePull{Number: 18, Head: "main", Base: "main", HeadRepo: "mallory/shop", Open: true},
			&fakePull{Number: 19, Head: "gone", Base: "main", HeadRepo: "", Open: true})
	})
	return e
}

// A pull request run from the same repository gets its token, after the
// service read the pull request with a token that can only read it.
func TestTokenPullRequestFromTheSameRepository(t *testing.T) {
	for _, event := range []string{"pull_request", "pull_request_review", "pull_request_review_comment"} {
		e := pullEnv(t, nil)
		if code, body := e.token(e.oidc("k1", fromPull(event, "refs/pull/17/merge")), `{"step":"scan"}`); code != http.StatusOK {
			t.Fatalf("%s: %d %s", event, code, body)
		}
		calls := e.gh.calls()
		if len(calls) != 2 {
			t.Fatalf("%s: %d token requests, want the pull request check and the scan", event, len(calls))
		}
		if !reflect.DeepEqual(calls[0].Body.Permissions, map[string]string{"pull_requests": "read", "metadata": "read"}) ||
			!reflect.DeepEqual(calls[0].Body.RepositoryIDs, []int64{repoA}) {
			t.Errorf("%s: the check's token: %+v", event, calls[0].Body)
		}
		if !reflect.DeepEqual(calls[1].Body.Permissions, StepPermissions["scan"]) {
			t.Errorf("%s: the scan token: %+v", event, calls[1].Body)
		}
		if got := e.gh.repos.find(http.MethodGet, "/pulls/17"); len(got) != 1 || got[0].Path != "/repos/acme/shop/pulls/17" {
			t.Errorf("%s: pull request reads %+v", event, got)
		}
	}
}

// A pull request from a fork gets nothing, even when GitHub gave its run an
// OIDC token (a private repository that sends write tokens to fork pull
// requests); so does a deleted fork's, and a run whose ref names no pull
// request. Each is a token.refused, reason fork.
func TestTokenPullRequestFromAForkRefused(t *testing.T) {
	k := newTestSink(t)
	e := pullEnv(t, k)
	for _, tc := range []struct {
		name, event, ref string
		githubCalls      int // token requests: the check's only, or none
	}{
		{"a fork", "pull_request", "refs/pull/18/merge", 1},
		{"a deleted fork", "pull_request", "refs/pull/19/merge", 1},
		{"a fork, from a review", "pull_request_review", "refs/pull/18/merge", 1},
		{"a branch ref", "pull_request", "refs/heads/main", 0},
		{"no ref", "pull_request", "", 0},
		{"the head ref", "pull_request", "refs/pull/17/head", 0},
		{"not a number", "pull_request", "refs/pull/x/merge", 0},
		{"zero", "pull_request", "refs/pull/0/merge", 0},
	} {
		before := len(e.gh.calls())
		code, body := e.token(e.oidc("k1", fromPull(tc.event, tc.ref)), `{"step":"scan"}`)
		if code != http.StatusForbidden {
			t.Errorf("%s: %d %s", tc.name, code, body)
		}
		calls := e.gh.calls()[before:]
		if len(calls) != tc.githubCalls {
			t.Errorf("%s: %d token requests, want %d", tc.name, len(calls), tc.githubCalls)
		}
		for _, c := range calls {
			if c.Body.Permissions["pull_requests"] != "read" || len(c.Body.Permissions) != 2 {
				t.Errorf("%s: a token beyond the check: %+v", tc.name, c.Body)
			}
		}
	}
	e.srv.Close()
	got := find(k.events(), appcontract.EventTokenRefused, appcontract.ReasonFork)
	if len(got) != 8 {
		t.Fatalf("%d token.refused fork events, want 8", len(got))
	}
	for _, ev := range got {
		checkEvent(t, ev)
	}
	want := `{` + acmeAccount + `,"detail":{"event_name":"pull_request","reason":"fork","step":"scan"},"event":"token.refused","installation_id":7,"pr":null,"repository":{"full_name":"acme/shop","id":101}}`
	if without(got[0]) != want {
		t.Errorf("event:\n got %s\nwant %s", without(got[0]), want)
	}
	if n := len(find(k.events(), appcontract.EventTokenIssued, "")); n != 0 {
		t.Errorf("%d tokens issued", n)
	}
}

// When GitHub cannot say whether the pull request is from a fork, the run
// gets nothing: 502, as for any GitHub error.
func TestTokenPullRequestGitHubError(t *testing.T) {
	e := pullEnv(t, nil)
	if code, body := e.token(e.oidc("k1", fromPull("pull_request", "refs/pull/404/merge")), ""); code != http.StatusBadGateway {
		t.Errorf("a pull request GitHub does not know: %d %s", code, body)
	}
	e.gh.mu.Lock()
	e.gh.failTokens = true
	e.gh.mu.Unlock()
	if code, body := e.token(e.oidc("k1", fromPull("pull_request", "refs/pull/17/merge")), ""); code != http.StatusBadGateway {
		t.Errorf("no token to read the pull request: %d %s", code, body)
	}
	for _, c := range e.gh.calls() {
		if reflect.DeepEqual(c.Body.Permissions, StepPermissions["scan"]) {
			t.Errorf("a scan token was asked for: %+v", c.Body)
		}
	}
}

func TestPullNumber(t *testing.T) {
	for ref, want := range map[string]int{
		"refs/pull/1/merge": 1, "refs/pull/12345/merge": 12345,
		"refs/pull/0/merge": 0, "refs/pull/01/merge": 0, "refs/pull/1/head": 0, "refs/pull/-1/merge": 0,
		"refs/pull/1/merge/x": 0, "refs/heads/main": 0, "": 0, "refs/pull/99999999999/merge": 0,
	} {
		if got := pullNumber(ref); got != want {
			t.Errorf("pullNumber(%q) = %d, want %d", ref, got, want)
		}
	}
}
