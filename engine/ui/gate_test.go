// Copyright 2026 Tomosu AI Inc and the Tomosu contributors
// SPDX-License-Identifier: AGPL-3.0-only
// Additional terms under AGPL section 7 apply: see ADDITIONAL-TERMS.md.

package ui

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"strings"
	"testing"

	"github.com/tomosuai/tomosu/engine/book"
	"github.com/tomosuai/tomosu/engine/cloudclient"
	"github.com/tomosuai/tomosu/engine/finding"
	"github.com/tomosuai/tomosu/engine/fixpr"
	"github.com/tomosuai/tomosu/engine/ghapp"
	"github.com/tomosuai/tomosu/engine/ghapp/ghtest"
	"github.com/tomosuai/tomosu/engine/internal/booktest"
	"github.com/tomosuai/tomosu/engine/rules"
)

// gateRig is a console with GitHub connected, a signed-in person and a fix
// pull request service whose CI/CD check is the function given.
func gateRig(t *testing.T, gate func(items []*book.Item) error) (*httptest.Server, *ghtest.Fake, *http.Client, string) {
	srv, gh, c, id, _ := gateRigBook(t, func(*book.Book) func([]*book.Item) error { return gate })
	return srv, gh, c, id
}

// gateRigBook is gateRig where the check is made from the book, so a test can
// keep what the check said on the findings as the engine does.
func gateRigBook(t *testing.T, mk func(b *book.Book) func(items []*book.Item) error) (*httptest.Server, *ghtest.Fake, *http.Client, string, *book.Book) {
	t.Helper()
	b, _, checks := booktest.Setup(t, "../..", true)
	gh := ghtest.New()
	t.Cleanup(gh.Close)
	gh.Repos = []ghtest.Repo{{FullName: "demo/shop", Push: true, Private: true}}
	src, _ := os.ReadFile("../../demo/shop/app.py")
	gh.AddFile("demo/shop", "app.py", string(src))
	byID := map[string]*rules.Check{}
	for _, c := range checks {
		byID[c.ID] = c
	}
	store := ghapp.OpenStore(t.TempDir())
	prs := &testPRs{gh: gh, store: fixpr.OpenStore(t.TempDir()), checks: byID, gate: mk(b)}
	h, err := Handler(Config{Recs: b, Runtime: stubRuntime{}, Token: testToken, FixPRs: prs,
		GitHub: &GitHub{Store: store, Hosts: gh.Hosts, Admins: func() []string { return nil }}})
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(h)
	t.Cleanup(srv.Close)
	rig := &authRig{srv: srv, gh: gh, store: store}
	rig.connect(t)
	return srv, gh, rig.signIn(t), findingID(t, srv, "01.retry-backoff", "checkout"), b
}

func blocked(items []*book.Item) error {
	return &fixpr.GateBlocked{Checked: true, Score: 62, Threshold: 70, Summary: "One change weakens a timeout.", Findings: len(items),
		Issues: []fixpr.GateIssue{{ID: items[0].ID, File: "app.py", Line: 12, Severity: "high", Category: "behaviour",
			Problem: "the new delay can be zero", Recommendation: "keep a floor of one second"}}}
}

func TestBlockedSingleAcceptOpensNothingAndSaysWhy(t *testing.T) {
	srv, gh, c, id := gateRig(t, blocked)
	resp, err := c.PostForm(srv.URL+"/api/findings/"+id+"/accept", url.Values{"format": {"html"}, "back": {"/findings?view=open"}, "csrf": {csrfOf(c, srv.URL)}})
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.Request.URL.Query().Get("gate") == "" || resp.Request.URL.Query().Get("problem") != "" {
		t.Fatalf("a held back change shows the CI/CD banner, not a line of text: %s", resp.Request.URL)
	}
	for _, want := range []string{"Not opened: the CI/CD check scored 62%", "the new delay can be zero", "keep a floor of one second"} {
		if !strings.Contains(string(body), want) {
			t.Errorf("the page is missing %q", want)
		}
	}
	if len(gh.Pulls("demo/shop")) != 0 {
		t.Fatal("a held back change must open no pull request")
	}
	// Nothing was recorded, so they can try again.
	if strings.Contains(get(t, srv.URL+"/findings/"+id), "demo/shop#1") {
		t.Fatal("no pull request may be linked to the finding")
	}
}

