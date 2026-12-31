// Copyright 2026 Tomosu AI Inc and the Tomosu contributors
// SPDX-License-Identifier: AGPL-3.0-only
// Additional terms under AGPL section 7 apply: see ADDITIONAL-TERMS.md.

package appsvc

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"reflect"
	"slices"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/tomosuai/tomosu/engine/appcontract"
)

const testEventsToken = "sink-bearer-7f3a9c"

// testSink stands in for the event sink: it records every request and
// answers status(n) to the n-th (200 when status is nil). While hold is
// set, requests wait for it to be closed.
type testSink struct {
	*httptest.Server
	t      *testing.T
	mu     sync.Mutex
	reqs   []sinkReq
	status func(n int) int
	hold   chan struct{}
}

type sinkReq struct {
	auth, ctype string
	events      []map[string]any
}

func newTestSink(t *testing.T) *testSink {
	t.Helper()
	k := &testSink{t: t}
	k.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		k.mu.Lock()
		hold := k.hold
		k.mu.Unlock()
		if hold != nil {
			select {
			case <-hold:
			case <-r.Context().Done():
				return
			}
		}
		b, _ := io.ReadAll(r.Body)
		var body map[string]json.RawMessage
		if err := json.Unmarshal(b, &body); err != nil || len(body) != 1 || body["events"] == nil {
			t.Errorf("sink body is not {\"events\": [...]}: %s", b)
		}
		var evs []map[string]any
		if err := json.Unmarshal(body["events"], &evs); err != nil {
			t.Errorf("events: %v", err)
		}
		k.mu.Lock()
		k.reqs = append(k.reqs, sinkReq{auth: r.Header.Get("Authorization"), ctype: r.Header.Get("Content-Type"), events: evs})
		n, status := len(k.reqs), k.status
		k.mu.Unlock()
		if r.Method != http.MethodPost || r.URL.Path != "/in" {
			t.Errorf("sink called with %s %s", r.Method, r.URL.Path)
		}
		code := http.StatusOK
		if status != nil {
			code = status(n)
		}
		w.WriteHeader(code)
	}))
	t.Cleanup(k.Close)
	return k
}

func (k *testSink) requests() []sinkReq {
	k.mu.Lock()
	defer k.mu.Unlock()
	return append([]sinkReq(nil), k.reqs...)
}

func (k *testSink) events() []map[string]any {
	var out []map[string]any
	for _, r := range k.requests() {
		out = append(out, r.events...)
	}
	return out
}

func (k *testSink) waitFor(what string, cond func([]sinkReq) bool) {
	k.t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for !cond(k.requests()) {
		if time.Now().After(deadline) {
			k.t.Fatalf("timed out waiting for %s; got %d requests", what, len(k.requests()))
		}
		time.Sleep(5 * time.Millisecond)
	}
}

// syncLog is a log the service writes to from several goroutines.
type syncLog struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (l *syncLog) Write(p []byte) (int, error) { l.mu.Lock(); defer l.mu.Unlock(); return l.b.Write(p) }
func (l *syncLog) String() string              { l.mu.Lock(); defer l.mu.Unlock(); return l.b.String() }

func fastEvents() eventsTuning {
	return eventsTuning{buffer: 10_000, batch: 100, interval: time.Hour, attempts: 3,
		backoff: 5 * time.Millisecond, timeout: 5 * time.Second, grace: 5 * time.Second, logEvery: time.Minute}
}

// withEvents points the service's events at k, with tune's limits, and its
// log at lg.
func withEvents(k *testSink, lg *syncLog, tune func(*eventsTuning)) func(*Config) {
	return func(c *Config) {
		c.EventsURL = k.URL + "/in"
		c.EventsToken = testEventsToken
		et := fastEvents()
		if tune != nil {
			tune(&et)
		}
		c.eventsTune = &et
		if lg != nil {
			c.Log = log.New(lg, "", 0)
		}
	}
}

