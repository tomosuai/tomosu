// Copyright 2026 Tomosu AI Inc and the Tomosu contributors
// SPDX-License-Identifier: AGPL-3.0-only
// Additional terms under AGPL section 7 apply: see ADDITIONAL-TERMS.md.

package appsvc

import (
	"context"
	"encoding/base64"
	"net/http"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/tomosuai/tomosu/engine/internal/brand"
)

const (
	testBadgeBase = "https://badges.example.test"
	testDocs      = "https://docs.example.test/github-app"
)

func withSetup(limit int) func(*Config) {
	return func(c *Config) {
		c.SetupPRLimit = limit
		c.BadgeBaseURL = testBadgeBase + "/"
		c.DocsURL = testDocs
	}
}

// installWith sends installation created for installation 7 on acme with
// these repositories, and waits for the work it queues.
func (e *env) installWith(rs ...map[string]any) {
	e.t.Helper()
	list := make([]any, len(rs))
	for i, r := range rs {
		list[i] = r
	}
	code, body := e.webhook("installation", map[string]any{"action": "created", "installation": installation(7, ownerID, "acme"), "repositories": list})
	if code != http.StatusOK {
		e.t.Fatalf("install: %d %s", code, body)
	}
	e.srv.queue.wait()
}

func setupPulls(e *env) []apiCall {
	var out []apiCall
	for _, c := range e.gh.repos.find(http.MethodPost, "/pulls") {
		out = append(out, c)
	}
	return out
}

func TestSetupPullRequestOpened(t *testing.T) {
	e := newEnv(t, withSetup(20))
	e.gh.repos.add(repoA, "acme/shop", func(r *fakeRepo) { r.DefaultBranch = "trunk" })
	e.installWith(repo(repoA, "acme/shop"))

	// The token: this repository only, the setup permissions only.
	tc := e.gh.calls()
	if len(tc) != 1 || tc[0].Path != "/app/installations/7/access_tokens" ||
		!reflect.DeepEqual(tc[0].Body.RepositoryIDs, []int64{repoA}) ||
		!reflect.DeepEqual(tc[0].Body.Permissions, ServicePermissions["setup"]) {
		t.Fatalf("token requests: %+v", tc)
	}

	refs := e.gh.repos.find(http.MethodPost, "/git/refs")
	if len(refs) != 1 || refs[0].Body["ref"] != "refs/heads/"+SetupBranch || refs[0].Body["sha"] != sha("acme/shop@trunk") {
		t.Fatalf("branch: %+v", refs)
	}
	puts := e.gh.repos.find(http.MethodPut, "/contents/.github/workflows/"+WorkflowFile)
	if len(puts) != 1 || puts[0].Body["branch"] != SetupBranch || puts[0].Body["message"] != SetupPRTitle {
		t.Fatalf("file: %+v", puts)
	}
	b, err := base64.StdEncoding.DecodeString(puts[0].Body["content"].(string))
	if err != nil {
		t.Fatal(err)
	}
	if string(b) != WorkflowYAML("trunk", DefaultWorkflowRef) {
		t.Fatalf("workflow file:\n%s", b)
	}
	wf := parseWorkflow(t, string(b))
	if got := wf.On.Push.Branches; !reflect.DeepEqual(got, []string{"trunk"}) {
		t.Fatalf("push branches: %v", got)
	}
	wantUses := brand.Org + "/" + brand.Repo + "/.github/workflows/app.yml@v0"
	if got := wf.Jobs[brand.ProductName].Uses; got != wantUses {
		t.Fatalf("uses: %q, want %q", got, wantUses)
	}

	pulls := setupPulls(e)
	if len(pulls) != 1 {
		t.Fatalf("pull requests: %+v", pulls)
	}
	p := pulls[0].Body
	if p["title"] != "Add "+brand.DisplayName+" reliability checks" || p["head"] != SetupBranch || p["base"] != "trunk" {
		t.Fatalf("pull request: %v", p)
	}
	body := p["body"].(string)
	for _, want := range []string{
		"`.github/workflows/" + WorkflowFile + "`",
		"pushes to `trunk`",
		"`[![PRI](" + testBadgeBase + "/badge/acme/shop.svg)](" + testBadgeBase + "/report/acme/shop)`",
		"`publish-badge: true`",
		"does not publish anything; see " + testDocs + ".",
	} {
		if !strings.Contains(body, want) {
			t.Errorf("body lacks %q:\n%s", want, body)
		}
	}
	assertNoPushOrMerge(t, e.gh.repos)
}