func TestBlockedAcceptAllShowsRecommendationsAndKeepsTheAccepts(t *testing.T) {
	srv, gh, c, _ := gateRig(t, blocked)
	repo := "demo/shop"
	want := openCount(t, srv.URL, repo)
	resp, err := c.PostForm(srv.URL+"/findings/accept-all", url.Values{"format": {"html"}, "repo": {repo}, "csrf": {csrfOf(c, srv.URL)}})
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	q := resp.Request.URL.Query()
	if q.Get("gate") == "" || q.Get("pr") != "" {
		t.Fatalf("the redirect names the blocked result and no pull request: %s", resp.Request.URL)
	}
	page := string(body)
	for _, want := range []string{"Not opened: the CI/CD check scored 62%", "it needs 70%", "app.py:12", "the new delay can be zero", "keep a floor of one second", "The findings stay accepted"} {
		if !strings.Contains(page, want) {
			t.Errorf("the banner is missing %q", want)
		}
	}
	if len(gh.Pulls("demo/shop")) != 0 {
		t.Fatal("no pull request may open")
	}
	if got := openCount(t, srv.URL, repo); got != 0 || want == 0 {
		t.Fatalf("the accepts are recorded (open now %d, was %d)", got, want)
	}
	// The same notice is on the page by its id, and a made-up id shows nothing.
	if !strings.Contains(get(t, srv.URL+"/findings?gate="+q.Get("gate")), "the new delay can be zero") {
		t.Fatal("the notice is found by its id")
	}
	if strings.Contains(get(t, srv.URL+"/findings?gate=nope"), "CI/CD check scored") {
		t.Fatal("an unknown id shows no notice")
	}
}

func TestBlockedBatchButtonRedirectsToTheNotice(t *testing.T) {
	var held bool
	srv, gh, c, id := gateRig(t, func(items []*book.Item) error {
		if held {
			return blocked(items)
		}
		return nil
	})
	// Accept without opening a pull request, so the batch button has work.
	resp, err := c.PostForm(srv.URL+"/api/findings/"+id+"/accept", url.Values{"format": {"html"}, "pr": {"0"}, "csrf": {csrfOf(c, srv.URL)}})
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	held = true
	resp, err = c.PostForm(srv.URL+"/api/findings/pr", url.Values{"format": {"html"}, "repo": {"demo/shop"}, "csrf": {csrfOf(c, srv.URL)}})
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.Request.URL.Query().Get("gate") == "" || !strings.Contains(string(body), "Not opened: the CI/CD check scored 62%") {
		t.Fatalf("the batch button shows the notice: %s", resp.Request.URL)
	}
	if len(gh.Pulls("demo/shop")) != 0 {
		t.Fatal("no pull request may open")
	}
}

func TestCheckThatCannotRunSaysWhatToDo(t *testing.T) {
	srv, gh, c, _ := gateRig(t, func(items []*book.Item) error {
		return &fixpr.GateBlocked{Threshold: 70, Reason: "sign in to Tomosu cloud on the Profile page, then accept again.", Findings: len(items)}
	})
	resp, err := c.PostForm(srv.URL+"/findings/accept-all", url.Values{"format": {"html"}, "repo": {"demo/shop"}, "csrf": {csrfOf(c, srv.URL)}})
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if !strings.Contains(string(body), "Not opened: the CI/CD check could not run") || !strings.Contains(string(body), "sign in to Tomosu cloud") {
		t.Fatal("a check that could not run must say so, and how to fix it")
	}
	if len(gh.Pulls("demo/shop")) != 0 {
		t.Fatal("an unchecked change never opens a pull request")
	}
}

func TestPassingCheckOpensThePullRequest(t *testing.T) {
	var seen int
	srv, gh, c, id := gateRig(t, func(items []*book.Item) error { seen += len(items); return nil })
	resp, err := c.PostForm(srv.URL+"/api/findings/"+id+"/accept", url.Values{"format": {"html"}, "back": {"/findings?view=open"}, "csrf": {csrfOf(c, srv.URL)}})
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if seen != 1 || len(gh.Pulls("demo/shop")) != 1 {
		t.Fatalf("the check saw %d change(s); pull requests: %d", seen, len(gh.Pulls("demo/shop")))
	}
}