func keys(m map[string]any) []string {
	var out []string
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

// checkEvent fails unless ev has exactly the keys the sink accepts, each
// of the allowed shape.
func checkEvent(t *testing.T, ev map[string]any) {
	t.Helper()
	if got, want := keys(ev), []string{"account", "at", "detail", "event", "installation_id", "pr", "repository"}; !reflect.DeepEqual(got, want) {
		t.Errorf("event keys %v, want %v: %v", got, want, ev)
	}
	if name, _ := ev["event"].(string); !slices.Contains(appcontract.Events, name) {
		t.Errorf("unknown event name %v", ev["event"])
	}
	at, _ := ev["at"].(string)
	if ts, err := time.Parse(time.RFC3339, at); err != nil || !strings.HasSuffix(at, "Z") || ts.Format(time.RFC3339) != at {
		t.Errorf("at %q is not RFC 3339 UTC", at)
	}
	isInt := func(v any) bool { f, ok := v.(float64); return ok && f > 0 && f == float64(int64(f)) }
	if v := ev["installation_id"]; v != nil && !isInt(v) {
		t.Errorf("installation_id %v", v)
	}
	if v := ev["pr"]; v != nil && !isInt(v) {
		t.Errorf("pr %v", v)
	}
	if v := ev["account"]; v != nil {
		a, _ := v.(map[string]any)
		if !reflect.DeepEqual(keys(a), []string{"id", "login", "type"}) || !isInt(a["id"]) || (a["type"] != "Organization" && a["type"] != "User") {
			t.Errorf("account %v", v)
		}
	}
	if v := ev["repository"]; v != nil {
		r, _ := v.(map[string]any)
		if name, _ := r["full_name"].(string); !reflect.DeepEqual(keys(r), []string{"full_name", "id"}) || !isInt(r["id"]) || !fullNamePattern.MatchString(name) {
			t.Errorf("repository %v", v)
		}
	}
	d, ok := ev["detail"].(map[string]any)
	if !ok {
		t.Errorf("detail %v is not an object", ev["detail"])
	}
	for k, v := range d {
		s, _ := v.(string)
		switch k {
		case appcontract.DetailStep:
			if s != appcontract.StepScan && s != appcontract.StepFix {
				t.Errorf("step %v", v)
			}
		case appcontract.DetailCommand:
			if !appcontract.KnownCommand(s) {
				t.Errorf("command %v", v)
			}
		case appcontract.DetailEventName, appcontract.DetailReason:
			if !appcontract.ReasonCode.MatchString(s) {
				t.Errorf("%s %v", k, v)
			}
		case appcontract.DetailCount:
			if f, ok := v.(float64); !ok || f < 0 || f != float64(int64(f)) {
				t.Errorf("count %v", v)
			}
		default:
			t.Errorf("detail key %q is not allowed (%v)", k, ev)
		}
	}
}

// find returns the events named name whose detail reason is reason ("" for
// any).
func find(evs []map[string]any, name, reason string) []map[string]any {
	var out []map[string]any
	for _, ev := range evs {
		d, _ := ev["detail"].(map[string]any)
		if ev["event"] == name && (reason == "" || d["reason"] == reason) {
			out = append(out, ev)
		}
	}
	return out
}

// without returns ev as JSON with "at" left out, for comparing.
func without(ev map[string]any) string {
	cp := map[string]any{}
	for k, v := range ev {
		if k != "at" {
			cp[k] = v
		}
	}
	b, _ := json.Marshal(cp)
	return string(b)
}

const acmeAccount = `"account":{"id":11,"login":"acme","type":"Organization"}`

// Every kind of event, from the real flows: installation webhooks, setup
// pull requests, buttons, comments and token requests. Each has exactly
// the allowed keys, and none names who asked or what they wrote.
func TestEventsFromEveryFlow(t *testing.T) {
	k := newTestSink(t)
	lg := &syncLog{}
	e := newEnv(t, withSetup(20), withEvents(k, lg, nil))
	shop := e.gh.repos.add(repoA, "acme/shop")
	e.gh.repos.add(repoB, "acme/api", func(r *fakeRepo) { r.Archived = true })
	e.installWith(repo(repoA, "acme/shop"), repo(repoB, "acme/api"))

	// Commands on acme/shop, with the workflow on main.
	e.gh.repos.do(func() {
		shop.files["main"][".github/workflows/"+WorkflowFile] = WorkflowYAML("main", "v0")
		shop.perms = map[string]string{"alice": "write", "rita": "read"}
		shop.pulls = append(shop.pulls,
			&fakePull{Number: prNumber, Head: "feature", Base: "main", HeadRepo: "acme/shop", Open: true},
			&fakePull{Number: 18, Head: "patch", Base: "main", HeadRepo: "mallory/shop", Open: true})
	})
	const secretText = "please keep these words private"
	bot := map[string]any{"login": "helper[bot]", "type": "Bot"}
	e.send("issue_comment", commentEvent(user("alice"), cmdPrefix+" rescan\n"+secretText))
	e.send("check_run", checkRunEvent(user("alice"), testAppID, prNumber))
	e.send("issue_comment", commentEvent(user("rita"), cmdPrefix+" rescan"))
	e.send("issue_comment", commentEvent(user("alice"), cmdPrefix+" deploy "+secretText))
	e.send("issue_comment", commentEvent(bot, cmdPrefix+" rescan"))
	e.send("check_run", checkRunEvent(bot, testAppID, prNumber))
	fork := commentEvent(user("alice"), cmdPrefix+" fix "+testFinding)
	fork["issue"] = map[string]any{"number": 18, "pull_request": map[string]any{"url": "x"}}
	e.send("issue_comment", fork)
	e.gh.repos.do(func() { shop.refuseDispatch = true })
	e.send("issue_comment", commentEvent(user("alice"), cmdPrefix+" rescan"))
	e.gh.repos.do(func() { delete(shop.files["main"], ".github/workflows/"+WorkflowFile) })
	e.send("issue_comment", commentEvent(user("alice"), cmdPrefix+" rescan"))

	// Token requests.
	tok := func(want int, mod func(h, c map[string]any), body string) {
		t.Helper()
		if code, b := e.token(e.oidc("k1", mod), body); code != want {
			t.Fatalf("token: %d %s, want %d", code, b, want)
		}
	}
	tok(http.StatusOK, nil, `{"step":"scan"}`)
	tok(http.StatusForbidden, nil, `{"step":"fix"}`)
	tok(http.StatusForbidden, func(_, c map[string]any) { c["event_name"] = "pull_request_target" }, `{}`)
	tok(http.StatusForbidden, func(_, c map[string]any) { c["repository_id"], c["repository"] = "999", "acme/other" }, `{}`)
	tok(http.StatusForbidden, func(_, c map[string]any) { c["repository_owner_id"] = "99" }, `{}`)
	tok(http.StatusForbidden, func(_, c map[string]any) { delete(c, "repository_id") }, `{}`)
	tok(http.StatusBadRequest, nil, `{"step":"deploy"}`)
	tok(http.StatusUnauthorized, func(_, c map[string]any) { c["aud"] = "someone-else" }, `{}`) // no event: nothing is trusted
	e.gh.mu.Lock()
	e.gh.failTokens = true
	e.gh.mu.Unlock()
	tok(http.StatusBadGateway, nil, `{}`)
	e.gh.mu.Lock()
	e.gh.failTokens = false
	e.gh.mu.Unlock()

	// More installation webhooks.
	e.webhook("installation_repositories", map[string]any{"action": "added", "installation": installation(7, ownerID, "acme"),
		"repositories_added": []any{repo(103, "acme/ghost")}, "repositories_removed": []any{}})
	e.srv.queue.wait()
	e.webhook("installation_repositories", map[string]any{"action": "removed", "installation": installation(7, ownerID, "acme"),
		"repositories_added": []any{}, "repositories_removed": []any{repo(repoB, "acme/api")}})
	e.webhook("installation", map[string]any{"action": "suspend", "installation": installation(7, ownerID, "acme")})
	tok(http.StatusForbidden, nil, `{}`)
	e.webhook("installation", map[string]any{"action": "unsuspend", "installation": installation(7, ownerID, "acme")})
	e.webhook("installation", map[string]any{"action": "new_permissions_accepted", "installation": installation(7, ownerID, "acme")})
	// A redelivery sends nothing again.
	e.webhook("installation", map[string]any{"action": "new_permissions_accepted", "installation": installation(7, ownerID, "acme")}, "delivery-1")
	e.webhook("installation", map[string]any{"action": "deleted", "installation": installation(7, ownerID, "acme"),
		"repositories": []any{repo(repoA, "acme/shop")}})

	e.srv.Close() // sends what is left
	evs := k.events()
	seen := map[string]bool{}
	for _, ev := range evs {
		checkEvent(t, ev)
		seen[ev["event"].(string)] = true
	}
	for _, name := range appcontract.Events {
		if !seen[name] {
			t.Errorf("no %s event", name)
		}
	}
	for _, r := range k.requests() {
		if r.auth != "Bearer "+testEventsToken || r.ctype != "application/json" {
			t.Errorf("sink request headers: Authorization %q, Content-Type %q", r.auth, r.ctype)
		}
	}

	// Never who, never what they wrote.
	all, _ := json.Marshal(evs)
	for _, never := range []string{"alice", "rita", "helper", "mallory", secretText, "deploy", testFinding, "ghs_", testEventsToken, "127.0.0.1"} {
		if strings.Contains(string(all), never) {
			t.Errorf("an event holds %q", never)
		}
	}

	want := map[string]string{
		appcontract.EventInstallationCreated:             `{` + acmeAccount + `,"detail":{"count":2},"event":"installation.created","installation_id":7,"pr":null,"repository":null}`,
		appcontract.EventInstallationDeleted:             `{` + acmeAccount + `,"detail":{"count":1},"event":"installation.deleted","installation_id":7,"pr":null,"repository":null}`,
		appcontract.EventInstallationSuspended:           `{` + acmeAccount + `,"detail":{},"event":"installation.suspended","installation_id":7,"pr":null,"repository":null}`,
		appcontract.EventInstallationUnsuspended:         `{` + acmeAccount + `,"detail":{},"event":"installation.unsuspended","installation_id":7,"pr":null,"repository":null}`,
		appcontract.EventInstallationPermissionsAccepted: `{` + acmeAccount + `,"detail":{},"event":"installation.permissions_accepted","installation_id":7,"pr":null,"repository":null}`,
		appcontract.EventRepositoriesAdded:               `{` + acmeAccount + `,"detail":{},"event":"repositories.added","installation_id":7,"pr":null,"repository":{"full_name":"acme/ghost","id":103}}`,
		appcontract.EventRepositoriesRemoved:             `{` + acmeAccount + `,"detail":{},"event":"repositories.removed","installation_id":7,"pr":null,"repository":{"full_name":"acme/api","id":102}}`,
		appcontract.EventSetupPROpened:                   `{` + acmeAccount + `,"detail":{},"event":"setup_pr.opened","installation_id":7,"pr":41,"repository":{"full_name":"acme/shop","id":101}}`,
		appcontract.EventFixAllDispatched:                `{` + acmeAccount + `,"detail":{},"event":"fix_all.dispatched","installation_id":7,"pr":17,"repository":{"full_name":"acme/shop","id":101}}`,
		appcontract.EventCommandDispatched:               `{` + acmeAccount + `,"detail":{"command":"rescan"},"event":"command.dispatched","installation_id":7,"pr":17,"repository":{"full_name":"acme/shop","id":101}}`,
		appcontract.EventTokenIssued:                     `{` + acmeAccount + `,"detail":{"event_name":"push","step":"scan"},"event":"token.issued","installation_id":7,"pr":null,"repository":{"full_name":"acme/shop","id":101}}`,
	}
	for name, w := range want {
		got := find(evs, name, "")
		if len(got) != 1 || without(got[0]) != w {
			var s []string
			for _, g := range got {
				s = append(s, without(g))
			}
			t.Errorf("%s:\n got %v\nwant %s", name, s, w)
		}
	}

	reasons := []struct {
		name, reason string
		want         string // the event without at, "" to check only that there is exactly one
	}{
		{appcontract.EventSetupPRSkipped, appcontract.ReasonArchived, `{` + acmeAccount + `,"detail":{"reason":"archived"},"event":"setup_pr.skipped","installation_id":7,"pr":null,"repository":{"full_name":"acme/api","id":102}}`},
		{appcontract.EventSetupPRSkipped, appcontract.ReasonError, ""},
		{appcontract.EventCommandRefused, appcontract.ReasonNotWriter, `{` + acmeAccount + `,"detail":{"command":"rescan","event_name":"issue_comment","reason":"not_writer"},"event":"command.refused","installation_id":7,"pr":17,"repository":{"full_name":"acme/shop","id":101}}`},
		{appcontract.EventCommandRefused, appcontract.ReasonUnknown, `{` + acmeAccount + `,"detail":{"event_name":"issue_comment","reason":"unknown"},"event":"command.refused","installation_id":7,"pr":17,"repository":{"full_name":"acme/shop","id":101}}`},
		{appcontract.EventCommandRefused, appcontract.ReasonFork, `{` + acmeAccount + `,"detail":{"command":"fix","event_name":"issue_comment","reason":"fork"},"event":"command.refused","installation_id":7,"pr":18,"repository":{"full_name":"acme/shop","id":101}}`},
		{appcontract.EventCommandRefused, appcontract.ReasonWorkflowOutdated, ""},
		{appcontract.EventCommandRefused, appcontract.ReasonWorkflowMissing, ""},
		{appcontract.EventTokenRefused, appcontract.ReasonStepEvent, `{"account":null,"detail":{"event_name":"push","reason":"step_event","step":"fix"},"event":"token.refused","installation_id":null,"pr":null,"repository":{"full_name":"acme/shop","id":101}}`},
		{appcontract.EventTokenRefused, appcontract.ReasonRefusedEvent, ""},
		{appcontract.EventTokenRefused, appcontract.ReasonNotInstalled, `{"account":null,"detail":{"event_name":"push","reason":"not_installed","step":"scan"},"event":"token.refused","installation_id":null,"pr":null,"repository":{"full_name":"acme/other","id":999}}`},
		{appcontract.EventTokenRefused, appcontract.ReasonOwnerMismatch, `{` + acmeAccount + `,"detail":{"event_name":"push","reason":"owner_mismatch","step":"scan"},"event":"token.refused","installation_id":7,"pr":null,"repository":{"full_name":"acme/shop","id":101}}`},
		{appcontract.EventTokenRefused, appcontract.ReasonNoRepository, `{"account":null,"detail":{"event_name":"push","reason":"no_repository","step":"scan"},"event":"token.refused","installation_id":null,"pr":null,"repository":null}`},
		{appcontract.EventTokenRefused, appcontract.ReasonBadRequest, `{"account":null,"detail":{"event_name":"push","reason":"bad_request"},"event":"token.refused","installation_id":null,"pr":null,"repository":{"full_name":"acme/shop","id":101}}`},
		{appcontract.EventTokenRefused, appcontract.ReasonGitHubError, ""},
		{appcontract.EventTokenRefused, appcontract.ReasonSuspended, ""},
	}
	for _, r := range reasons {
		got := find(evs, r.name, r.reason)
		if len(got) != 1 || (r.want != "" && without(got[0]) != r.want) {
			var s []string
			for _, g := range got {
				s = append(s, without(g))
			}
			t.Errorf("%s %s:\n got %v\nwant %s", r.name, r.reason, s, r.want)
		}
	}
	// Bots, from a comment and from the button.
	bots := find(evs, appcontract.EventCommandRefused, appcontract.ReasonBot)
	var from []string
	for _, b := range bots {
		d := b["detail"].(map[string]any)
		from = append(from, fmt.Sprint(d["event_name"], "/", d["command"]))
	}
	sort.Strings(from)
	if !reflect.DeepEqual(from, []string{"check_run/fix", "issue_comment/rescan"}) {
		t.Errorf("bot refusals: %v", from)
	}
	if n := len(find(evs, appcontract.EventInstallationPermissionsAccepted, "")); n != 1 {
		t.Errorf("a redelivered webhook sent its event again (%d)", n)
	}
	if strings.Contains(lg.String(), testEventsToken) {
		t.Error("the events token is in the log")
	}
}

// The skip paths that the flow above does not reach each name their reason.
func TestSetupSkipReasons(t *testing.T) {
	k := newTestSink(t)
	e := newEnv(t, withSetup(2), withEvents(k, nil, nil))
	has := e.gh.repos.add(301, "acme/has")
	e.gh.repos.do(func() { has.files["main"][".github/workflows/"+WorkflowFile] = "x" })
	e.gh.repos.add(302, "acme/void", func(r *fakeRepo) { r.Empty = true })
	e.gh.repos.add(303, "acme/later")
	e.installWith(repo(301, "acme/has"), repo(302, "acme/void"), repo(303, "acme/later"))
	// A suspended installation's new repositories are all skipped.
	e.webhook("installation", map[string]any{"action": "suspend", "installation": installation(7, ownerID, "acme")})
	sus := installation(7, ownerID, "acme")
	sus["suspended_at"] = "2026-12-01T00:00:00Z"
	e.webhook("installation_repositories", map[string]any{"action": "added", "installation": sus,
		"repositories_added": []any{repo(304, "acme/z")}, "repositories_removed": []any{}})
	e.srv.Close()
	got := map[string]string{}
	for _, ev := range find(k.events(), appcontract.EventSetupPRSkipped, "") {
		checkEvent(t, ev)
		got[ev["repository"].(map[string]any)["full_name"].(string)] = ev["detail"].(map[string]any)["reason"].(string)
	}
	want := map[string]string{"acme/has": "exists", "acme/void": "empty", "acme/later": "limit", "acme/z": "suspended"}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("skip reasons %v, want %v", got, want)
	}
}

