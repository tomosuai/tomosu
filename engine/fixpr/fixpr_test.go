// Copyright 2026 Tomosu AI Inc and the Tomosu contributors
// SPDX-License-Identifier: AGPL-3.0-only
// Additional terms under AGPL section 7 apply: see ADDITIONAL-TERMS.md.

package fixpr_test

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/tomosuai/tomosu/engine/book"
	"github.com/tomosuai/tomosu/engine/finding"
	"github.com/tomosuai/tomosu/engine/fixes"
	"github.com/tomosuai/tomosu/engine/fixpr"
	"github.com/tomosuai/tomosu/engine/ghapp"
	"github.com/tomosuai/tomosu/engine/ghapp/ghtest"
	"github.com/tomosuai/tomosu/engine/internal/booktest"
	"github.com/tomosuai/tomosu/engine/rules"
)

type rig struct {
	gh    *ghtest.Fake
	token string
	req   fixpr.Request
	src   string
}

func setup(t *testing.T, private bool) *rig {
	t.Helper()
	b, _, checks := booktest.Setup(t, "../..", true)
	items, err := b.List(context.Background(), book.Filter{View: "open"})
	if err != nil {
		t.Fatal(err)
	}
	var it *book.Item
	for i := range items {
		if items[i].CheckID == "01.retry-backoff" && items[i].Location.Symbol == "checkout" {
			it = &items[i]
		}
	}
	if it == nil || !it.Fix.DropIn() {
		t.Fatal("demo finding with a drop-in fix not found")
	}
	var check *rules.Check
	for _, c := range checks {
		if c.ID == it.CheckID {
			check = c
		}
	}
	src, _ := os.ReadFile(filepath.Join("../../demo/shop", it.Location.File))
	gh := ghtest.New()
	t.Cleanup(gh.Close)
	gh.Repos = []ghtest.Repo{{FullName: "demo/shop", Push: true, Private: private}}
	gh.AddFile("demo/shop", it.Location.File, string(src))
	cl := ghapp.NewClient(gh.Hosts())
	tok, err := cl.Exchange(context.Background(), &ghapp.App{ClientID: "x"}, gh.Code(), "http://x")
	if err != nil {
		t.Fatal(err)
	}
	ev, _ := rules.NewEvaluator(rules.DefaultLimits)
	return &rig{gh: gh, token: tok.Access, src: string(src),
		req: fixpr.Request{Finding: it.Finding, Check: check, Eval: ev, RulesVersion: "test", Hosts: gh.Hosts(), Token: tok.Access, Login: "octo", Link: "http://console/findings/" + it.ID}}
}

func TestAcceptOpensAPullRequestThatWaitsForReview(t *testing.T) {
	r := setup(t, true)
	rec, err := fixpr.Open(context.Background(), r.req)
	if err != nil {
		t.Fatal(err)
	}
	if rec.Number != 1 || rec.AutoMerge || !strings.Contains(rec.Note, "waits for a person") || rec.Branch != fixpr.Branch(r.req.Finding.ID) || rec.OpenedBy != "octo" {
		t.Fatalf("record: %+v", rec)
	}
	ps := r.gh.Pulls("demo/shop")
	if len(ps) != 1 || ps[0].Base != "main" || ps[0].AutoMerge != "" { // never auto-merge (security review S6)
		t.Fatalf("pull: %+v", ps)
	}
	main, _ := r.gh.File("demo/shop", "main", r.req.Finding.Location.File)
	if main != r.src {
		t.Fatal("the default branch must never be written to")
	}
	fixed, _ := r.gh.File("demo/shop", rec.Branch, r.req.Finding.Location.File)
	if !strings.Contains(fixed, "time.sleep(") || !strings.Contains(fixed, "tomosu") {
		t.Fatalf("the branch must carry the marked fix:\n%s", fixed)
	}
	if !strings.Contains(ps[0].Body, "Seen in production") || !strings.Contains(ps[0].Body, "Unverified") || !strings.Contains(ps[0].Body, "@octo") {
		t.Fatalf("private repo body:\n%s", ps[0].Body)
	}

	// Accepting again returns the open pull request, not a second one.
	again, err := fixpr.Open(context.Background(), r.req)
	if err != nil || !again.Existing || again.Number != 1 || len(r.gh.Pulls("demo/shop")) != 1 {
		t.Fatalf("second accept: %v %+v", err, again)
	}

	// Status: merged by GitHub once checks pass.
	st := fixpr.OpenStore(t.TempDir())
	st.Put(*rec)
	r.gh.Merge("demo/shop", 1)
	changed, err := st.Refresh(context.Background(), r.gh.Hosts(), func(context.Context, string) (string, error) { return r.token, nil })
	if err != nil || len(changed) != 1 || changed[0].State != fixpr.StateMerged {
		t.Fatalf("refresh: %v %+v", err, changed)
	}
	all, _ := st.List()
	s := fixpr.Summarise(all, time.Time{})
	if s.Opened != 1 || s.Merged != 1 || s.BySource["template"]["merged"] != 1 {
		t.Fatalf("stats: %+v", s)
	}
}

