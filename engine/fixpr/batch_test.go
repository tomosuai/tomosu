// Copyright 2026 Tomosu AI Inc and the Tomosu contributors
// SPDX-License-Identifier: AGPL-3.0-only
// Additional terms under AGPL section 7 apply: see ADDITIONAL-TERMS.md.

package fixpr

import (
	"strings"
	"testing"

	"github.com/tomosuai/tomosu/engine/finding"
)

// The branch a batch goes on is derived from the findings, so asking twice
// for the same set finds the pull request already open rather than opening
// another one.
func TestBatchBranchIsStableForASet(t *testing.T) {
	a := BatchBranch([]string{"f-1", "f-2", "f-3"})
	if b := BatchBranch([]string{"f-3", "f-1", "f-2"}); a != b {
		t.Errorf("order must not change the branch: %q vs %q", a, b)
	}
	if c := BatchBranch([]string{"f-1", "f-2"}); a == c {
		t.Error("a different set must get a different branch")
	}
	if !strings.Contains(a, "/fixes-") {
		t.Errorf("a batch branch must be recognisable, got %q", a)
	}
	// It is a branch name GitHub accepts: no spaces, no odd characters.
	if strings.ContainsAny(a, " ~^:?*[\\") {
		t.Errorf("not a valid git ref: %q", a)
	}
}

// The description says what is in the pull request, who accepted it, and
// what was left out, and it never carries production evidence to a public
// repository.
func TestBatchBodySaysWhatIsInIt(t *testing.T) {
	landed := []Request{{Login: "ana"}, {Login: "ana"}}
	lines := []string{"- **Timeouts** — `a.py:3`", "- **Retries** — `b.py:9`"}
	private := batchBody(landed, lines, map[string]string{"f-x": "no longer applies"}, false)
	for _, want := range []string{"ana", "2 fix(es)", "a.py:3", "its own commit", "left out", "Production evidence for each finding is in the console"} {
		if !strings.Contains(private, want) {
			t.Errorf("the description must mention %q:\n%s", want, private)
		}
	}
	public := batchBody(landed, lines, nil, true)
	if !strings.Contains(public, "not posted on public repositories") {
		t.Error("a public repository must be told evidence is withheld")
	}
	if strings.Contains(public, "left out") {
		t.Error("nothing was left out, so do not say so")
	}
}

func TestDraftsGoFirstInABatchAndTheCallersListIsKept(t *testing.T) {
	mk := func(id string, draft bool) Request {
		f := finding.Finding{ID: id}
		if draft {
			f.Fix = &finding.Fix{Kind: finding.FixAIDraft, Patch: "@@ -1 +1 @@\n-a\n+b\n"}
		} else {
			f.Fix = &finding.Fix{Kind: finding.FixTemplate}
		}
		return Request{Finding: f}
	}
	in := []Request{mk("t1", false), mk("d1", true), mk("t2", false), mk("d2", true)}
	got := draftsFirst(in)
	order := ""
	for _, r := range got {
		order += r.Finding.ID + " "
	}
	if order != "d1 d2 t1 t2 " {
		t.Fatalf("drafts first, each group in its own order: %s", order)
	}
	if in[0].Finding.ID != "t1" || in[1].Finding.ID != "d1" {
		t.Fatal("the caller's list must not be reordered")
	}
}