// Without a badge address the body offers the badge through the docs, with
// no line to paste; without a docs address it links nothing.
func TestSetupPullRequestWithoutBadgeOrDocs(t *testing.T) {
	e := newEnv(t, func(c *Config) { c.SetupPRLimit = 5; c.WorkflowRef = "v1.2.3" })
	e.gh.repos.add(repoA, "acme/shop")
	e.installWith(repo(repoA, "acme/shop"))
	pulls := setupPulls(e)
	if len(pulls) != 1 {
		t.Fatalf("pull requests: %+v", pulls)
	}
	body := pulls[0].Body["body"].(string)
	if strings.Contains(body, "/badge/") || strings.Contains(body, "http") || !strings.Contains(body, "badge documentation") {
		t.Fatalf("body:\n%s", body)
	}
	put := e.gh.repos.find(http.MethodPut, "/contents/.github/workflows/"+WorkflowFile)[0]
	b, _ := base64.StdEncoding.DecodeString(put.Body["content"].(string))
	if !strings.Contains(string(b), "/.github/workflows/app.yml@v1.2.3\n") {
		t.Fatalf("workflow ref:\n%s", b)
	}
}

func TestSetupPullRequestSkips(t *testing.T) {
	e := newEnv(t, withSetup(20))
	f := e.gh.repos
	f.add(201, "acme/old", func(r *fakeRepo) { r.Archived = true })
	f.add(202, "acme/blank", func(r *fakeRepo) { r.Empty = true })
	has := f.add(203, "acme/done")
	open := f.add(204, "acme/waiting")
	f.add(205, "acme/fresh")
	f.do(func() {
		has.files["main"][".github/workflows/"+WorkflowFile] = "name: mine\n"
		open.refs[SetupBranch] = "abc"
		open.pulls = append(open.pulls, &fakePull{Number: 3, Head: SetupBranch, Base: "main", HeadRepo: "acme/waiting", Open: true})
	})
	e.installWith(repo(201, "acme/old"), repo(202, "acme/blank"), repo(203, "acme/done"), repo(204, "acme/waiting"), repo(205, "acme/fresh"))

	pulls := setupPulls(e)
	if len(pulls) != 1 || pulls[0].Path != "/repos/acme/fresh/pulls" {
		t.Fatalf("pull requests: %+v", pulls)
	}
	for _, c := range f.recorded() {
		if c.Method != http.MethodGet && !strings.HasPrefix(c.Path, "/repos/acme/fresh/") {
			t.Errorf("a skipped repository was written to: %s %s", c.Method, c.Path)
		}
	}
	// A redelivery of the same event does nothing more.
	before := len(f.recorded())
	e.webhook("installation", map[string]any{"action": "created", "installation": installation(7, ownerID, "acme"),
		"repositories": []any{repo(205, "acme/fresh")}}, "delivery-1")
	e.srv.queue.wait()
	if n := len(f.recorded()); n != before {
		t.Fatalf("a redelivered event made %d more calls", n-before)
	}
	assertNoPushOrMerge(t, f)
}

// Repositories added later get one too. A setup branch left by an earlier,
// closed setup pull request is never written to: a fresh branch named after
// the default branch's commit is made instead.
func TestSetupPullRequestNeverReusesABranch(t *testing.T) {
	e := newEnv(t, withSetup(20))
	r := e.gh.repos.add(repoB, "acme/api")
	mainSHA := sha("acme/api@main")
	e.gh.repos.do(func() {
		r.refs[SetupBranch] = "0ld5e7up"
		r.files[SetupBranch] = map[string]string{".github/workflows/" + WorkflowFile: "name: outdated\n"}
		r.pulls = append(r.pulls, &fakePull{Number: 2, Head: SetupBranch, Base: "main", HeadRepo: "acme/api"}) // closed
	})
	code, _ := e.webhook("installation_repositories", map[string]any{"action": "added", "installation": installation(7, ownerID, "acme"),
		"repositories_added": []any{repo(repoB, "acme/api")}, "repositories_removed": []any{}})
	if code != http.StatusOK {
		t.Fatal(code)
	}
	e.srv.queue.wait()
	fresh := SetupBranch + "-" + mainSHA[:7]
	refs := e.gh.repos.find(http.MethodPost, "/git/refs")
	if len(refs) != 2 || refs[0].Body["ref"] != "refs/heads/"+SetupBranch || refs[1].Body["ref"] != "refs/heads/"+fresh || refs[1].Body["sha"] != mainSHA {
		t.Fatalf("branches: %+v", refs)
	}
	puts := e.gh.repos.find(http.MethodPut, "/contents/.github/workflows/"+WorkflowFile)
	if len(puts) != 1 || puts[0].Body["branch"] != fresh || puts[0].Body["sha"] != nil {
		t.Fatalf("file: %+v", puts)
	}
	pulls := setupPulls(e)
	if len(pulls) != 1 || pulls[0].Body["head"] != fresh || pulls[0].Body["base"] != "main" {
		t.Fatalf("pull requests: %+v", pulls)
	}
	e.gh.repos.do(func() {
		if r.refs[SetupBranch] != "0ld5e7up" || r.files[SetupBranch][".github/workflows/"+WorkflowFile] != "name: outdated\n" {
			t.Errorf("the old branch was changed: %s %q", r.refs[SetupBranch], r.files[SetupBranch])
		}
	})
	assertWritesOnlyTo(t, e.gh.repos, "acme/api", fresh)
	// Removing repositories opens nothing.
	e.webhook("installation_repositories", map[string]any{"action": "removed", "installation": installation(7, ownerID, "acme"),
		"repositories_added": []any{}, "repositories_removed": []any{repo(repoB, "acme/api")}})
	e.srv.queue.wait()
	if pulls := setupPulls(e); len(pulls) != 1 {
		t.Fatalf("pull requests after removal: %+v", pulls)
	}
	assertNoPushOrMerge(t, e.gh.repos)
}