func TestGateTextCarriesTheListWhereThereIsNoRoom(t *testing.T) {
	gb := blocked([]*book.Item{{}}).(*fixpr.GateBlocked)
	txt := gateText(gb)
	for _, want := range []string{"scored 62%", "One change weakens a timeout.", "app.py:12", "Fix: keep a floor of one second"} {
		if !strings.Contains(txt, want) {
			t.Errorf("%q is missing from %q", want, txt)
		}
	}
	if !strings.Contains(gateText(&fixpr.GateBlocked{Reason: "too large."}), "could not run") {
		t.Fatal("the not-checked wording")
	}
}

// gateConsole is a console with just the settings page's needs.
type gateConsole struct {
	Console
	settings []Setting
	saved    map[string]string
}

func (c *gateConsole) Settings() []Setting { return c.settings }
func (c *gateConsole) SaveSettings(changes map[string]string, actor string) (SaveResult, error) {
	c.saved = changes
	return SaveResult{File: "config.yaml", Saved: []string{"ci_gate.enabled"}}, nil
}

// gatePRI is a Tomosu cloud sign-in with the given plan.
type gatePRI struct {
	PRI
	plan string
}

func (p gatePRI) Status() cloudclient.Status {
	return cloudclient.Status{SignedIn: true, Plan: p.plan}
}

func gateSettings() []Setting {
	return []Setting{
		{Key: "ci_gate.enabled", Value: "true", Group: "General"},
		{Key: "ci_gate.mode", Value: "custom", Group: "General"},
		{Key: "ci_gate.prompt", Value: "Reject any change that touches authentication.", Group: "General"},
	}
}

func settingsServer(t *testing.T, plan string, st []Setting) (*httptest.Server, *gateConsole) {
	t.Helper()
	con := &gateConsole{settings: st}
	h, err := Handler(Config{Console: con, Runtime: stubRuntime{}, Token: testToken, PRI: gatePRI{plan: plan}})
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(h)
	t.Cleanup(srv.Close)
	return srv, con
}

func TestSettingsShowTheCICDControlsToProOnly(t *testing.T) {
	srv, _ := settingsServer(t, cloudclient.PlanPro, gateSettings())
	page := get(t, srv.URL+"/settings?token="+testToken)
	for _, want := range []string{`name="set.ci_gate.enabled"`, `name="set.ci_gate.mode"`, `<textarea name="set.ci_gate.prompt"`,
		"Reject any change that touches authentication.", "My own CI/CD", "intelligent CI/CD", `data-gate="prompt"`} {
		if !strings.Contains(page, want) {
			t.Errorf("a Pro account's Settings page lacks %q", want)
		}
	}
	// On and custom: nothing is hidden.
	if strings.Contains(page, `data-gate="mode" hidden`) || strings.Contains(page, `data-gate="prompt" hidden`) {
		t.Error("with the check on and a custom prompt, both rows are shown")
	}

	off := gateSettings()
	off[0].Value, off[1].Value = "false", "tomosu"
	srv, _ = settingsServer(t, cloudclient.PlanPro, off)
	page = get(t, srv.URL+"/settings?token="+testToken)
	if !strings.Contains(page, `data-gate="mode" hidden`) || !strings.Contains(page, `data-gate="prompt" hidden`) {
		t.Error("with the check off, the mode and the prompt are asked for only once it is turned on")
	}
}

func TestSettingsLockTheCICDCheckOnCommunity(t *testing.T) {
	srv, con := settingsServer(t, cloudclient.PlanCommunity, gateSettings())
	page := get(t, srv.URL+"/settings?token="+testToken)
	if !strings.Contains(page, "A Pro feature") || !strings.Contains(page, "Unlock to get this feature") {
		t.Error("a Community account sees the lock")
	}
	for _, no := range []string{`name="set.ci_gate.enabled"`, `name="set.ci_gate.mode"`, `name="set.ci_gate.prompt"`} {
		if strings.Contains(page, no) {
			t.Errorf("a Community account must not get the control %s", no)
		}
	}
	// And the server refuses to turn it on, whatever the page showed.
	resp, err := http.PostForm(srv.URL+"/api/settings", url.Values{"set.ci_gate.enabled": {"true"}, "token": {testToken}})
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusForbidden || con.saved != nil {
		t.Fatalf("turning it on without Pro: %s, saved %v", resp.Status, con.saved)
	}
	// A Pro account may.
	srv, con = settingsServer(t, cloudclient.PlanPro, gateSettings())
	resp, err = http.PostForm(srv.URL+"/api/settings", url.Values{"set.ci_gate.enabled": {"true"}, "token": {testToken}})
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK || con.saved["ci_gate.enabled"] != "true" {
		t.Fatalf("a Pro account turns it on: %s, saved %v", resp.Status, con.saved)
	}
}

