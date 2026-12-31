// Copyright 2026 Tomosu AI Inc and the Tomosu contributors
// SPDX-License-Identifier: AGPL-3.0-only
// Additional terms under AGPL section 7 apply: see ADDITIONAL-TERMS.md.

package appsvc

import (
	"fmt"
	"net/http"
	"reflect"
	"strings"
	"testing"

	"github.com/tomosuai/tomosu/engine/internal/brand"
)

const (
	testAppID   = 4242 // newEnv's app id
	testFinding = "f-0123456789ab"
	prNumber    = 17
)

var cmdPrefix = "/" + brand.ProductName

func TestParseCommand(t *testing.T) {
	for _, tc := range []struct {
		body          string
		want          Command
		addressed, ok bool
	}{
		{cmdPrefix + " fix " + testFinding, Command{"fix", testFinding}, true, true},
		{"  " + cmdPrefix + "  fix   ALL \r\nthanks!", Command{"fix", "all"}, true, true},
		{cmdPrefix + " explain " + testFinding, Command{"explain", testFinding}, true, true},
		{cmdPrefix + " rescan", Command{"rescan", ""}, true, true},
		{strings.ToUpper(cmdPrefix) + " Rescan\n", Command{"rescan", ""}, true, true},
		{cmdPrefix + " explain all", Command{}, true, false},
		{cmdPrefix + " fix", Command{}, true, false},
		{cmdPrefix + " fix f-123", Command{}, true, false},
		{cmdPrefix + " fix " + testFinding + " now", Command{}, true, false},
		{cmdPrefix + " rescan please", Command{}, true, false},
		{cmdPrefix + " deploy", Command{}, true, false},
		{cmdPrefix, Command{}, true, false},
		{cmdPrefix + "x fix all", Command{}, false, false},
		{"please " + cmdPrefix + " fix all", Command{}, false, false},
		{"looks good\n" + cmdPrefix + " fix all", Command{}, false, false},
		{"", Command{}, false, false},
	} {
		got, addressed, ok := ParseCommand(tc.body)
		if got != tc.want || addressed != tc.addressed || ok != tc.ok {
			t.Errorf("%q: %+v %v %v, want %+v %v %v", tc.body, got, addressed, ok, tc.want, tc.addressed, tc.ok)
		}
	}
}

// cmdEnv has acme/shop installed, with alice (write), max (maintain),
// root (admin), rita (read) and tess (triage); the workflow is on main and
// pull request 17 comes from a branch of the repository itself.
func cmdEnv(t *testing.T) (*env, *fakeRepo) {
	t.Helper()
	e := newEnv(t)
	e.install()
	r := e.gh.repos.add(repoA, "acme/shop")
	e.gh.repos.do(func() {
		r.files["main"][".github/workflows/"+WorkflowFile] = WorkflowYAML("main", "v0")
		r.perms = map[string]string{"alice": "write", "max": "maintain", "root": "admin", "rita": "read", "tess": "triage"}
		r.pulls = append(r.pulls, &fakePull{Number: prNumber, Head: "feature", Base: "main", HeadRepo: "acme/shop", Open: true})
	})
	return e, r
}

func eventRepo() map[string]any {
	return map[string]any{"id": repoA, "full_name": "acme/shop", "default_branch": "main", "name": "shop",
		"owner": map[string]any{"login": "acme", "id": ownerID, "type": "Organization"}}
}

func user(login string) map[string]any { return map[string]any{"login": login, "type": "User"} }

func checkRunEvent(sender map[string]any, appID int64, prs ...int) map[string]any {
	var list []any
	for _, n := range prs {
		list = append(list, map[string]any{"number": n})
	}
	return map[string]any{
		"action":           "requested_action",
		"check_run":        map[string]any{"id": 5, "name": brand.DisplayName, "app": map[string]any{"id": appID, "slug": "x"}, "pull_requests": list},
		"requested_action": map[string]any{"identifier": FixAllAction},
		"repository":       eventRepo(), "installation": map[string]any{"id": 7}, "sender": sender,
	}
}

func commentEvent(sender map[string]any, body string) map[string]any {
	return map[string]any{
		"action":     "created",
		"issue":      map[string]any{"number": prNumber, "pull_request": map[string]any{"url": "x"}},
		"comment":    map[string]any{"id": 555, "body": body, "user": sender},
		"repository": eventRepo(), "installation": map[string]any{"id": 7}, "sender": sender,
	}
}