// When the fresh branch is there too, the repository is skipped, and an
// open pull request from a fresh setup branch counts as an open setup pull
// request.
func TestSetupPullRequestSkipsWhenBothBranchesExist(t *testing.T) {
	e := newEnv(t, withSetup(20))
	both := e.gh.repos.add(401, "acme/both")
	waiting := e.gh.repos.add(402, "acme/waiting")
	forked := e.gh.repos.add(403, "acme/forked")
	e.gh.repos.do(func() {
		both.refs[SetupBranch] = "x1"
		both.refs[freshSetupBranch(sha("acme/both@main"))] = "x2"
		waiting.refs[SetupBranch+"-abcdef0"] = "x3"
		waiting.pulls = append(waiting.pulls, &fakePull{Number: 9, Head: SetupBranch + "-abcdef0", Base: "main", HeadRepo: "acme/waiting", Open: true})
		// A fork's branch of the same name is not this repository's setup pull request.
		forked.pulls = append(forked.pulls, &fakePull{Number: 4, Head: SetupBranch, Base: "main", HeadRepo: "mallory/forked", Open: true})
	})
	ctx := context.Background()
	for _, tc := range []struct {
		id   int64
		name string
		want string
	}{
		{401, "acme/both", "skipped: branches " + SetupBranch + " and " + freshSetupBranch(sha("acme/both@main")) + " already exist"},
		{402, "acme/waiting", "skipped: setup pull request #9 is open"},
		{403, "acme/forked", "opened setup pull request"},
	} {
		got, err := e.srv.openSetupPR(ctx, 7, Repository{ID: tc.id, FullName: tc.name})
		if err != nil || !strings.HasPrefix(got.String(), tc.want) {
			t.Errorf("%s: %q %v, want %q", tc.name, got, err, tc.want)
		}
	}
	for _, c := range e.gh.repos.recorded() {
		if c.Method != http.MethodGet && !strings.HasPrefix(c.Path, "/repos/acme/forked/") &&
			!(c.Method == http.MethodPost && strings.HasSuffix(c.Path, "/git/refs")) {
			t.Errorf("a skipped repository was written to: %s %s %v", c.Method, c.Path, c.Body)
		}
	}
	e.gh.repos.do(func() {
		if both.refs[SetupBranch] != "x1" || both.refs[freshSetupBranch(sha("acme/both@main"))] != "x2" {
			t.Errorf("existing branches moved: %v", both.refs)
		}
	})
	assertNoPushOrMerge(t, e.gh.repos)
}

// A 422 that is not GitHub's "Reference already exists" is an error: the
// service neither takes the branch as existing (and tries another) nor
// writes anything.
func TestSetupPullRequestOtherRefRefusalIsAnError(t *testing.T) {
	e := newEnv(t, withSetup(20))
	r := e.gh.repos.add(404, "acme/spammed")
	e.gh.repos.do(func() { r.spamRefs = true })
	got, err := e.srv.openSetupPR(context.Background(), 7, Repository{ID: 404, FullName: "acme/spammed"})
	if err == nil || !strings.Contains(err.Error(), "creating branch "+SetupBranch) {
		t.Fatalf("got %q, %v; want an error creating %s", got, err, SetupBranch)
	}
	if refs := e.gh.repos.find(http.MethodPost, "/git/refs"); len(refs) != 1 {
		t.Fatalf("branches tried: %+v", refs)
	}
	for _, c := range e.gh.repos.recorded() {
		if c.Method != http.MethodGet && !strings.HasSuffix(c.Path, "/git/refs") {
			t.Errorf("wrote after the refusal: %s %s", c.Method, c.Path)
		}
	}
}

