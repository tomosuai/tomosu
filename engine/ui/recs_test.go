// Copyright 2026 Tomosu AI Inc and the Tomosu contributors
// SPDX-License-Identifier: AGPL-3.0-only
// Additional terms under AGPL section 7 apply: see ADDITIONAL-TERMS.md.

package ui

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/tomosuai/tomosu/engine/book"
	"github.com/tomosuai/tomosu/engine/finding"
	"github.com/tomosuai/tomosu/engine/graph"
	"github.com/tomosuai/tomosu/engine/internal/booktest"
	"github.com/tomosuai/tomosu/engine/rules"
)

const testToken = "test-token-0123456789"

func recsServer(t *testing.T) (*httptest.Server, []*rules.Check) {
	t.Helper()
	b, _, checks := booktest.Setup(t, "../..", true)
	// Recommendations live in the engine, which always has a runtime view.
	h, err := Handler(Config{Recs: b, Runtime: stubRuntime{}, Token: testToken})
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(h)
	t.Cleanup(srv.Close)
	return srv, checks
}

func get(t *testing.T, u string) string {
	t.Helper()
	resp, err := http.Get(u)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET %s: %s %s", u, resp.Status, b)
	}
	return string(b)
}

func findingID(t *testing.T, srv *httptest.Server, check, symbol string) string {
	var out struct {
		Findings []struct {
			ID       string `json:"id"`
			CheckID  string `json:"check_id"`
			Origin   string `json:"origin"`
			Location struct {
				Symbol string `json:"symbol"`
			} `json:"location"`
		} `json:"findings"`
	}
	if err := json.Unmarshal([]byte(get(t, srv.URL+"/api/findings")), &out); err != nil {
		t.Fatal(err)
	}
	for _, f := range out.Findings {
		if f.CheckID == check && f.Location.Symbol == symbol {
			return f.ID
		}
	}
	t.Fatalf("no %s in %s", check, symbol)
	return ""
}

func TestAcceptAndRejectNeedTheToken(t *testing.T) {
	srv, _ := recsServer(t)
	id := findingID(t, srv, "01.retry-backoff", "checkout")
	resp, _ := http.PostForm(srv.URL+"/api/findings/"+id+"/accept", url.Values{"token": {"wrong-token-000000000"}})
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("accept without the right token: %s", resp.Status)
	}
	resp, _ = http.PostForm(srv.URL+"/api/findings/"+id+"/accept", url.Values{"token": {testToken}})
	var acc struct {
		Patch string `json:"patch"`
	}
	json.NewDecoder(resp.Body).Decode(&acc)
	if resp.StatusCode != http.StatusOK || !strings.Contains(acc.Patch, "time.sleep(") {
		t.Fatalf("accept: %s, patch %q", resp.Status, acc.Patch)
	}
	rid := findingID(t, srv, "24.expiry-stampede", "top_products")
	resp, _ = http.PostForm(srv.URL+"/api/findings/"+rid+"/reject", url.Values{"token": {testToken}, "reason": {"bogus"}})
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("unknown reason: %s", resp.Status)
	}
	resp, _ = http.PostForm(srv.URL+"/api/findings/"+rid+"/reject", url.Values{"token": {testToken}, "reason": {"false-positive"}, "format": {"html"}})
	if resp.Request.URL.Query().Get("done") != "rejected" {
		t.Fatalf("an HTML reject redirects back with done=rejected, got %s", resp.Request.URL)
	}
	if strings.Contains(get(t, srv.URL+"/api/findings"), rid) {
		t.Fatal("rejected finding still open")
	}
	if !strings.Contains(get(t, srv.URL+"/api/findings?view=rejected"), rid) {
		t.Fatal("rejected finding missing from the rejected view")
	}
	if p := get(t, srv.URL+"/api/findings/"+id+"/patch"); !strings.HasPrefix(p, "--- a/app.py") {
		t.Fatalf("patch download: %q", p)
	}
}

