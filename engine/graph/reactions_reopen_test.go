// Copyright 2026 Tomosu AI Inc and the Tomosu contributors
// SPDX-License-Identifier: AGPL-3.0-only
// Additional terms under AGPL section 7 apply: see ADDITIONAL-TERMS.md.

package graph

import (
	"testing"
	"time"
)

// A fix that made production worse reopens its finding: the Accept no
// longer counts, and the reopening is readable with its reason.
func TestReopenedUndoesAccept(t *testing.T) {
	st, _, _ := setup(t)
	t0 := time.Now().Add(-time.Hour)
	if err := st.AddReaction(Reaction{FindingID: "f-1", CheckID: "c", Reaction: ReactionAccepted, At: t0}); err != nil {
		t.Fatal(err)
	}
	if err := st.AddReaction(Reaction{FindingID: "f-1", CheckID: "c", Reaction: ReactionReopened, Note: "regressed", At: t0.Add(time.Minute)}); err != nil {
		t.Fatal(err)
	}
	if m, _ := st.LatestReactions(); len(m) != 0 {
		t.Errorf("latest %v", m)
	}
	if m, _ := st.Reopened(); m["f-1"].Note != "regressed" {
		t.Errorf("reopened %v", m)
	}
	if err := st.AddReaction(Reaction{FindingID: "f-1", CheckID: "c", Reaction: ReactionAccepted, At: t0.Add(2 * time.Minute)}); err != nil {
		t.Fatal(err)
	}
	if m, _ := st.Reopened(); len(m) != 0 {
		t.Errorf("accepted again: %v", m)
	}
}