func TestSetupOutcomeReasons(t *testing.T) {
	e := newEnv(t)
	waiting := e.gh.repos.add(402, "acme/waiting")
	both := e.gh.repos.add(401, "acme/both")
	e.gh.repos.do(func() {
		waiting.pulls = append(waiting.pulls, &fakePull{Number: 9, Head: SetupBranch, Base: "main", HeadRepo: "acme/waiting", Open: true})
		both.refs[SetupBranch] = "x1"
		both.refs[freshSetupBranch(sha("acme/both@main"))] = "x2"
	})
	for name, want := range map[string]string{"acme/waiting": appcontract.ReasonOpenPR, "acme/both": appcontract.ReasonBranchTaken} {
		id := map[string]int64{"acme/waiting": 402, "acme/both": 401}[name]
		out, err := e.srv.openSetupPR(context.Background(), 7, Repository{ID: id, FullName: name})
		if err != nil || out.reason != want || out.pr != 0 {
			t.Errorf("%s: %+v %v, want reason %s", name, out, err, want)
		}
	}
}

// Events go in batches of at most 100; what is left goes when the service
// stops.
func TestEventsBatchAndFlushOnClose(t *testing.T) {
	k := newTestSink(t)
	e := newEnv(t, withEvents(k, nil, nil))
	for i := range 250 {
		e.srv.emit(newEvent(appcontract.EventRepositoriesAdded).withInstallationID(7).withRepo(int64(1000+i), fmt.Sprintf("acme/r%d", i)))
	}
	k.waitFor("two full batches", func(r []sinkReq) bool { return len(r) == 2 })
	time.Sleep(50 * time.Millisecond)
	if n := len(k.requests()); n != 2 {
		t.Fatalf("%d requests before the interval or stop, want 2", n)
	}
	e.srv.Close()
	var sizes []int
	for _, r := range k.requests() {
		sizes = append(sizes, len(r.events))
		if r.auth != "Bearer "+testEventsToken || r.ctype != "application/json" {
			t.Errorf("headers: %q %q", r.auth, r.ctype)
		}
	}
	if !reflect.DeepEqual(sizes, []int{100, 100, 50}) {
		t.Fatalf("batches %v, want [100 100 50]", sizes)
	}
	// In order.
	for i, ev := range k.events() {
		if got := ev["repository"].(map[string]any)["id"]; got != float64(1000+i) {
			t.Fatalf("event %d is repository %v", i, got)
		}
	}
}