// No surface may show detection logic: conditions and parameter values
// stay inside the engine. Pro bundles depend on this; it is checked here for
// every check, community or not.
func TestNoSurfaceShowsCheckLogic(t *testing.T) {
	srv, checks := recsServer(t)
	id := findingID(t, srv, "22.retry-repeats-one-time-action", "checkout")
	pages := []string{"/findings", "/findings?view=seen", "/findings/" + id, "/api/findings", "/api/findings/" + id}
	var all strings.Builder
	for _, p := range pages {
		all.WriteString(get(t, srv.URL+p))
	}
	out := all.String()
	for _, c := range checks {
		if c.Detect == nil {
			continue
		}
		var secrets []string
		for _, line := range strings.Split(c.Detect.Condition, "\n") {
			if l := strings.TrimSpace(line); len(l) >= 12 {
				secrets = append(secrets, l)
			}
		}
		for _, v := range c.Detect.Params {
			if s := fmt.Sprint(v); len(s) >= 12 {
				secrets = append(secrets, s)
			}
		}
		for _, s := range secrets {
			if strings.Contains(out, s) || strings.Contains(out, jsonEscape(s)) {
				t.Fatalf("check logic of %s appears in an output: %q", c.ID, s)
			}
		}
	}
}

func jsonEscape(s string) string {
	b, _ := json.Marshal(s)
	return strings.Trim(string(b), `"`)
}

type stubRuntime struct{}

func (stubRuntime) Services() ([]graph.ServiceSummary, error)   { return nil, nil }
func (stubRuntime) Service(int64) (*graph.ServiceDetail, error) { return nil, nil }
func (stubRuntime) Findings(string, int64) ([]finding.Finding, error) {
	return nil, nil
}
func (stubRuntime) Status() RuntimeStatus { return RuntimeStatus{Mode: "normal"} }

// A check that matches every call in one file produces a run of rows that
// differ only in their line number. They are collapsed into one row with the
// rest behind a disclosure, and nothing is lost.
func TestGroupRecsCollapsesARunInOneFile(t *testing.T) {
	item := func(check, file string, line int) book.Item {
		return book.Item{Finding: finding.Finding{
			ID: fmt.Sprintf("%s:%d", file, line), CheckID: check,
			Location: finding.Location{Repo: "o/r", File: file, StartLine: line},
		}, Name: check}
	}
	items := []book.Item{
		item("01.timeouts", "api.js", 10),
		item("01.timeouts", "api.js", 12),
		item("01.timeouts", "api.js", 14),
		item("01.timeouts", "other.js", 3), // different file: its own row
		item("14.tz", "api.js", 20),        // different check: its own row
		item("18.await", "a.js", 1),
		item("18.await", "a.js", 2), // only two: left as separate rows
	}
	got := groupRecs(items, false, nil)

	var leads, total int
	for _, g := range got {
		leads++
		total += 1 + len(g.More)
	}
	if total != len(items) {
		t.Fatalf("groups hold %d findings, want all %d", total, len(items))
	}
	if leads != 5 {
		t.Errorf("rows = %d, want 5 (one group of 3, plus 4 ungrouped)", leads)
	}
	if len(got[0].More) != 2 || got[0].File != "api.js" {
		t.Errorf("first group = %d more in %q, want 2 more in api.js", len(got[0].More), got[0].File)
	}
	for _, g := range got[1:] {
		if len(g.More) != 0 {
			t.Errorf("group for %s should not collapse: %d more", g.Lead.CheckID, len(g.More))
		}
	}
}

// The page context a row needs travels with the row, so rows inside a group
// render the same actions as rows outside one.
func TestGroupRecsCarriesPageContext(t *testing.T) {
	items := []book.Item{
		{Finding: finding.Finding{ID: "a", CheckID: "c", Location: finding.Location{File: "f.js", StartLine: 1}}},
		{Finding: finding.Finding{ID: "b", CheckID: "c", Location: finding.Location{File: "f.js", StartLine: 2}}},
		{Finding: finding.Finding{ID: "c", CheckID: "c", Location: finding.Location{File: "f.js", StartLine: 3}}},
	}
	got := groupRecs(items, true, graph.RejectReasons)
	if !got[0].Lead.GitHubOn || len(got[0].Lead.Reasons) == 0 {
		t.Error("the lead row lost its page context")
	}
	for _, m := range got[0].More {
		if !m.GitHubOn || len(m.Reasons) == 0 {
			t.Error("a row inside the group lost its page context")
		}
	}
}