func TestSetupPullRequestLimit(t *testing.T) {
	e := newEnv(t, withSetup(2))
	for i, n := range []string{"acme/a", "acme/b", "acme/c"} {
		e.gh.repos.add(int64(301+i), n)
	}
	e.installWith(repo(301, "acme/a"), repo(302, "acme/b"), repo(303, "acme/c"))
	var got []string
	for _, c := range setupPulls(e) {
		got = append(got, c.Path)
	}
	if !reflect.DeepEqual(got, []string{"/repos/acme/a/pulls", "/repos/acme/b/pulls"}) {
		t.Fatalf("pull requests: %v", got)
	}
	for _, c := range e.gh.repos.recorded() {
		if strings.HasPrefix(c.Path, "/repos/acme/c") {
			t.Fatalf("a repository over the limit was looked at: %s %s", c.Method, c.Path)
		}
	}
}

func TestSetupPullRequestsOff(t *testing.T) {
	e := newEnv(t, withSetup(0))
	e.gh.repos.add(repoA, "acme/shop")
	e.installWith(repo(repoA, "acme/shop"))
	if n := len(e.gh.repos.recorded()) + len(e.gh.calls()); n != 0 {
		t.Fatalf("limit 0 still called GitHub %d times", n)
	}
	// Suspended installations get none either.
	e2 := newEnv(t, withSetup(20))
	e2.gh.repos.add(repoA, "acme/shop")
	in := installation(7, ownerID, "acme")
	in["suspended_at"] = "2026-12-01T00:00:00Z"
	e2.webhook("installation", map[string]any{"action": "created", "installation": in, "repositories": []any{repo(repoA, "acme/shop")}})
	e2.srv.queue.wait()
	if n := len(e2.gh.repos.recorded()); n != 0 {
		t.Fatalf("a suspended installation got %d calls", n)
	}
}

// The webhook is answered while the work it queued is still waiting on
// GitHub.
func TestWebhookAnsweredBeforeTheWork(t *testing.T) {
	e := newEnv(t, withSetup(20))
	e.gh.repos.add(repoA, "acme/shop")
	gate := make(chan struct{})
	e.gh.mu.Lock()
	e.gh.gate = gate
	e.gh.mu.Unlock()
	released := false
	release := func() {
		if !released {
			released = true
			close(gate)
		}
	}
	defer release()

	start := time.Now()
	code, body := e.webhook("installation", map[string]any{"action": "created", "installation": installation(7, ownerID, "acme"),
		"repositories": []any{repo(repoA, "acme/shop")}})
	if code != http.StatusOK || time.Since(start) > 5*time.Second {
		t.Fatalf("webhook: %d %s after %v", code, body, time.Since(start))
	}
	if n := len(setupPulls(e)); n != 0 {
		t.Fatalf("the pull request was opened before the answer")
	}
	release()
	e.srv.queue.wait()
	if n := len(setupPulls(e)); n != 1 {
		t.Fatalf("pull requests after the work ran: %d", n)
	}
}

func TestWorkQueueDropsWhenFull(t *testing.T) {
	var logs []string
	q := newWorkQueue(1, 1, func(f string, a ...any) { logs = append(logs, f) })
	hold := make(chan struct{})
	started := make(chan struct{})
	if !q.add("first", func(context.Context) { close(started); <-hold }) {
		t.Fatal("first refused")
	}
	<-started
	if !q.add("second", func(context.Context) {}) {
		t.Fatal("second refused with room in the queue")
	}
	if q.add("third", func(context.Context) {}) {
		t.Fatal("third accepted by a full queue")
	}
	close(hold)
	q.wait()
	q.close(time.Second)
	if q.add("late", func(context.Context) {}) {
		t.Fatal("a closed queue took work")
	}
	if len(logs) != 2 {
		t.Fatalf("drops logged: %v", logs)
	}
	// Close cancels work that outlives the grace period.
	q2 := newWorkQueue(1, 1, func(string, ...any) {})
	cancelled := make(chan struct{})
	running := make(chan struct{})
	q2.add("slow", func(ctx context.Context) { close(running); <-ctx.Done(); close(cancelled) })
	<-running
	q2.close(10 * time.Millisecond)
	select {
	case <-cancelled:
	default:
		t.Fatal("close returned before cancelling the slow work")
	}
}