// send delivers an event, checks it is answered 202, and waits for its work.
func (e *env) send(event string, payload map[string]any) {
	e.t.Helper()
	if code, body := e.webhook(event, payload); code != http.StatusAccepted {
		e.t.Fatalf("%s: %d %s", event, code, body)
	}
	e.srv.queue.wait()
}

func dispatches(e *env) []map[string]any {
	var out []map[string]any
	for _, c := range e.gh.repos.find(http.MethodPost, "/dispatches") {
		if c.Path != "/repos/acme/shop/actions/workflows/"+WorkflowFile+"/dispatches" {
			e.t.Errorf("dispatch to %s", c.Path)
		}
		out = append(out, c.Body)
	}
	return out
}

func comments(e *env) []string {
	var out []string
	for _, c := range e.gh.repos.find(http.MethodPost, "/comments") {
		if !strings.HasSuffix(c.Path, "/issues/17/comments") {
			e.t.Errorf("comment on %s", c.Path)
		}
		out = append(out, c.Body["body"].(string))
	}
	return out
}

func dispatchBody(command, finding, login string) map[string]any {
	return map[string]any{"ref": "main", "inputs": map[string]any{"command": command, "pr": "17", "finding": finding, "requested_by": login}}
}

func TestFixAllButton(t *testing.T) {
	for _, login := range []string{"alice", "max", "root"} {
		e, _ := cmdEnv(t)
		e.send("check_run", checkRunEvent(user(login), testAppID, prNumber))
		got := dispatches(e)
		if len(got) != 1 || !reflect.DeepEqual(got[0], dispatchBody("fix", "all", login)) {
			t.Fatalf("%s: dispatches %v", login, got)
		}
		// Only the dispatch scope's token was minted for it.
		for _, c := range e.gh.calls() {
			if !reflect.DeepEqual(c.Body.Permissions, ServicePermissions["dispatch"]) || !reflect.DeepEqual(c.Body.RepositoryIDs, []int64{repoA}) {
				t.Errorf("%s: token %+v", login, c.Body)
			}
		}
		if n := len(comments(e)); n != 0 {
			t.Errorf("%s: %d comments", login, n)
		}
		assertNoPushOrMerge(t, e.gh.repos)
	}
}

func TestFixAllButtonIgnored(t *testing.T) {
	for name, ev := range map[string]map[string]any{
		"reader":                  checkRunEvent(user("rita"), testAppID, prNumber),
		"triage":                  checkRunEvent(user("tess"), testAppID, prNumber),
		"not a collaborator":      checkRunEvent(user("mallory"), testAppID, prNumber),
		"another app's check run": checkRunEvent(user("alice"), 999, prNumber),
		"a bot":                   checkRunEvent(map[string]any{"login": "helper[bot]", "type": "Bot"}, testAppID, prNumber),
		"no pull request":         checkRunEvent(user("alice"), testAppID),
		"another button": func() map[string]any {
			ev := checkRunEvent(user("alice"), testAppID, prNumber)
			ev["requested_action"] = map[string]any{"identifier": "deploy"}
			return ev
		}(),
		"rerequested, not a button": func() map[string]any {
			ev := checkRunEvent(user("alice"), testAppID, prNumber)
			ev["action"] = "rerequested"
			return ev
		}(),
	} {
		e, _ := cmdEnv(t)
		e.send("check_run", ev)
		if got := dispatches(e); len(got) != 0 {
			t.Errorf("%s: dispatched %v", name, got)
		}
		if got := comments(e); len(got) != 0 {
			t.Errorf("%s: commented %v", name, got)
		}
		for _, c := range e.gh.repos.recorded() {
			if c.Method != http.MethodGet {
				t.Errorf("%s: %s %s", name, c.Method, c.Path)
			}
		}
	}
}

func TestCommentCommands(t *testing.T) {
	for _, tc := range []struct{ body, command, finding string }{
		{cmdPrefix + " fix " + testFinding, "fix", testFinding},
		{cmdPrefix + " fix all", "fix", "all"},
		{cmdPrefix + " explain " + testFinding, "explain", testFinding},
		{cmdPrefix + " rescan", "rescan", ""},
	} {
		e, _ := cmdEnv(t)
		e.send("issue_comment", commentEvent(user("alice"), tc.body))
		got := dispatches(e)
		if len(got) != 1 || !reflect.DeepEqual(got[0], dispatchBody(tc.command, tc.finding, "alice")) {
			t.Fatalf("%q: dispatches %v", tc.body, got)
		}
		reacts := e.gh.repos.find(http.MethodPost, "/reactions")
		if len(reacts) != 1 || reacts[0].Path != "/repos/acme/shop/issues/comments/555/reactions" || reacts[0].Body["content"] != "eyes" {
			t.Fatalf("%q: reactions %+v", tc.body, reacts)
		}
		if got := comments(e); len(got) != 0 {
			t.Errorf("%q: replies %v", tc.body, got)
		}
		assertNoPushOrMerge(t, e.gh.repos)
	}
}