// A part batch goes after the interval, with no stop.
func TestEventsFlushOnInterval(t *testing.T) {
	k := newTestSink(t)
	e := newEnv(t, withEvents(k, nil, func(et *eventsTuning) { et.interval = 30 * time.Millisecond }))
	e.install()
	k.waitFor("the interval's batch", func(r []sinkReq) bool { return len(r) == 1 })
	if evs := k.events(); len(evs) != 1 || evs[0]["event"] != appcontract.EventInstallationCreated {
		t.Fatalf("events %v", evs)
	}
}

// When the buffer is full, events are dropped and counted, and webhooks are
// still answered at once.
func TestEventsBufferFullDrops(t *testing.T) {
	k := newTestSink(t)
	k.hold = make(chan struct{})
	lg := &syncLog{}
	e := newEnv(t, withEvents(k, lg, func(et *eventsTuning) {
		et.buffer, et.batch, et.interval, et.logEvery = 5, 1, 10*time.Millisecond, 0
	}))
	e.install()
	k.waitFor("the first request", func([]sinkReq) bool {
		return len(e.srv.events.ch) == 0 // the sender took it and is waiting on the sink
	})
	var added []any
	for i := range 20 {
		added = append(added, repo(int64(500+i), fmt.Sprintf("acme/r%d", i)))
	}
	start := time.Now()
	code, body := e.webhook("installation_repositories", map[string]any{"action": "added", "installation": installation(7, ownerID, "acme"),
		"repositories_added": added, "repositories_removed": []any{}})
	if code != http.StatusOK || time.Since(start) > 2*time.Second {
		t.Fatalf("webhook: %d %s after %v", code, body, time.Since(start))
	}
	if d := e.srv.events.dropped.Load(); d != 15 {
		t.Fatalf("dropped %d, want 15 (20 events, 5 buffered)", d)
	}
	// The repositories were stored all the same.
	if in, _ := e.srv.Store().ForRepository(context.Background(), 519); in == nil {
		t.Fatal("a dropped event lost the webhook's change")
	}
	close(k.hold)
	e.srv.Close()
	if n := len(k.events()); n != 6 {
		t.Errorf("sink got %d events, want 6 (the install and 5 buffered)", n)
	}
	if !strings.Contains(lg.String(), "15 dropped because the buffer (5) was full") {
		t.Errorf("drops not logged:\n%s", lg.String())
	}
}