// correctedOf is a corrected version of the demo finding's own patch: the same
// change with a different, visible detail.
func correctedOf(t *testing.T, b *book.Book, id string) (orig, corrected string) {
	t.Helper()
	it, err := b.Get(context.Background(), id)
	if err != nil || it == nil || !strings.Contains(it.Fix.Patch, "min(30.0") {
		t.Fatalf("the demo finding's patch: %v", err)
	}
	return it.Fix.Patch, strings.Replace(it.Fix.Patch, "min(30.0", "min(10.0", 1)
}

// blockingOnce is a check that holds back the first time it sees the finding,
// stores what it said (as the engine does) and passes afterwards.
func blockingOnce(t *testing.T, id string, seen *[][]string, corrected func() string) func(b *book.Book) func([]*book.Item) error {
	return func(b *book.Book) func([]*book.Item) error {
		calls := 0
		return func(items []*book.Item) error {
			var got []string
			for _, it := range items {
				got = append(got, it.ID+"|"+it.Fix.Patch)
			}
			*seen = append(*seen, got)
			calls++
			if calls > 1 {
				return nil
			}
			fx := fixpr.GateFix{ID: id, File: "app.py", Diff: corrected(), Checked: true, Safety: []string{"applies to the file as it is now"}}
			gb := &fixpr.GateBlocked{Checked: true, Score: 40, Threshold: 70, Summary: "One change weakens a timeout.", Findings: len(items), Repo: "demo/shop",
				Issues: []fixpr.GateIssue{{ID: id, File: "app.py", Line: 80, Severity: "high", Category: "behaviour", Problem: "the delay is too long", Recommendation: "cap it lower"}},
				Fixes:  []fixpr.GateFix{fx}}
			for _, it := range items {
				gb.IDs = append(gb.IDs, it.ID)
			}
			b.SetReview(id, finding.GateReview{Score: 40, Threshold: 70, Issues: []finding.GateReviewIssue{{File: "app.py", Line: 80, Severity: "high", Category: "behaviour", Problem: "the delay is too long", Recommendation: "cap it lower"}},
				CorrectedPatch: fx.Diff, CorrectedChecked: true, CorrectedSafety: fx.Safety})
			return gb
		}
	}
}

// blockedRig is a console whose check holds the demo finding back once and
// offers a corrected fix, then passes. seen records what each check saw.
func blockedRig(t *testing.T) (srv *httptest.Server, gh *ghtest.Fake, c *http.Client, id string, b *book.Book, seen *[][]string) {
	t.Helper()
	var corrected string
	var s [][]string
	// A first console tells the finding's id and its corrected patch, which the
	// second one needs to be built with.
	_, _, _, id0, b0 := gateRigBook(t, blockingOnce(t, "", &s, func() string { return corrected }))
	_, corrected = correctedOf(t, b0, id0)
	s = nil
	srv, gh, c, id, b = gateRigBook(t, blockingOnce(t, id0, &s, func() string { return corrected }))
	if id != id0 {
		t.Fatalf("the same finding has the same id: %s vs %s", id, id0)
	}
	return srv, gh, c, id, b, &s
}

func TestBlockedBannerOffersTheCorrectedFixAndOneButton(t *testing.T) {
	srv, gh, c, _, _, _ := blockedRig(t)
	resp, err := c.PostForm(srv.URL+"/findings/accept-all", url.Values{"format": {"html"}, "repo": {"demo/shop"}, "csrf": {csrfOf(c, srv.URL)}})
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	page := string(body)
	for _, want := range []string{"Corrected fixes", "checked against the file", "min(10.0", "Use the corrected fixes, check again and open the pull request", "/api/findings/gate/", "Open the finding"} {
		if !strings.Contains(page, want) {
			t.Errorf("the banner lacks %q", want)
		}
	}
	if len(gh.Pulls("demo/shop")) != 0 {
		t.Fatal("nothing opens until the person chooses")
	}
}