// Every finding says which of the three cases produced it, the page counts
// them, and the count is a filter that narrows the list to that case.
func TestFindingsPageLabelsAndCountsHowEachWasFound(t *testing.T) {
	srv, _ := recsServer(t)
	page := get(t, srv.URL+"/findings")
	if !strings.Contains(page, `aria-label="Group"`) {
		t.Fatalf("the page must break findings down by how they were found:\n%s", page)
	}
	// The demo's findings come from rules with their own template fixes.
	if !strings.Contains(page, finding.RouteName[finding.RouteRuleFix]) {
		t.Errorf("expected a %q count on the page", finding.RouteName[finding.RouteRuleFix])
	}
	if !strings.Contains(page, `class="tag route rule-fix"`) {
		t.Error("each row must carry its route as a label")
	}

	// Filtering to a route the demo has keeps rows; one it has none of empties
	// the list rather than silently showing everything.
	kept := get(t, srv.URL+"/findings?how="+finding.RouteRuleFix)
	if !strings.Contains(kept, `class="tag route rule-fix"`) {
		t.Error("filtering to rule-fix must keep those findings")
	}
	if strings.Contains(kept, `class="tag route model-found"`) {
		t.Error("filtering to rule-fix must drop other routes")
	}
	none := get(t, srv.URL+"/findings?how="+finding.RouteModelFound)
	if !strings.Contains(none, "Nothing here") {
		t.Errorf("a route with no findings must show the empty state:\n%s", none)
	}
}

// The Findings page lets a reader pick one repository. Picking one keeps
// the severity and route filters already chosen, and says plainly that
// findings belonging to no repository are hidden while one is picked —
// otherwise they would appear to have vanished.
func TestFindingsRepositoryPicker(t *testing.T) {
	// A second repository, so there is something to choose between.
	other := finding.Finding{ID: "fb-other", CheckID: "01.external-call-timeouts", Origin: finding.OriginPreMerge,
		Location: finding.Location{Repo: "acme/api", File: "svc.py", StartLine: 3, Symbol: "call"},
		Fix:      &finding.Fix{Kind: finding.FixTemplate, Patch: "--- a\n+++ b\n"}}
	b, _, _ := booktest.SetupWith(t, "../..", true, func(c *book.Config) {
		c.Branches = func() []finding.Finding { return []finding.Finding{other} }
	})
	h, err := Handler(Config{Recs: b, Runtime: stubRuntime{}, Token: testToken})
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(h)
	t.Cleanup(srv.Close)

	page := get(t, srv.URL+"/findings")
	for _, want := range []string{"All repositories", "acme/api", "demo/shop"} {
		if !strings.Contains(page, want) {
			t.Fatalf("the picker must offer %q:\n%s", want, page)
		}
	}

	// Picking one repository shows only its findings.
	only := get(t, srv.URL+"/findings?repo=acme%2Fapi")
	if !strings.Contains(only, "/findings/fb-other") {
		t.Error("picking a repository must keep its own findings")
	}
	if strings.Contains(only, `class="t" href="/findings/f-`) {
		t.Error("picking a repository must drop the other repository's findings")
	}

	// Filters already chosen are carried as hidden fields, and the
	// repository itself is not, because it is the control.
	withFilters := get(t, srv.URL+"/findings?sev=high&how="+finding.RouteRuleFix)
	if !strings.Contains(withFilters, `<option value="high" selected>`) {
		t.Error("the severity control shows the chosen severity")
	}
	if !strings.Contains(withFilters, `<option value="rule-fix" selected>`) {
		t.Error("the found-by control shows the chosen route")
	}
	if strings.Contains(withFilters, `<input type="hidden" name="repo"`) {
		t.Error("the repository is the control itself, not a hidden field")
	}

	// A repository with nothing in the view being looked at stays in the
	// picker while it is the one chosen, so the control never looks as if
	// it reset itself.
	runtime := get(t, srv.URL+"/findings?repo=acme%2Fapi&view=runtime")
	if !strings.Contains(runtime, `<option value="acme/api" selected>acme/api (0)</option>`) {
		t.Errorf("the chosen repository must stay in the picker at zero:\n%s", runtime)
	}
}

