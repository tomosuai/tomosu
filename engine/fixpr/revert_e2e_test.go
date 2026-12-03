// Copyright 2026 Tomosu AI Inc and the Tomosu contributors
// SPDX-License-Identifier: AGPL-3.0-only
// Additional terms under AGPL section 7 apply: see ADDITIONAL-TERMS.md.

package fixpr_test

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/tomosuai/tomosu/engine/fixpr"
)

// A merged fix that made production worse is taken out by a revert pull
// request against the code as it is now, never written to the default
// branch; with automatic revert it asks to merge once checks pass.
func TestRevertPullRequest(t *testing.T) {
	r := setup(t, true)
	ctx := context.Background()
	rec, err := fixpr.Open(ctx, r.req)
	if err != nil {
		t.Fatal(err)
	}
	st := fixpr.OpenStore(t.TempDir())
	st.Put(*rec)
	r.gh.Merge("demo/shop", rec.Number)
	tok := func(context.Context, string) (string, error) { return r.token, nil }
	if _, err := st.Refresh(ctx, r.gh.Hosts(), tok); err != nil {
		t.Fatal(err)
	}
	merged := st.ForFinding(r.req.Finding.ID)
	if merged == nil || merged.MergedAt == nil {
		t.Fatalf("not merged: %+v", merged)
	}
	file := r.req.Finding.Location.File
	// Someone else changes the file since, far from the fix.
	cur, _ := r.gh.File("demo/shop", "main", file)
	r.gh.AddFile("demo/shop", file, "# owned by the shop team\n"+cur)

	rev, err := fixpr.OpenRevert(ctx, fixpr.RevertRequest{Fix: *merged, Hosts: r.gh.Hosts(), Token: r.token, Why: "error rate +40% after the deploy", AutoMerge: true})
	if err != nil {
		t.Fatal(err)
	}
	if rev.Branch != fixpr.RevertBranch(r.req.Finding.ID) || !rev.AutoMerge || rev.FixSource != "revert" {
		t.Fatalf("record %+v", rev)
	}
	reverted, _ := r.gh.File("demo/shop", rev.Branch, file)
	if reverted != "# owned by the shop team\n"+r.src {
		t.Fatalf("the revert should take out only the fix:\n%s", reverted)
	}
	if now, _ := r.gh.File("demo/shop", "main", file); !strings.Contains(now, "tomosu") {
		t.Fatal("the default branch must never be written to")
	}
	ps := r.gh.Pulls("demo/shop")
	last := ps[len(ps)-1]
	if !strings.Contains(last.Title, "revert") || !strings.Contains(last.Body, "error rate +40%") || last.AutoMerge == "" {
		t.Fatalf("pull %+v", last)
	}

	// The lines around the fix changed since: the host's Revert button.
	r.gh.AddFile("demo/shop", file, strings.Replace(cur, "tomosu", "tomosu-edited", 1))
	if _, err := fixpr.OpenRevert(ctx, fixpr.RevertRequest{Fix: *merged, Hosts: r.gh.Hosts(), Token: r.token}); !errors.Is(err, fixpr.ErrRevertConflict) {
		t.Fatalf("edited fix: %v", err)
	}
}