func TestPublicRepoGetsNoRuntimeEvidence(t *testing.T) {
	r := setup(t, false)
	if len(r.req.Finding.Evidence) == 0 {
		t.Skip("finding has no evidence in this setup")
	}
	if _, err := fixpr.Open(context.Background(), r.req); err != nil {
		t.Fatal(err)
	}
	body := r.gh.Pulls("demo/shop")[0].Body
	for _, e := range r.req.Finding.Evidence {
		if e.Summary != "" && strings.Contains(body, e.Summary) {
			t.Fatalf("runtime evidence posted on a public repository:\n%s", body)
		}
	}
	if strings.Contains(body, "Seen in production") {
		t.Fatalf("public body: %s", body)
	}
}

func TestNoAutoMergeLeavesItOpen(t *testing.T) {
	r := setup(t, true)
	r.gh.AutoMergeError = "Pull request is in clean status"
	rec, err := fixpr.Open(context.Background(), r.req)
	if err != nil {
		t.Fatal(err)
	}
	if rec.AutoMerge || !strings.Contains(rec.Note, "waits for a person") || r.gh.Pulls("demo/shop")[0].AutoMerge != "" {
		t.Fatalf("%+v", rec)
	}
}

func TestChangedOrFixedCodeIsHandled(t *testing.T) {
	r := setup(t, true)
	// Someone added lines above: the fix is recomputed for the new file.
	r.gh.AddFile("demo/shop", r.req.Finding.Location.File, "# a new comment\n# and another\n"+r.src)
	rec, err := fixpr.Open(context.Background(), r.req)
	if err != nil {
		t.Fatalf("shifted code: %v", err)
	}
	fixed, _ := r.gh.File("demo/shop", rec.Branch, r.req.Finding.Location.File)
	if !strings.HasPrefix(fixed, "# a new comment\n") || !strings.Contains(fixed, "time.sleep(") {
		t.Fatalf("recomputed fix:\n%.400s", fixed)
	}

	// The problem is gone on the default branch: nothing is opened.
	r2 := setup(t, true)
	r2.gh.AddFile("demo/shop", r2.req.Finding.Location.File, "def checkout():\n    return 1\n")
	if _, err := fixpr.Open(context.Background(), r2.req); !errors.Is(err, fixpr.ErrGone) {
		t.Fatalf("gone: %v", err)
	}
	if len(r2.gh.Pulls("demo/shop")) != 0 {
		t.Fatal("nothing may be opened when the problem is gone")
	}
}

func TestNoWriteAccess(t *testing.T) {
	r := setup(t, true)
	r.gh.Repos[0].Push = false
	if _, err := fixpr.Open(context.Background(), r.req); err == nil || !strings.Contains(err.Error(), "no write access") {
		t.Fatalf("read-only: %v", err)
	}
}

// A finding Tomosu Agent raised has no rule loaded, only its drafted fix.
// Accepting it as the first fix on a repository used to crash the engine
// (the console then said it could not reach the engine).
func TestAcceptAgentFindingWithNoRuleLoaded(t *testing.T) {
	r := setup(t, true)
	lines := strings.SplitN(r.src, "\n", 2)
	drafted := lines[0] + "  # checked by the agent\n" + lines[1]
	file := r.req.Finding.Location.File
	r.req.Finding = finding.Finding{ID: "f-agent-1", CheckID: finding.AICheckPrefix + "01", Title: "Agent finding", Category: "01",
		Origin: finding.OriginPreMerge, Risk: "a risk the agent named",
		Location: finding.Location{Repo: "demo/shop", File: file, StartLine: 1, Symbol: "checkout"},
		Fix:      &finding.Fix{Kind: finding.FixAIDraft, Patch: fixes.LineDiff(file, []byte(r.src), []byte(drafted)), Safety: []string{"parses"}}}
	r.req.Check = nil
	r.req.FixSource = "ai-drafted"

	rec, err := fixpr.Open(context.Background(), r.req)
	if err != nil {
		t.Fatal(err)
	}
	ps := r.gh.Pulls("demo/shop")
	if rec.Number != 1 || len(ps) != 1 || !strings.Contains(ps[0].Title, "Agent finding") || !strings.Contains(ps[0].Body, "**Agent finding**") {
		t.Fatalf("record %+v, pulls %+v", rec, ps)
	}
	if fixed, _ := r.gh.File("demo/shop", rec.Branch, file); fixed != drafted {
		t.Fatalf("the branch must carry the drafted fix:\n%s", fixed)
	}
	if body := fixpr.Body(r.req, &r.req.Finding, false); strings.Contains(body, "Prevents") {
		t.Fatalf("no rule, so nothing to say it prevents:\n%s", body)
	}
}
