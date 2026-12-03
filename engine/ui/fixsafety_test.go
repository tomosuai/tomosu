// Copyright 2026 Tomosu AI Inc and the Tomosu contributors
// SPDX-License-Identifier: AGPL-3.0-only
// Additional terms under AGPL section 7 apply: see ADDITIONAL-TERMS.md.

package ui

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/tomosuai/tomosu/engine/fixpr"
	"github.com/tomosuai/tomosu/engine/fixsafety"
	"github.com/tomosuai/tomosu/engine/internal/booktest"
	"github.com/tomosuai/tomosu/engine/outcome"
)

type fakeFixes struct{ ts []outcome.Timeline }

func (f fakeFixes) All() []outcome.Timeline { return f.ts }
func (f fakeFixes) Get(id string) *outcome.Timeline {
	for _, t := range f.ts {
		if t.FindingID == id {
			return &t
		}
	}
	return nil
}

func fixSafetyServer(t *testing.T, ts func(id string) []outcome.Timeline) (*httptest.Server, string) {
	t.Helper()
	b, _, _ := booktest.Setup(t, "../..", true)
	probe, err := Handler(Config{Recs: b, Runtime: stubRuntime{}, Token: testToken})
	if err != nil {
		t.Fatal(err)
	}
	ps := httptest.NewServer(probe)
	id := findingID(t, ps, "01.retry-backoff", "checkout")
	ps.Close()
	h, err := Handler(Config{Recs: b, Runtime: stubRuntime{}, Token: testToken, Fixes: fakeFixes{ts(id)}})
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(h)
	t.Cleanup(srv.Close)
	return srv, id
}

// A finding whose fix went into a pull request shows its way to production,
// with the paid steps locked like the PRI card.
func TestSafetyTimelineOnTheFinding(t *testing.T) {
	merged := time.Now().Add(-2 * time.Hour)
	srv, id := fixSafetyServer(t, func(id string) []outcome.Timeline {
		return []outcome.Timeline{{FindingID: id, CheckID: "01.retry-backoff", Repo: "acme/shop", Number: 12, Stage: outcome.StagePresent,
			OpenedAt: merged.Add(-time.Hour), MergedAt: &merged, PresentAt: &merged, PresentCommit: "abcdef1234567", Note: "in the code; waiting for a service to run it"}}
	})
	page := get(t, srv.URL+"/findings/"+id)
	for _, want := range []string{"Fix safety", "Pull request opened", "#12", "Merged", "In the code", "abcdef1234", "Deployed", "Kept 14 days",
		"Checks followed and repaired", "Production checked after the deploy", "Unlock to get this feature", `href="/fix-safety?back=`} {
		if !strings.Contains(page, want) {
			t.Errorf("finding page lacks %q", want)
		}
	}
	// The API gives the same timeline; the paid steps say they are locked.
	var resp struct {
		Timeline  outcome.Timeline `json:"timeline"`
		PaidSteps string           `json:"paid_steps"`
	}
	if err := json.Unmarshal([]byte(get(t, srv.URL+"/api/fixes/"+id+"/timeline")), &resp); err != nil || resp.Timeline.Number != 12 || resp.PaidSteps != "locked" {
		t.Fatalf("timeline API: %+v %v", resp, err)
	}
	if r, _ := http.Get(srv.URL + "/api/fixes/nope/timeline"); r.StatusCode != http.StatusNotFound {
		t.Fatalf("unknown finding: %d", r.StatusCode)
	}
	all := get(t, srv.URL+"/api/fixes/timelines")
	if !strings.Contains(all, `"present": 1`) {
		t.Fatalf("timelines API counts: %s", all)
	}
}

// Without the tracker (scan, ui) nothing about fix safety appears and its
// API is not there; the unlock page still explains the feature.
func TestNoTrackerNoTimeline(t *testing.T) {
	srv, _ := recsServer(t)
	id := findingID(t, srv, "01.retry-backoff", "checkout")
	if page := get(t, srv.URL+"/findings/"+id); strings.Contains(page, "Fix safety") {
		t.Error("no timeline without a tracker")
	}
	if r, _ := http.Get(srv.URL + "/api/fixes/timelines"); r.StatusCode != http.StatusNotFound {
		t.Errorf("no timelines API without a tracker: %d", r.StatusCode)
	}
	page := get(t, srv.URL+"/fix-safety?back=/findings")
	for _, want := range []string{"Fix safety", "Unlock to get this feature", "Continue with Google", "Continue with GitHub", "not open yet", "Automatic revert", "No code", `href="/findings"`} {
		if !strings.Contains(page, want) {
			t.Errorf("unlock page lacks %q", want)
		}
	}
	// An unsafe back link is not followed.
	if page := get(t, srv.URL+"/fix-safety?back=https://evil.example"); strings.Contains(page, "evil.example") {
		t.Error("back link must stay on this console")
	}
}