// A sink that fails (5xx, 429, or not there) gets each batch three times,
// then the batch is dropped; tokens are issued all the while, and the token
// is never logged.
func TestEventsSinkDownRetriesThenDrops(t *testing.T) {
	for _, status := range []int{http.StatusInternalServerError, http.StatusTooManyRequests, 0} {
		t.Run(fmt.Sprint(status), func(t *testing.T) {
			k := newTestSink(t)
			k.status = func(int) int { return status }
			lg := &syncLog{}
			e := newEnv(t, withEvents(k, lg, func(et *eventsTuning) { et.interval = 10 * time.Millisecond }))
			if status == 0 {
				k.Close() // nothing listening
			}
			e.install()
			if code, body := e.token(e.oidc("k1", nil), `{"step":"scan"}`); code != http.StatusOK {
				t.Fatalf("token while the sink fails: %d %s", code, body)
			}
			deadline := time.Now().Add(10 * time.Second)
			for e.srv.events.failed.Load() < 1 && time.Now().Before(deadline) {
				time.Sleep(5 * time.Millisecond)
			}
			e.srv.Close()
			if status != 0 {
				if n := len(k.requests()); n < 3 || n%3 != 0 {
					t.Errorf("%d requests, want 3 per batch", n)
				}
			}
			if f := e.srv.events.failed.Load(); f != 2 {
				t.Errorf("failed %d, want 2 (installation.created and token.issued)", f)
			}
			if !strings.Contains(lg.String(), "events: ") || !strings.Contains(lg.String(), "3 tries") {
				t.Errorf("no log line about the sink:\n%s", lg.String())
			}
			if strings.Contains(lg.String(), testEventsToken) {
				t.Errorf("the token is in the log:\n%s", lg.String())
			}
		})
	}
}