func TestCommentCommandsIgnored(t *testing.T) {
	notPR := commentEvent(user("alice"), cmdPrefix+" rescan")
	notPR["issue"] = map[string]any{"number": prNumber}
	edited := commentEvent(user("alice"), cmdPrefix+" rescan")
	edited["action"] = "edited"
	botByUser := commentEvent(user("alice"), cmdPrefix+" rescan")
	botByUser["comment"].(map[string]any)["user"] = map[string]any{"login": brand.ProductName + "[bot]", "type": "Bot"}
	for name, tc := range map[string]struct {
		ev         map[string]any
		githubCall bool // the permission check
	}{
		"a bot":                {commentEvent(map[string]any{"login": "ci[bot]", "type": "Bot"}, cmdPrefix+" fix all"), false},
		"a bot's comment":      {botByUser, false},
		"a reader":             {commentEvent(user("rita"), cmdPrefix+" fix all"), true},
		"not a collaborator":   {commentEvent(user("mallory"), cmdPrefix+" rescan"), true},
		"a reader's unknown":   {commentEvent(user("rita"), cmdPrefix+" deploy"), true},
		"an issue":             {notPR, false},
		"an edit":              {edited, false},
		"an ordinary comment":  {commentEvent(user("alice"), "LGTM"), false},
		"the command mid-text": {commentEvent(user("alice"), "try "+cmdPrefix+" rescan"), false},
	} {
		e, _ := cmdEnv(t)
		e.send("issue_comment", tc.ev)
		for _, c := range e.gh.repos.recorded() {
			if c.Method != http.MethodGet {
				t.Errorf("%s: %s %s", name, c.Method, c.Path)
			}
		}
		if n := len(e.gh.repos.recorded()); (n > 0) != tc.githubCall {
			t.Errorf("%s: %d calls to GitHub", name, n)
		}
	}
}

func TestCommentUnknownCommand(t *testing.T) {
	e, _ := cmdEnv(t)
	e.send("issue_comment", commentEvent(user("alice"), cmdPrefix+" deploy now"))
	got := comments(e)
	if len(got) != 1 || !strings.Contains(got[0], "`"+cmdPrefix+" fix <finding>`") || strings.HasPrefix(got[0], cmdPrefix) {
		t.Fatalf("usage replies: %q", got)
	}
	if n := len(dispatches(e)); n != 0 {
		t.Fatalf("an unknown command was dispatched")
	}
	// The reply token is the reply scope's.
	var scopes []map[string]string
	for _, c := range e.gh.calls() {
		scopes = append(scopes, c.Body.Permissions)
	}
	if !reflect.DeepEqual(scopes, []map[string]string{ServicePermissions["dispatch"], ServicePermissions["reply"]}) {
		t.Fatalf("token scopes: %v", scopes)
	}
	// The app's own reply comes back as a bot comment and is ignored.
	e.send("issue_comment", commentEvent(map[string]any{"login": brand.ProductName + "[bot]", "type": "Bot"}, got[0]))
	if n := len(comments(e)); n != 1 {
		t.Fatalf("the app answered itself: %d replies", n)
	}
}

func TestCommentFixOnFork(t *testing.T) {
	for _, headRepo := range []string{"mallory/shop", ""} {
		e, r := cmdEnv(t)
		e.gh.repos.do(func() { r.pulls[0].HeadRepo = headRepo })
		e.send("issue_comment", commentEvent(user("alice"), cmdPrefix+" fix all"))
		if n := len(dispatches(e)); n != 0 {
			t.Fatalf("fork %q: a fix was dispatched", headRepo)
		}
		got := comments(e)
		if len(got) != 1 || !strings.Contains(got[0], "can't be pushed to a fork") || !strings.Contains(got[0], "`"+cmdPrefix+" explain") {
			t.Fatalf("fork %q: replies %q", headRepo, got)
		}
		// explain and rescan still run.
		e.send("issue_comment", commentEvent(user("alice"), cmdPrefix+" explain "+testFinding))
		e.send("issue_comment", commentEvent(user("alice"), cmdPrefix+" rescan"))
		d := dispatches(e)
		if len(d) != 2 || !reflect.DeepEqual(d[0], dispatchBody("explain", testFinding, "alice")) || !reflect.DeepEqual(d[1], dispatchBody("rescan", "", "alice")) {
			t.Fatalf("fork %q: dispatches %v", headRepo, d)
		}
		assertNoPushOrMerge(t, e.gh.repos)
	}
}

