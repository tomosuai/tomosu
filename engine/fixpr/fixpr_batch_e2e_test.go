// Copyright 2026 Tomosu AI Inc and the Tomosu contributors
// SPDX-License-Identifier: AGPL-3.0-only
// Additional terms under AGPL section 7 apply: see ADDITIONAL-TERMS.md.

package fixpr_test

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/tomosuai/tomosu/engine/book"
	"github.com/tomosuai/tomosu/engine/fixpr"
	"github.com/tomosuai/tomosu/engine/ghapp"
	"github.com/tomosuai/tomosu/engine/ghapp/ghtest"
	"github.com/tomosuai/tomosu/engine/internal/booktest"
	"github.com/tomosuai/tomosu/engine/rules"
)

// Accepting several findings of one repository opens one pull request, not
// one each: one branch, a commit per finding so the history still says
// which fix is which, and a record per finding pointing at it so every
// surface that shows a finding's pull request keeps working.
func TestOpenBatchIsOnePullRequestForManyFixes(t *testing.T) {
	b, _, checks := booktest.Setup(t, "../..", true)
	items, err := b.List(context.Background(), book.Filter{View: "open"})
	if err != nil {
		t.Fatal(err)
	}
	byID := map[string]*rules.Check{}
	for _, c := range checks {
		byID[c.ID] = c
	}
	gh := ghtest.New()
	t.Cleanup(gh.Close)
	gh.Repos = []ghtest.Repo{{FullName: "demo/shop", Push: true, Private: true}}
	cl := ghapp.NewClient(gh.Hosts())
	tok, err := cl.Exchange(context.Background(), &ghapp.App{ClientID: "x"}, gh.Code(), "http://x")
	if err != nil {
		t.Fatal(err)
	}
	ev, _ := rules.NewEvaluator(rules.DefaultLimits)

	var rs []fixpr.Request
	files := map[string]bool{}
	for i := range items {
		it := items[i]
		if it.Location.Repo != "demo/shop" || !it.Fix.DropIn() || byID[it.CheckID] == nil {
			continue
		}
		if !files[it.Location.File] {
			src, _ := os.ReadFile(filepath.Join("../../demo/shop", it.Location.File))
			gh.AddFile("demo/shop", it.Location.File, string(src))
			files[it.Location.File] = true
		}
		rs = append(rs, fixpr.Request{Finding: it.Finding, Check: byID[it.CheckID], Eval: ev, RulesVersion: "test",
			Hosts: gh.Hosts(), Token: tok.Access, Login: "ana"})
		if len(rs) == 3 {
			break
		}
	}
	if len(rs) < 2 {
		t.Skipf("the demo book has %d drop-in fixes; this test needs two", len(rs))
	}

	res, err := fixpr.OpenBatch(context.Background(), rs)
	if err != nil {
		t.Fatalf("OpenBatch: %v", err)
	}
	pulls := gh.Pulls("demo/shop")
	if len(pulls) != 1 {
		t.Fatalf("pull requests opened = %d, want exactly one for the batch", len(pulls))
	}
	if len(res.Records) != len(rs) {
		t.Errorf("records = %d, want one per finding (%d)", len(res.Records), len(rs))
	}
	// Every record points at the one pull request, so each finding's page
	// can show it.
	for _, rec := range res.Records {
		if rec.Number != pulls[0].Number || rec.Branch != pulls[0].Head {
			t.Errorf("record %s points at %d/%s, want the batch's %d/%s", rec.FindingID, rec.Number, rec.Branch, pulls[0].Number, pulls[0].Head)
		}
	}
	if !strings.Contains(pulls[0].Body, "ana") {
		t.Error("the description must say who accepted the fixes")
	}
	if !strings.Contains(pulls[0].Title, "fixes") && len(rs) > 1 {
		t.Errorf("the title must say it carries several fixes, got %q", pulls[0].Title)
	}

	// Asking again for the same set finds the pull request already open.
	again, err := fixpr.OpenBatch(context.Background(), rs)
	if err != nil {
		t.Fatalf("second OpenBatch: %v", err)
	}
	if len(gh.Pulls("demo/shop")) != 1 {
		t.Error("asking twice must not open a second pull request")
	}
	for _, rec := range again.Records {
		if !rec.Existing {
			t.Error("the second ask must say the pull request was already open")
		}
	}
}