// Any other 4xx drops the batch at once, logged at most once a minute.
func TestEventsRefusedBatchDropped(t *testing.T) {
	k := newTestSink(t)
	k.status = func(int) int { return http.StatusBadRequest }
	lg := &syncLog{}
	e := newEnv(t, withEvents(k, lg, func(et *eventsTuning) { et.batch = 1 }))
	e.install()
	e.webhook("installation", map[string]any{"action": "new_permissions_accepted", "installation": installation(7, ownerID, "acme")})
	e.webhook("installation", map[string]any{"action": "unsuspend", "installation": installation(7, ownerID, "acme")})
	k.waitFor("three requests", func(r []sinkReq) bool { return len(r) == 3 })
	e.srv.Close()
	if n := len(k.requests()); n != 3 {
		t.Errorf("%d requests, want 3: a refused batch is not sent again", n)
	}
	if f := e.srv.events.failed.Load(); f != 3 {
		t.Errorf("failed %d, want 3", f)
	}
	// One line when it starts, one summing up the rest when it stops.
	if n := strings.Count(lg.String(), "the sink refused them (400)"); n != 2 {
		t.Errorf("%d log lines about the refusal, want 2:\n%s", n, lg.String())
	}
	if strings.Contains(lg.String(), testEventsToken) {
		t.Error("the token is in the log")
	}
}