// The reply that the workflow is missing comes once per pull request, not
// on every command.
func TestCommandWithoutTheWorkflow(t *testing.T) {
	e, r := cmdEnv(t)
	e.srv.cfg.DocsURL = testDocs
	e.gh.repos.do(func() { delete(r.files["main"], ".github/workflows/"+WorkflowFile) })
	e.send("issue_comment", commentEvent(user("alice"), cmdPrefix+" rescan"))
	got := comments(e)
	if len(got) != 1 || !strings.Contains(got[0], "is not on the default branch") || !strings.Contains(got[0], testDocs) {
		t.Fatalf("replies: %q", got)
	}
	// Not again for this pull request: another command, or the button.
	e.send("issue_comment", commentEvent(user("alice"), cmdPrefix+" explain "+testFinding))
	e.send("check_run", checkRunEvent(user("alice"), testAppID, prNumber))
	if got := comments(e); len(got) != 1 {
		t.Fatalf("replies after more commands: %q", got)
	}
	if n := len(e.gh.repos.find(http.MethodPost, "/dispatches")); n != 3 {
		t.Fatalf("each command still tried the workflow: %d dispatches", n)
	}
	// Another pull request is told once too.
	other := commentEvent(user("alice"), cmdPrefix+" rescan")
	other["issue"] = map[string]any{"number": prNumber + 1, "pull_request": map[string]any{"url": "x"}}
	e.send("issue_comment", other)
	e.send("issue_comment", other)
	if n := len(e.gh.repos.find(http.MethodPost, fmt.Sprintf("/issues/%d/comments", prNumber+1))); n != 1 {
		t.Fatalf("replies on #%d: %d", prNumber+1, n)
	}
	assertNoPushOrMerge(t, e.gh.repos)

	// A workflow that takes no such inputs is named as out of date.
	e2, r2 := cmdEnv(t)
	e2.gh.repos.do(func() {
		r2.files["main"][".github/workflows/"+WorkflowFile] = "name: old\n"
		r2.refuseDispatch = true
	})
	e2.send("issue_comment", commentEvent(user("alice"), cmdPrefix+" rescan"))
	e2.send("issue_comment", commentEvent(user("alice"), cmdPrefix+" rescan"))
	got = comments(e2)
	if len(got) != 1 || !strings.Contains(got[0], "doesn't accept this command") || strings.Contains(got[0], "http") {
		t.Fatalf("replies: %q", got)
	}
	assertNoPushOrMerge(t, e2.gh.repos)
}

// The remembered pull requests are bounded: the oldest is forgotten first.
func TestPullSetIsBounded(t *testing.T) {
	p := newPullSet(3)
	for i := 1; i <= 3; i++ {
		if !p.first(pullKey{1, i}) {
			t.Fatalf("#%d not new", i)
		}
	}
	if p.first(pullKey{1, 2}) || !p.first(pullKey{2, 2}) {
		t.Fatal("a repository's pull requests are not told apart")
	}
	// #1 was the oldest, so it went to make room.
	if p.len() != 3 || !p.first(pullKey{1, 1}) || p.first(pullKey{2, 2}) {
		t.Fatalf("eviction: %d remembered", p.len())
	}
	p.forget(pullKey{2, 2})
	if !p.first(pullKey{2, 2}) {
		t.Fatal("forget")
	}
}

// The app's own check runs are known by client id when the service is
// configured with one.
func TestOwnCheckRunByClientID(t *testing.T) {
	e := newEnv(t, func(c *Config) { c.AppID = "Iv1.abc" })
	if !e.srv.ownCheckRun(0, "Iv1.abc") || e.srv.ownCheckRun(4242, "Iv1.other") || e.srv.ownCheckRun(4242, "") {
		t.Fatal("client id matching")
	}
}
