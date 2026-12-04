// Copyright 2026 Tomosu AI Inc and the Tomosu contributors
// SPDX-License-Identifier: AGPL-3.0-only
// Additional terms under AGPL section 7 apply: see ADDITIONAL-TERMS.md.

package ui

import (
	"testing"
)

// A repository's accepted findings fall into three groups, and the page
// says all three: those already in a pull request (with a link to it),
// those that could go in one now, and those with no code change to put in
// one. Leaving the last group out made a repository vanish from the bar
// for no visible reason.
func TestPendingRowCountsEveryKindOfAccepted(t *testing.T) {
	row := pendingRow{Repo: "o/r"}
	if row.Anything() {
		t.Error("a repository with nothing accepted needs no row")
	}
	row.NoFix = 2
	if !row.Anything() {
		t.Error("accepted guidance is worth saying, not hiding")
	}
	row = pendingRow{Repo: "o/r", Open: []prLink{{Number: 7, N: 3, State: "open"}}}
	if !row.Anything() {
		t.Error("a repository whose fixes are in a pull request must show it")
	}
	row = pendingRow{Repo: "o/r", N: 4}
	if !row.Anything() {
		t.Error("fixes waiting for a pull request must show")
	}
}