// Origin moved out of the view tabs into its own control beside the
// repository, so the tabs say what state a finding is in and the select
// says where it came from. Links made before the move still work.
func TestFindingsOriginFilter(t *testing.T) {
	srv, _ := recsServer(t)
	page := get(t, srv.URL+"/findings")
	if !strings.Contains(page, `name="origin"`) || !strings.Contains(page, "Any origin") {
		t.Fatalf("the origin control must sit beside the repository:\n%s", page)
	}
	// The tabs are the state now, not the origin.
	for _, gone := range []string{`/findings?view=runtime"`, `/findings?view=pre-merge"`} {
		if strings.Contains(page, gone) {
			t.Errorf("origin must not also be a tab: %s", gone)
		}
	}
	// Only runtime findings when runtime is chosen.
	runtime := get(t, srv.URL+"/findings?origin=runtime")
	if !strings.Contains(runtime, "Runtime") {
		t.Error("choosing runtime must keep runtime findings")
	}
	if strings.Contains(runtime, `<strong>Pre-merge review</strong>`) {
		t.Error("choosing runtime must drop pre-merge findings")
	}
	// An old link is read as the origin it names, not lost.
	legacy := get(t, srv.URL+"/findings?view=runtime")
	if !strings.Contains(legacy, `<option value="runtime" selected>`) {
		t.Errorf("an old view=runtime link must select the runtime origin:\n%s", legacy)
	}
	// And the origin survives a severity filter.
	both := get(t, srv.URL+"/findings?origin=runtime&sev=critical")
	if !strings.Contains(both, `<option value="runtime" selected>`) {
		t.Error("the origin must survive choosing a severity")
	}
}

func TestFindingsShowFifteenRulesAPage(t *testing.T) {
	// 20 rules in one repository, one of them found in 8 places.
	var many []finding.Finding
	for i := 0; i < 20; i++ {
		many = append(many, finding.Finding{ID: fmt.Sprintf("fb-many-%02d", i), CheckID: fmt.Sprintf("01.rule-%02d", i), Origin: finding.OriginPreMerge,
			Location: finding.Location{Repo: "acme/many", File: fmt.Sprintf("svc%02d.py", i), StartLine: 3, Symbol: "call"},
			Fix:      &finding.Fix{Kind: finding.FixTemplate, Patch: "--- a\n+++ b\n"}})
	}
	for i := 0; i < 7; i++ {
		many = append(many, finding.Finding{ID: fmt.Sprintf("fb-more-%02d", i), CheckID: "01.rule-00", Origin: finding.OriginPreMerge,
			Location: finding.Location{Repo: "acme/many", File: fmt.Sprintf("extra%02d.py", i), StartLine: 9},
			Fix:      &finding.Fix{Kind: finding.FixTemplate, Patch: "--- a\n+++ b\n"}})
	}
	b, _, _ := booktest.SetupWith(t, "../..", true, func(c *book.Config) {
		c.Branches = func() []finding.Finding { return many }
	})
	h, err := Handler(Config{Recs: b, Runtime: stubRuntime{}, Token: testToken})
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(h)
	t.Cleanup(srv.Close)
	page := get(t, srv.URL+"/findings?repo=acme%2Fmany")
	if !strings.Contains(page, "27 matching findings") || !strings.Contains(page, "1–15 of 20") {
		t.Fatalf("15 rule cards a page, all findings counted:\n%.800s", between(page, "cardshead", "rcards"))
	}
	if strings.Count(page, `<section class="rcard`) != 15 || strings.Count(page, `class="pager"`) != 2 {
		t.Fatal("15 cards, with the pager above and below")
	}
	// The rule found in 8 places shows 5 and folds 3.
	if !strings.Contains(page, "Show 3 more") {
		t.Fatal("a card shows five places and folds the rest")
	}
	next := get(t, srv.URL+"/findings?repo=acme%2Fmany&page=2")
	if !strings.Contains(next, "16–20 of 20") || !strings.Contains(next, "repo=acme%2Fmany") {
		t.Fatal("page 2 holds the rest, keeping the filters in its links")
	}
}
