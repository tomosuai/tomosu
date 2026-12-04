// Copyright 2026 Tomosu AI Inc and the Tomosu contributors
// SPDX-License-Identifier: AGPL-3.0-only
// Additional terms under AGPL section 7 apply: see ADDITIONAL-TERMS.md.

package book_test

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/tomosuai/tomosu/engine/book"
	"github.com/tomosuai/tomosu/engine/finding"
	"github.com/tomosuai/tomosu/engine/graph"
	"github.com/tomosuai/tomosu/engine/internal/booktest"
)

const correctedPatch = "@@ -1,2 +1,2 @@\n-a\n+b\n"

func reviewBook(t *testing.T, dir string, now func() time.Time) (*book.Book, *graph.Store, string) {
	t.Helper()
	b, st, _ := booktest.SetupWith(t, "../..", true, func(c *book.Config) {
		c.DataDir = dir
		if now != nil {
			c.Now = now
		}
	})
	items, err := b.List(context.Background(), book.Filter{})
	if err != nil || len(items) == 0 {
		t.Fatalf("the demo has findings: %v", err)
	}
	for _, it := range items {
		if it.CheckID == "01.retry-backoff" && it.Location.Symbol == "checkout" {
			return b, st, it.ID
		}
	}
	t.Fatal("the demo's checkout finding is missing")
	return nil, nil, ""
}

func sampleReview() finding.GateReview {
	return finding.GateReview{Score: 55, Threshold: 70, Summary: "no",
		Issues:         []finding.GateReviewIssue{{File: "app.py", Line: 3, Severity: "high", Category: "security", Problem: "p", Recommendation: "r"}},
		CorrectedPatch: correctedPatch, CorrectedChecked: true, CorrectedSafety: []string{"applies to the file as it is now"}}
}

func TestReviewShowsOnTheFindingAndLeavesItsFixAloneUntilChosen(t *testing.T) {
	b, _, id := reviewBook(t, t.TempDir(), nil)
	ctx := context.Background()
	before, _ := b.Get(ctx, id)
	orig := before.Fix.Patch
	b.SetReview(id, sampleReview())
	it, _ := b.Get(ctx, id)
	if it.Review == nil || it.Review.Score != 55 || len(it.Review.Issues) != 1 || it.Review.CorrectedPatch != correctedPatch {
		t.Fatalf("the review is on the finding: %+v", it.Review)
	}
	if it.Fix.Patch != orig || it.Fix.Kind == finding.FixAIDraft {
		t.Fatal("offering a corrected fix must not change the finding's fix")
	}
}

func TestChoosingTheCorrectedFixMakesItTheFindingsFixAndCanBeUndone(t *testing.T) {
	b, _, id := reviewBook(t, t.TempDir(), nil)
	ctx := context.Background()
	before, _ := b.Get(ctx, id)
	if b.UseCorrected(id) {
		t.Fatal("nothing to choose before a review exists")
	}
	b.SetReview(id, sampleReview())
	if !b.UseCorrected(id) {
		t.Fatal("a review with a corrected fix can be chosen")
	}
	it, _ := b.Get(ctx, id)
	if it.Fix.Kind != finding.FixAIDraft || it.Fix.Patch != correctedPatch || !it.Fix.HasChange() {
		t.Fatalf("the corrected fix is the fix: %+v", it.Fix)
	}
	if it.Fix.Guidance != before.Fix.Guidance || !strings.Contains(it.Fix.BehaviorNote, "Corrected after the CI/CD check") {
		t.Fatalf("it keeps the written guidance and says where it came from: %+v", it.Fix)
	}
	if !b.UseOriginal(id) {
		t.Fatal("going back")
	}
	it, _ = b.Get(ctx, id)
	if it.Fix.Patch != before.Fix.Patch || it.Fix.Kind == finding.FixAIDraft {
		t.Fatalf("back to the original fix: %+v", it.Fix)
	}
}

func TestAReviewWithNoCorrectedFixCannotBeChosen(t *testing.T) {
	b, _, id := reviewBook(t, t.TempDir(), nil)
	r := sampleReview()
	r.CorrectedPatch = ""
	b.SetReview(id, r)
	if b.UseCorrected(id) {
		t.Fatal("there is no corrected fix to choose")
	}
}

func TestReviewSurvivesARestartAndExpires(t *testing.T) {
	dir := t.TempDir()
	b, _, id := reviewBook(t, dir, nil)
	b.SetReview(id, sampleReview())
	b.UseCorrected(id)

	// A new Book on the same data folder: the review and the choice are back.
	b2, _, id2 := reviewBook(t, dir, nil)
	if id2 != id {
		t.Fatalf("the same finding has the same id in a new book: %s vs %s", id2, id)
	}
	it, _ := b2.Get(context.Background(), id)
	if it.Review == nil || !it.Review.Chosen || it.Fix.Patch != correctedPatch {
		t.Fatalf("kept across a restart: %+v", it.Review)
	}

	// A month on, the code has moved: it is dropped.
	later := time.Now().Add(31 * 24 * time.Hour)
	b3, _, _ := reviewBook(t, dir, func() time.Time { return later })
	it, _ = b3.Get(context.Background(), id)
	if it.Review != nil || it.Fix.Patch == correctedPatch {
		t.Fatalf("an old review is dropped: %+v", it.Review)
	}
}

func TestRejectingForgetsTheReview(t *testing.T) {
	b, _, id := reviewBook(t, t.TempDir(), nil)
	ctx := context.Background()
	b.SetReview(id, sampleReview())
	b.UseCorrected(id)
	if _, err := b.React(ctx, id, graph.ReactionRejected, "", "", "test"); err != nil {
		t.Fatal(err)
	}
	it, _ := b.Get(ctx, id)
	if it.Review != nil || it.Fix.Patch == correctedPatch {
		t.Fatalf("a rejected finding keeps no review: %+v", it.Review)
	}
}

func TestPassingTheCheckClearsOfferedReviewsButKeepsAChosenFix(t *testing.T) {
	b, _, id := reviewBook(t, t.TempDir(), nil)
	ctx := context.Background()
	b.SetReview(id, sampleReview())
	b.ClearReviews(id)
	if it, _ := b.Get(ctx, id); it.Review != nil {
		t.Fatal("an offered review is cleared once the change passes")
	}
	b.SetReview(id, sampleReview())
	b.UseCorrected(id)
	b.ClearReviews(id)
	if it, _ := b.Get(ctx, id); it.Review == nil || it.Fix.Patch != correctedPatch {
		t.Fatal("the corrected fix that was chosen is the pull request's fix: it stays")
	}
}
