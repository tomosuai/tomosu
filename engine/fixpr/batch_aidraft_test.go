// Copyright 2026 Tomosu AI Inc and the Tomosu contributors
// SPDX-License-Identifier: AGPL-3.0-only
// Additional terms under AGPL section 7 apply: see ADDITIONAL-TERMS.md.

package fixpr_test

import (
	"context"
	"strings"
	"testing"

	"github.com/tomosuai/tomosu/engine/finding"
	"github.com/tomosuai/tomosu/engine/fixes"
	"github.com/tomosuai/tomosu/engine/fixpr"
	"github.com/tomosuai/tomosu/engine/ghapp"
	"github.com/tomosuai/tomosu/engine/ghapp/ghtest"
)

// A fix Tomosu Agent drafted for a finding no rule explains has no check loaded (Check is nil). A batch of
// one such fix used to crash while building the pull request title ("invalid memory address or nil pointer
// dereference"); it must open the pull request and name it after the finding.
func TestOpenBatchWithOneAgentDraftedFixAndNoRule(t *testing.T) {
	gh := ghtest.New()
	t.Cleanup(gh.Close)
	gh.Repos = []ghtest.Repo{{FullName: "demo/shop", Push: true, Private: true}}
	cl := ghapp.NewClient(gh.Hosts())
	tok, err := cl.Exchange(context.Background(), &ghapp.App{ClientID: "x"}, gh.Code(), "http://x")
	if err != nil {
		t.Fatal(err)
	}
	before := "def f():\n    return get(u)\n"
	after := "def f():\n    return get(u, timeout=10)\n"
	gh.AddFile("demo/shop", "app.py", before)
	f := finding.Finding{
		ID: "f-agent1", CheckID: "ai.21", CheckVersion: 1, Origin: finding.OriginPreMerge,
		Title: "Failure is swallowed", Risk: "A failed call looks like an empty answer.",
		Location: finding.Location{Repo: "demo/shop", File: "app.py", Symbol: "f", StartLine: 2},
		Fix:      &finding.Fix{Kind: finding.FixAIDraft, Patch: fixes.LineDiff("app.py", []byte(before), []byte(after))},
	}
	res, err := fixpr.OpenBatch(context.Background(), []fixpr.Request{{Finding: f, Hosts: gh.Hosts(), Token: tok.Access, Login: "ana"}})
	if err != nil {
		t.Fatalf("OpenBatch: %v", err)
	}
	pulls := gh.Pulls("demo/shop")
	if len(pulls) != 1 || len(res.Records) != 1 {
		t.Fatalf("pull requests = %d, records = %d, want one of each", len(pulls), len(res.Records))
	}
	if !strings.Contains(pulls[0].Title, "Failure is swallowed") {
		t.Errorf("with no rule loaded the title should use the finding's title, got %q", pulls[0].Title)
	}
}
