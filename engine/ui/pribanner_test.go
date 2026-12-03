// Copyright 2026 Tomosu AI Inc and the Tomosu contributors
// SPDX-License-Identifier: AGPL-3.0-only
// Additional terms under AGPL section 7 apply: see ADDITIONAL-TERMS.md.

package ui

import (
	"strings"
	"testing"

	"github.com/tomosuai/tomosu/engine/cloudclient"
	"github.com/tomosuai/tomosu/engine/pri"
)

func renderBanner(t *testing.T, c priCard) string {
	t.Helper()
	var b strings.Builder
	if err := pageTmpl.ExecuteTemplate(&b, "pribanner", c); err != nil {
		t.Fatal(err)
	}
	return b.String()
}

func TestPRIBanner(t *testing.T) {
	sc := &cloudclient.Score{PRI: 32, Band: "Fragile", ActiveIndices: 3, AcceptedPending: 19, History: []int{28, 32},
		Indices: map[string]cloudclient.IndexScore{pri.FI: {Value: 41.4, HasData: true}, pri.GC: {Value: 12, HasData: true}}}
	page := renderBanner(t, priCard{For: "acme/shop", Kind: "repository", Signed: true, Synced: true, Score: sc})
	for _, want := range []string{`class="pribanner band-fragile"`, "<b>32</b>", "Fragile", "pbtrend up", "Fragility", ">41<", "width:41%", "Guardrails", ">12<", "Runtime", ">—<", `title="Runtime signals:`,
		"incl. 19 accepted, not merged", "Details →"} {
		if !strings.Contains(page, want) {
			t.Errorf("banner lacks %q", want)
		}
	}
	// Signed in and synced, but no score for this repository: say so and offer
	// a rescan and scoring its saved scans.
	none := renderBanner(t, priCard{For: "acme/old", Kind: "repository", Signed: true, Synced: true, CanBackfill: true})
	for _, want := range []string{"PRI unavailable for this repository", "before you signed up", `href="/scan?repo=acme%2fold"`, `action="/pri/backfill"`, "Score past scans"} {
		if !strings.Contains(none, want) {
			t.Errorf("no-score banner lacks %q", want)
		}
	}
	// Before the first sync it is only waiting.
	if w := renderBanner(t, priCard{For: "acme/old", Kind: "repository", Signed: true}); !strings.Contains(w, "first score appears") || strings.Contains(w, "unavailable") {
		t.Error("before the first sync the banner waits")
	}
}
