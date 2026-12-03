// Copyright 2026 Tomosu AI Inc and the Tomosu contributors
// SPDX-License-Identifier: AGPL-3.0-only
// Additional terms under AGPL section 7 apply: see ADDITIONAL-TERMS.md.

package ui

import (
	"encoding/json"
	"net/http"
	"net/url"
	"strings"
	"testing"
)

func openCount(t *testing.T, base, repo string) int {
	t.Helper()
	var out struct {
		Findings []struct {
			Location struct {
				Repo string `json:"repo"`
			} `json:"location"`
			Reaction *struct{} `json:"reaction"`
		} `json:"findings"`
	}
	if err := json.Unmarshal([]byte(get(t, base+"/api/findings")), &out); err != nil {
		t.Fatal(err)
	}
	n := 0
	for _, f := range out.Findings {
		if f.Location.Repo == repo && f.Reaction == nil {
			n++
		}
	}
	return n
}

func TestAcceptAllRecordsOnlyTheChosenRepoAndOpensNoPR(t *testing.T) {
	srv, _ := recsServer(t)
	repo := firstRepo(t, srv)
	want := openCount(t, srv.URL, repo)
	if want == 0 {
		t.Skip("no open findings")
	}
	resp, err := http.PostForm(srv.URL+"/api/findings/accept-all", url.Values{"repo": {repo}, "token": {"wrong-token-000000000"}})
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("needs the right to make changes: %s", resp.Status)
	}
	if openCount(t, srv.URL, repo) != want {
		t.Fatal("a refused request must record nothing")
	}
	r2, _ := http.PostForm(srv.URL+"/api/findings/accept-all", url.Values{"token": {testToken}})
	r2.Body.Close()
	if r2.StatusCode != http.StatusBadRequest {
		t.Fatalf("a repository is required: %s", r2.Status)
	}
	r3, err := http.PostForm(srv.URL+"/api/findings/accept-all", url.Values{"repo": {repo}, "token": {testToken}})
	if err != nil {
		t.Fatal(err)
	}
	var res struct {
		Accepted, Skipped int
	}
	_ = json.NewDecoder(r3.Body).Decode(&res)
	r3.Body.Close()
	if r3.StatusCode != http.StatusOK || res.Accepted != want {
		t.Fatalf("accept all: %s %+v, want %d", r3.Status, res, want)
	}
	if got := openCount(t, srv.URL, repo); got != 0 {
		t.Fatalf("%d still open in %s", got, repo)
	}
	// Run again: nothing left to decide.
	r4, _ := http.PostForm(srv.URL+"/api/findings/accept-all", url.Values{"repo": {repo}, "token": {testToken}})
	_ = json.NewDecoder(r4.Body).Decode(&res)
	r4.Body.Close()
	if res.Accepted != 0 {
		t.Fatalf("second run accepted %d", res.Accepted)
	}
}

func TestRejectAllRecordsRejectedWithNoReason(t *testing.T) {
	srv, _ := recsServer(t)
	repo := firstRepo(t, srv)
	want := openCount(t, srv.URL, repo)
	r, err := http.PostForm(srv.URL+"/api/findings/reject-all", url.Values{"repo": {repo}, "token": {testToken}})
	if err != nil {
		t.Fatal(err)
	}
	var res struct{ Rejected int }
	_ = json.NewDecoder(r.Body).Decode(&res)
	r.Body.Close()
	if r.StatusCode != http.StatusOK || res.Rejected != want {
		t.Fatalf("reject all: %s %+v, want %d", r.Status, res, want)
	}
	if openCount(t, srv.URL, repo) != 0 {
		t.Fatal("findings still open")
	}
	if rej := get(t, srv.URL+"/api/findings?view=rejected"); !strings.Contains(rej, repo) {
		t.Error("rejected view lacks the findings")
	}
}

func TestFindingsPageShowsBulkButtonsNextToAutoFix(t *testing.T) {
	srv, _ := recsServer(t)
	repo := firstRepo(t, srv)
	page := get(t, srv.URL+"/findings?repo="+url.QueryEscape(repo))
	for _, want := range []string{"Auto Fix", "Accept all", "Reject all", "/findings/accept-all", "/findings/reject-all"} {
		if !strings.Contains(page, want) {
			t.Errorf("page lacks %q", want)
		}
	}
	none := get(t, srv.URL+"/findings")
	if !strings.Contains(none, "Accept all") || strings.Contains(none, `action="/findings/accept-all"`) {
		t.Error("without a repository the buttons show disabled and post nowhere")
	}
	done := get(t, srv.URL+"/findings?repo="+url.QueryEscape(repo)+"&done=bulk-accepted&n=3")
	if !strings.Contains(done, "<strong>Accepted</strong>") || strings.Contains(done, "finding(s)") {
		t.Error("done banner should just say Accepted")
	}
	rej := get(t, srv.URL+"/findings?repo="+url.QueryEscape(repo)+"&done=bulk-rejected&n=3")
	if !strings.Contains(rej, "<strong>Rejected</strong>") {
		t.Error("done banner should just say Rejected")
	}
}

func TestRejectAllAfterAcceptAllRejectsThemToo(t *testing.T) {
	srv, _ := recsServer(t)
	repo := firstRepo(t, srv)
	want := openCount(t, srv.URL, repo)
	r, _ := http.PostForm(srv.URL+"/api/findings/accept-all", url.Values{"repo": {repo}, "token": {testToken}})
	r.Body.Close()
	r2, err := http.PostForm(srv.URL+"/api/findings/reject-all", url.Values{"repo": {repo}, "token": {testToken}})
	if err != nil {
		t.Fatal(err)
	}
	var res struct{ Rejected int }
	_ = json.NewDecoder(r2.Body).Decode(&res)
	r2.Body.Close()
	if res.Rejected != want {
		t.Fatalf("rejected %d, want %d (accepted findings must be rejected too)", res.Rejected, want)
	}
	if acc := get(t, srv.URL+"/api/findings?view=accepted"); strings.Contains(acc, repo) {
		t.Error("findings are still listed as accepted")
	}
}

func TestBulkButtonsGrayOutTheOppositeOne(t *testing.T) {
	srv, _ := recsServer(t)
	repo := firstRepo(t, srv)
	page := func(extra string) string { return get(t, srv.URL+"/findings?repo="+url.QueryEscape(repo)+extra) }
	if p := page(""); strings.Contains(p, "You just ") {
		t.Fatal("by default both buttons are live")
	}
	p := page("&done=bulk-accepted")
	if !strings.Contains(p, "You just accepted") || strings.Contains(p, "You just rejected") {
		t.Error("after Accept all only Reject all is grayed out")
	}
	p = page("&done=bulk-rejected")
	if !strings.Contains(p, "You just rejected") || strings.Contains(p, "You just accepted") {
		t.Error("after Reject all only Accept all is grayed out")
	}
}
