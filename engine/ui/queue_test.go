// Copyright 2026 Tomosu AI Inc and the Tomosu contributors
// SPDX-License-Identifier: AGPL-3.0-only
// Additional terms under AGPL section 7 apply: see ADDITIONAL-TERMS.md.

package ui

import (
	"testing"
	"time"

	"github.com/tomosuai/tomosu/engine/book"
	"github.com/tomosuai/tomosu/engine/finding"
	"github.com/tomosuai/tomosu/engine/graph"
)

// What the model found or wrote, and a person then accepted, is offered as
// a contribution: a pattern no rule matched can become a candidate rule,
// and a fix written where the check had none is the evidence for a
// template. A draft nobody accepted is not offered to anyone.
func TestModelQueueOffersAcceptedModelWork(t *testing.T) {
	at := time.Now()
	accepted := func(id, check string, fix *finding.Fix, model *finding.ModelNote) book.Item {
		return book.Item{Finding: finding.Finding{ID: id, CheckID: check, Fix: fix, Model: model,
			Location: finding.Location{Repo: "o/r", File: "a.py", StartLine: 3}},
			Reaction: &graph.Reaction{Reaction: graph.ReactionAccepted, At: at, Source: "ui:ana"}}
	}
	draft := &finding.Fix{Kind: finding.FixAIDraft, Patch: "p"}
	items := []book.Item{
		accepted("f-pattern", finding.AICheckPrefix+"stampede", draft, &finding.ModelNote{}),
		accepted("f-modelfix", "22.retry", draft, &finding.ModelNote{}),
		// A rule's own template fix is not the model's work to offer.
		accepted("f-rule", "01.timeouts", &finding.Fix{Kind: finding.FixTemplate, Patch: "p"}, nil),
	}
	// One the model wrote but nobody accepted.
	items = append(items, book.Item{Finding: finding.Finding{ID: "f-ignored", CheckID: "22.retry", Fix: draft,
		Model: &finding.ModelNote{}, Location: finding.Location{Repo: "o/r"}}})

	got := BuildModelQueue(items, nil)
	if len(got) != 2 {
		t.Fatalf("queue = %d items, want the two the model produced and someone accepted: %+v", len(got), got)
	}
	kinds := map[string]string{}
	for _, q := range got {
		kinds[q.FindingID] = q.Kind
	}
	if kinds["f-pattern"] != "candidate-rule" {
		t.Errorf("a pattern no rule matched becomes %q, want candidate-rule", kinds["f-pattern"])
	}
	if kinds["f-modelfix"] != "fix-template" {
		t.Errorf("a model-written fix becomes %q, want fix-template", kinds["f-modelfix"])
	}

	// Already contributed means it is not offered twice.
	again := BuildModelQueue(items, []Contribution{{Source: "finding:f-pattern"}})
	if len(again) != 1 || again[0].FindingID != "f-modelfix" {
		t.Errorf("a contribution already sent must not be offered again: %+v", again)
	}
}

// Model work nobody has reacted to is listed as waiting for a decision, so
// the contributions page never looks empty while it waits; anything already
// accepted or rejected, and a rule's own template fix, is not.
func TestModelPendingListsUndecidedModelWork(t *testing.T) {
	draft := &finding.Fix{Kind: finding.FixAIDraft, Patch: "p"}
	item := func(id, check string, fix *finding.Fix, r *graph.Reaction) book.Item {
		return book.Item{Finding: finding.Finding{ID: id, CheckID: check, Fix: fix, Model: &finding.ModelNote{},
			Location: finding.Location{Repo: "o/r", File: "a.py", StartLine: 3}}, Reaction: r}
	}
	items := []book.Item{
		item("f-suggested", finding.AICheckPrefix+"01", draft, nil),
		item("f-drafted", "24.stampede", draft, nil),
		item("f-taken", "22.retry", draft, &graph.Reaction{Reaction: graph.ReactionAccepted}),
		item("f-refused", "22.retry", draft, &graph.Reaction{Reaction: graph.ReactionRejected}),
		item("f-template", "01.timeouts", &finding.Fix{Kind: finding.FixTemplate, Patch: "p"}, nil),
	}
	got := BuildModelPending(items)
	ids := map[string]string{}
	for _, q := range got {
		ids[q.FindingID] = q.Kind
	}
	if len(got) != 2 || ids["f-suggested"] != "candidate-rule" || ids["f-drafted"] != "fix-template" {
		t.Errorf("pending = %+v, want only the two undecided pieces of model work", got)
	}
}