func TestRevertedAndClosedSteps(t *testing.T) {
	now := time.Now()
	rv := timelineSteps(&outcome.Timeline{Stage: outcome.StageReverted, OpenedAt: now, MergedAt: &now, PresentAt: &now, RevertedAt: &now, RevertedCommit: "c2"})
	if last := rv[len(rv)-1]; last.Name != "Reverted" || !last.Bad {
		t.Fatalf("reverted: %+v", rv)
	}
	cl := timelineSteps(&outcome.Timeline{Stage: outcome.StageClosed, OpenedAt: now})
	if last := cl[len(cl)-1]; last.Name != "Closed without merging" || !last.Bad {
		t.Fatalf("closed: %+v", cl)
	}
	if timelineSteps(nil) != nil {
		t.Fatal("no steps without a timeline")
	}
}

// The Dashboard's Fixes in flight panel counts stages and keeps the paid
// production check locked.
func TestFixesInFlightPanel(t *testing.T) {
	ts := []outcome.Timeline{{FindingID: "a", CheckID: "01.x", Repo: "r/x", Stage: outcome.StageOpen}, {FindingID: "b", CheckID: "01.y", Repo: "r/x", Stage: outcome.StageDeployed}}
	s := &server{cfg: Config{Fixes: fakeFixes{ts}}}
	f := s.flight()
	if f == nil || f.Counts.Open != 1 || f.Counts.Deployed != 1 || len(f.Recent) != 2 {
		t.Fatalf("flight: %+v", f)
	}
	var buf bytes.Buffer
	if err := pageTmpl.ExecuteTemplate(&buf, "flight", f); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"Fixes in flight", "pull requests open", "Deployed", "PR open", "Unlock to get this feature", `href="/fix-safety?back=%2Fdashboard"`} {
		if !strings.Contains(buf.String(), want) {
			t.Errorf("panel lacks %q", want)
		}
	}
	if (&server{}).flight() != nil || (&server{cfg: Config{Fixes: fakeFixes{}}}).flight() != nil {
		t.Error("no panel without a tracker or fixes")
	}
}

type fakeSafety struct {
	v       fixsafety.Verdict
	reverts []string
}

func (f *fakeSafety) Entitled() bool { return true }
func (f *fakeSafety) Verdict(id string) (fixsafety.Verdict, bool) {
	return f.v, f.v.Verdict != ""
}
func (f *fakeSafety) Revert(_ context.Context, id, token, actor string) (*fixpr.Record, error) {
	f.reverts = append(f.reverts, id+" "+actor)
	return &fixpr.Record{FindingID: id, Number: 13, URL: "https://github.com/acme/shop/pull/13"}, nil
}

// With the paid plan, the production step shows Tomosu cloud's verdict;
// a regression says so on the finding with a button for the revert pull
// request. The unlock page says the feature is early access.
func TestRegressedFixOnTheFinding(t *testing.T) {
	b, _, _ := booktest.Setup(t, "../..", true)
	probe, err := Handler(Config{Recs: b, Runtime: stubRuntime{}, Token: testToken})
	if err != nil {
		t.Fatal(err)
	}
	ps := httptest.NewServer(probe)
	id := findingID(t, ps, "01.retry-backoff", "checkout")
	ps.Close()
	merged := time.Now().Add(-5 * time.Hour)
	fs := &fakeSafety{v: fixsafety.Verdict{Fix: "f_x", At: time.Now(), Verdict: fixsafety.VerdictRegressed, Summary: map[string]string{"error_rate_change": "+40%"}}}
	h, err := Handler(Config{Recs: b, Runtime: stubRuntime{}, Token: testToken, FixSafety: fs,
		Fixes: fakeFixes{[]outcome.Timeline{{FindingID: id, CheckID: "01.retry-backoff", Repo: "acme/shop", Number: 12, Stage: outcome.StageDeployed,
			OpenedAt: merged.Add(-time.Hour), MergedAt: &merged, PresentAt: &merged, DeployedAt: &merged, Services: []string{"prod / shop"}}}}})
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(h)
	defer srv.Close()
	page := get(t, srv.URL+"/findings/"+id)
	for _, want := range []string{"Regressed: the service got worse after this fix was deployed (error rate &#43;40%)", "The finding is open again", "Open a revert pull request", "coming in a later version"} {
		if !strings.Contains(page, want) {
			t.Errorf("finding page lacks %q", want)
		}
	}
	if strings.Contains(page, "Unlock to get this feature") {
		t.Error("the paid steps are unlocked for this plan")
	}
	if !strings.Contains(get(t, srv.URL+"/fix-safety"), "Early access") {
		t.Error("unlock page lacks the early access label")
	}
	// Opening the revert needs a GitHub sign-in: the machine key alone is refused.
	req, _ := http.NewRequest("POST", srv.URL+"/api/findings/"+id+"/revert", nil)
	req.Header.Set("Authorization", "Bearer "+testToken)
	r, err := http.DefaultClient.Do(req)
	if err != nil || r.StatusCode != http.StatusUnauthorized || len(fs.reverts) != 0 {
		t.Fatalf("revert without GitHub: %v %v %v", err, r.StatusCode, fs.reverts)
	}
}