func TestCorrectedFixButtonChecksAgainAndOpensThePullRequestWithTheCorrection(t *testing.T) {
	srv, gh, c, id, b, seen := blockedRig(t)
	// 1. Accept all: held back, the corrected fix is offered.
	resp, err := c.PostForm(srv.URL+"/findings/accept-all", url.Values{"format": {"html"}, "repo": {"demo/shop"}, "csrf": {csrfOf(c, srv.URL)}})
	if err != nil {
		t.Fatal(err)
	}
	gate := resp.Request.URL.Query().Get("gate")
	resp.Body.Close()
	if gate == "" || len(gh.Pulls("demo/shop")) != 0 {
		t.Fatalf("held back with a notice: gate=%q", gate)
	}
	// The finding's page shows the check and offers the correction, still on the original fix.
	page := get(t, srv.URL+"/findings/"+id)
	for _, want := range []string{"CI/CD check", "the delay is too long", "cap it lower", "Use the corrected fix", "min(10.0"} {
		if !strings.Contains(page, want) {
			t.Errorf("the finding's page lacks %q", want)
		}
	}

	// 2. The button: choose the corrected fixes, check again, open the pull request.
	resp, err = c.PostForm(srv.URL+"/api/findings/gate/"+gate+"/apply", url.Values{"format": {"html"}, "csrf": {csrfOf(c, srv.URL)}})
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if len(*seen) != 2 {
		t.Fatalf("the check ran again on the corrected change: %d runs", len(*seen))
	}
	second := ""
	for _, e := range (*seen)[1] {
		if strings.HasPrefix(e, id+"|") {
			second = e
		}
	}
	if !strings.Contains(second, "min(10.0") || strings.Contains(second, "min(30.0") {
		t.Fatal("the second check saw the corrected change, not the original")
	}
	ps := gh.Pulls("demo/shop")
	if len(ps) != 1 {
		t.Fatalf("the pull request opens once the corrected change passes: %d", len(ps))
	}
	file, ok := gh.File("demo/shop", ps[0].Head, "app.py")
	// Other findings of the batch add backoff elsewhere; this one's lines are right after its warning.
	if !ok || !strings.Contains(file, "attempt + 1)\n            time.sleep(min(10.0") || strings.Contains(file, "attempt + 1)\n            time.sleep(min(30.0") {
		i := strings.Index(file, "payment attempt")
		t.Fatalf("the pull request carries the corrected change, not the original (ok=%v):\n%q", ok, file[max(0, i-80):min(len(file), i+260)])
	}
	it, _ := b.Get(context.Background(), id)
	if it.Fix.Kind != finding.FixAIDraft || !strings.Contains(it.Fix.Patch, "min(10.0") {
		t.Fatalf("the finding's fix is the corrected one now: %+v", it.Fix)
	}

	// 3. A result that expired, or that has no corrected fix, does nothing.
	resp, _ = c.PostForm(srv.URL+"/api/findings/gate/nope/apply", url.Values{"csrf": {csrfOf(c, srv.URL)}})
	if resp.StatusCode != http.StatusNotFound {
		t.Fatalf("an unknown result: %s", resp.Status)
	}
	resp.Body.Close()
}

func TestFindingPageSwitchesBetweenTheOriginalAndTheCorrectedFix(t *testing.T) {
	srv, _, c, id, b, _ := blockedRig(t)
	resp, _ := c.PostForm(srv.URL+"/findings/accept-all", url.Values{"format": {"html"}, "repo": {"demo/shop"}, "csrf": {csrfOf(c, srv.URL)}})
	resp.Body.Close()

	use := func(which string) {
		t.Helper()
		resp, err := c.PostForm(srv.URL+"/api/findings/"+id+"/gate-fix", url.Values{"format": {"html"}, "use": {which}, "csrf": {csrfOf(c, srv.URL)}})
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
	}
	use("corrected")
	it, _ := b.Get(context.Background(), id)
	if !strings.Contains(it.Fix.Patch, "min(10.0") {
		t.Fatal("the corrected fix is in use")
	}
	if page := get(t, srv.URL+"/findings/"+id); !strings.Contains(page, "The corrected change") || !strings.Contains(page, "Use the original fix instead") {
		t.Fatal("the page says the corrected change is in use and offers the way back")
	}
	use("original")
	it, _ = b.Get(context.Background(), id)
	if !strings.Contains(it.Fix.Patch, "min(30.0") {
		t.Fatal("back to the original fix")
	}
	resp, _ = c.PostForm(srv.URL+"/api/findings/"+id+"/gate-fix", url.Values{"use": {"sideways"}, "csrf": {csrfOf(c, srv.URL)}})
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("an unknown choice: %s", resp.Status)
	}
	resp.Body.Close()
}