// A sink that never answers holds up stopping for the grace period only.
func TestEventsShutdownIsBounded(t *testing.T) {
	k := newTestSink(t)
	k.hold = make(chan struct{})
	defer close(k.hold)
	e := newEnv(t, withEvents(k, nil, func(et *eventsTuning) { et.grace = 200 * time.Millisecond }))
	e.install()
	start := time.Now()
	e.srv.Close()
	if d := time.Since(start); d > 3*time.Second {
		t.Fatalf("Close took %v with a hung sink", d)
	}
}

// Without an events URL nothing is sent, and nothing is set up to send.
func TestEventsOffWithoutURL(t *testing.T) {
	k := newTestSink(t)
	e := newEnv(t, func(c *Config) { c.EventsToken = testEventsToken })
	if e.srv.events != nil {
		t.Fatal("a sink without an events URL")
	}
	e.install()
	e.token(e.oidc("k1", nil), `{}`)
	e.srv.Close()
	if n := len(k.requests()); n != 0 {
		t.Fatalf("%d requests to a sink that was not configured", n)
	}
}

func TestEventsConfig(t *testing.T) {
	e := newEnv(t)
	base := func(mod func(*Config)) error {
		cfg := e.srv.cfg
		mod(&cfg)
		return cfg.Validate()
	}
	for name, tc := range map[string]struct {
		url, token string
		ok         bool
	}{
		"https":              {"https://events.example.test/in", "t", true},
		"http loopback":      {"http://127.0.0.1:9000/in", "t", true},
		"http localhost":     {"http://localhost/in", "t", true},
		"http ipv6 loopback": {"http://[::1]:9000/in", "t", true},
		"no token":           {"https://events.example.test/in", "", false},
		"token with a space": {"https://events.example.test/in", "a b", false},
		"token with newline": {"https://events.example.test/in", "a\nX-Evil: 1", false},
		"http elsewhere":     {"http://events.example.test/in", "t", false},
		"relative":           {"/in", "t", false},
		"userinfo":           {"https://u:p@events.example.test/in", "t", false},
		"other scheme":       {"file:///etc/passwd", "t", false},
	} {
		err := base(func(c *Config) { c.EventsURL, c.EventsToken = tc.url, tc.token })
		if (err == nil) != tc.ok {
			t.Errorf("%s: %v", name, err)
		}
	}
}
